package cachex

import (
	"fmt"
	"path"
	"strings"
	"sync"
	"time"

	"github.com/inis-io/aide/utils"
	"github.com/spf13/afero"
	"github.com/spf13/cast"
)

// ================================== 文件缓存 - 开始 ==================================

// defaultSweepInterval - 过期文件默认清扫间隔（未走 normConfig 时的兜底）
const defaultSweepInterval = 300 * time.Second

// staleTmpMaxAge - 残留临时文件的最大存活时间：超过即视为崩溃遗留，清扫时删除
const staleTmpMaxAge = 10 * time.Minute

// FileStore - 文件缓存驱动（基于 afero，可注入内存文件系统便于测试）
type FileStore struct {
	// 文件系统对象
	Fs afero.Fs
	// 配置
	Config FileConfig
	// 原子方法（Incr/SetNX）的分段锁：按 key 哈希分片，同键串行、异键并行
	locks shardLocks
	// 清扫器停止信号（仅 newFileStore 工厂创建的实例持有，字面量构造为 nil）
	stopCh chan struct{}
	// 保证 Close 幂等
	stopOnce sync.Once
}

// newFileStore - 文件缓存驱动工厂
func newFileStore(config Config) (Store, error) {

	interval := time.Duration(config.File.SweepInterval) * time.Second
	if interval <= 0 {
		interval = defaultSweepInterval
	}

	this := &FileStore{
		Fs:     afero.NewOsFs(),
		Config: config.File,
		stopCh: make(chan struct{}),
	}

	// 过期文件原本只在「同键再次被读取」时才顺带删除——nonce、票据这类
	// 「写一次、永不重读」的键会让过期文件永久堆积，必须由后台清扫器兑现
	// 「过期即消失」的语义，对齐 redis 驱动的 TTL 行为
	go this.janitor(interval)

	return this, nil
}

// fileBody - 文件缓存内容结构
type fileBody struct {
	// 过期时间戳
	Expired int64 `json:"expired"`
	// 缓存值
	Value any `json:"value"`
}

// Has - 判断缓存是否存在（过期视为不存在）
func (this *FileStore) Has(key string) (ok bool) {
	return this.get(key) != nil
}

// Get - 获取缓存（未命中或已过期返回 nil）
func (this *FileStore) Get(key string) (value any) {
	return this.get(key)
}

// Set - 设置缓存（expired <= 0 表示永不过期；临时文件 + 改名原子写入，目录由 write 统一确保）
func (this *FileStore) Set(key string, value any, expired time.Duration) (ok bool) {

	data := utils.Json.Encode(fileBody{Expired: this.expiredAt(expired), Value: value})
	return this.write(this.dest(key), []byte(data)) == nil
}

// Incr - 原子自增 1（读-改-写在分段锁内串行；仅当自增结果为 1 时写入过期时间）
func (this *FileStore) Incr(key string, expired time.Duration) (count int64, err error) {

	lock := this.locks.lock(key)
	lock.Lock()
	defer lock.Unlock()

	dest := this.dest(key)
	row, readErr := this.read(dest)

	// 已存在且未过期：保留原过期时间戳，仅累加计数
	if readErr == nil && row.Expired >= time.Now().Unix() {
		count = cast.ToInt64(row.Value) + 1
		row.Value = count
	} else {
		// 不存在或已过期：从 1 重新计数并写入过期时间
		count = 1
		row = fileBody{Expired: this.expiredAt(expired), Value: count}
	}

	if err = this.write(dest, []byte(utils.Json.Encode(row))); err != nil {
		return 0, err
	}
	return count, nil
}

// add - 原子累加 n（读-改-写在分段锁内串行；键不存在或已过期时从 0 起算，
// 仅当本次调用创建键时写入过期时间，已有键保留原过期时间戳）
func (this *FileStore) add(key string, n int64, expired time.Duration) (count int64, err error) {

	lock := this.locks.lock(key)
	lock.Lock()
	defer lock.Unlock()

	dest := this.dest(key)
	row, readErr := this.read(dest)

	// 已存在且未过期：保留原过期时间戳，仅累加
	if readErr == nil && row.Expired >= time.Now().Unix() {
		count = cast.ToInt64(row.Value) + n
		row.Value = count
	} else {
		// 不存在或已过期：从 0 起算并写入过期时间
		count = n
		row = fileBody{Expired: this.expiredAt(expired), Value: count}
	}

	if err = this.write(dest, []byte(utils.Json.Encode(row))); err != nil {
		return 0, err
	}
	return count, nil
}

// IncrBy - 原子累加 n（键不存在或已过期时从 0 起算得 n；n 为负等价于自减）
func (this *FileStore) IncrBy(key string, n int64, expired time.Duration) (count int64, err error) {
	return this.add(key, n, expired)
}

// Decr - 原子自减 1（键不存在或已过期时从 0 起算得 -1，与 Redis DECR 口径一致）
func (this *FileStore) Decr(key string, expired time.Duration) (count int64, err error) {
	return this.add(key, -1, expired)
}

// SetNX - 仅当键不存在时设置（已存在不覆盖、不续期）
func (this *FileStore) SetNX(key string, value any, expired time.Duration) (ok bool, err error) {

	lock := this.locks.lock(key)
	lock.Lock()
	defer lock.Unlock()

	if this.get(key) != nil {
		return false, nil
	}
	if !this.Set(key, value, expired) {
		return false, fmt.Errorf("cachex: SetNX 写入失败")
	}
	return true, nil
}

// TTL - 剩余存活秒数（>0 有效；0 = 不存在或已过期；-1 = 存在但永不过期）
func (this *FileStore) TTL(key string) (seconds int64, err error) {

	row, readErr := this.read(this.dest(key))
	if readErr != nil {
		return 0, nil
	}
	// 永不过期按一百年写入，回读时还原为 -1 语义
	if row.Expired >= time.Now().AddDate(99, 0, 0).Unix() {
		return -1, nil
	}
	if seconds = row.Expired - time.Now().Unix(); seconds < 0 {
		seconds = 0
	}
	return seconds, nil
}

// expiredAt - 过期时间戳（expired <= 0 表示永不过期，按一百年计）
func (this *FileStore) expiredAt(expired time.Duration) int64 {
	at := time.Now().AddDate(100, 0, 0)
	if expired > 0 {
		at = time.Now().Add(expired)
	}
	return at.Unix()
}

// write - 写入缓存文件：先确保目录存在，再写临时文件并改名，避免写入中途崩溃留下半个文件
func (this *FileStore) write(dest string, data []byte) (err error) {

	// 目录创建统一收敛在此：Set / Incr / IncrBy / Decr 首次写入全新根目录时都不会因路径不存在而失败
	_ = this.Fs.MkdirAll(path.Dir(dest), 0755)

	temp := dest + ".tmp"
	if err = afero.WriteFile(this.Fs, temp, data, 0755); err != nil {
		return err
	}
	if err = this.Fs.Rename(temp, dest); err != nil {
		// Windows 下 Rename 不允许覆盖已存在文件，删除目标后重试
		_ = this.Fs.RemoveAll(dest)
		if err = this.Fs.Rename(temp, dest); err != nil {
			_ = this.Fs.RemoveAll(temp)
			return err
		}
	}
	return nil
}

// Delete - 删除缓存
func (this *FileStore) Delete(key ...string) (ok bool) {
	for _, item := range key {
		_ = this.Fs.RemoveAll(this.dest(item))
	}
	return true
}

// Clear - 清空缓存
func (this *FileStore) Clear() (ok bool) {
	if err := this.Fs.RemoveAll(this.Config.Root); err != nil {
		return false
	}
	// 重建目录
	_ = this.Fs.MkdirAll(this.Config.Root, 0755)
	return true
}

// dest - 缓存文件路径（存储目录/键名.后缀）；键名含文件系统不安全字符时退化哈希文件名，
// 保证各平台一致可用——标签列表键（前缀-TAG-大写标签名）允许含冒号，
// 而 Windows 文件名禁止 \ / : * ? " < > | 与控制字符，裸键直接作文件名会导致写入静默失败
func (this *FileStore) dest(key string) string {
	return path.Join(this.Config.Root, safeFileName(key)+"."+this.Config.Suffix)
}

// safeFileName - 键名可安全作文件名时原样返回（保留可读性），否则返回确定性哈希形式
func safeFileName(key string) (name string) {

	if key != "" && !strings.ContainsAny(key, "\\/:*?\"<>|") {
		safe := true
		for _, r := range key {
			if r < 0x20 {
				safe = false
				break
			}
		}
		if safe {
			return key
		}
	}
	return fmt.Sprintf("HASH-%s", utils.Hash.Token(key, 16))
}

// get - 读取缓存值：文件不存在、解析失败或已过期返回 nil（过期文件顺带删除）
func (this *FileStore) get(key string) any {

	dest := this.dest(key)

	row, err := this.read(dest)
	if err != nil {
		return nil
	}

	if row.Expired < time.Now().Unix() {
		_ = this.Fs.RemoveAll(dest)
		return nil
	}

	return row.Value
}

// read - 读取并解析缓存文件
func (this *FileStore) read(dest string) (row fileBody, err error) {
	data, err := afero.ReadFile(this.Fs, dest)
	if err != nil {
		return row, err
	}
	if err := utils.Json.Unmarshal(data, &row); err != nil {
		return row, err
	}
	return row, nil
}

// janitor - 后台清扫循环：启动即清扫一次（回收停机期间堆积的过期文件），之后按间隔周期清扫
func (this *FileStore) janitor(interval time.Duration) {

	this.sweep()

	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-ticker.C:
			this.sweep()
		case <-this.stopCh:
			return
		}
	}
}

// sweep - 单轮清扫：删除过期缓存文件、损坏文件与崩溃残留的临时文件（只触碰本驱动产物，目录不存在直接跳过）
func (this *FileStore) sweep() {

	entries, err := afero.ReadDir(this.Fs, this.Config.Root)
	if err != nil {
		return
	}

	now := time.Now()
	suffix := "." + this.Config.Suffix

	for _, entry := range entries {

		if entry.IsDir() {
			continue
		}

		name := entry.Name()
		dest := path.Join(this.Config.Root, name)

		// 崩溃残留的临时文件（写入中途进程被杀）：超过容忍时间直接删除，
		// 未超过的可能是正在写入的临时文件，删除会破坏原子写入
		if strings.HasSuffix(name, suffix+".tmp") {
			if now.Sub(entry.ModTime()) > staleTmpMaxAge {
				_ = this.Fs.Remove(dest)
			}
			continue
		}

		if !strings.HasSuffix(name, suffix) {
			continue
		}

		row, readErr := this.read(dest)
		if readErr != nil {
			// 解析失败的损坏文件永远是缓存未命中，删除避免永久占位
			_ = this.Fs.Remove(dest)
			continue
		}
		if row.Expired < now.Unix() {
			_ = this.Fs.Remove(dest)
		}
	}
}

// Close - 关闭文件缓存实例：停止后台清扫 goroutine（幂等；字面量构造的实例无清扫器，调用安全）
func (this *FileStore) Close() error {
	this.stopOnce.Do(func() {
		if this.stopCh != nil {
			close(this.stopCh)
		}
	})
	return nil
}

// 编译期接口校验
var _ Store = (*FileStore)(nil)

// 编译期接口校验：实现 io.Closer，门面热重载时统一停止清扫器
var _ interface{ Close() error } = (*FileStore)(nil)

// ================================== 文件缓存 - 结束 ==================================
