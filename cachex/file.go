package cachex

import (
	"fmt"
	"hash/fnv"
	"os"
	"path"
	"sort"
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

// shardDirCount - 分片目录数量（2 位小写十六进制，256 个）：
// 高基数键族（按 IP、按票据一个键）在公网流量下合法未过期文件可达数十万，
// 平铺单目录会让该目录的一切文件操作（列举、创建、删除）整体劣化
// （生产事故：runtime/cache 平铺 520 万个文件，部署重启被目录读取卡死）。
const shardDirCount = 256

// defaultMaxFiles - 缓存文件总量默认硬上限（未走 normConfig 时的兜底，与 normConfig 对齐）
const defaultMaxFiles = 100000

// sweepConcurrency - 清扫器过期判定的并发度（大目录下单轮串行逐文件读是清理瓶颈）
const sweepConcurrency = 8

// shardOf - 文件名的分片子目录（fnv 哈希取模，2 位小写十六进制）
func shardOf(name string) string {
	h := fnv.New32a()
	_, _ = h.Write([]byte(name))
	return fmt.Sprintf("%02x", h.Sum32()&(shardDirCount-1))
}

// isShardDir - 目录名是否为分片目录（2 位小写十六进制），清扫器只下沉匹配目录，不碰外来目录
func isShardDir(name string) bool {
	if len(name) != 2 {
		return false
	}
	for _, r := range name {
		if (r < '0' || r > '9') && (r < 'a' || r > 'f') {
			return false
		}
	}
	return true
}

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
	row, _, readErr := this.readAlive(key)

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
	row, _, readErr := this.readAlive(key)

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

	row, _, readErr := this.readAlive(key)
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
	// 写入分片路径成功后清理同键的旧版平铺文件（分片改造前的存量），避免新旧两份并存
	if legacy := this.legacyOf(dest); legacy != "" {
		_ = this.Fs.Remove(legacy)
	}
	return nil
}

// Delete - 删除缓存（分片路径与旧版平铺路径一并删除）
func (this *FileStore) Delete(key ...string) (ok bool) {
	for _, item := range key {
		_ = this.Fs.RemoveAll(this.dest(item))
		_ = this.Fs.RemoveAll(this.legacyDest(item))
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

// dest - 缓存文件路径（存储目录/分片/键名.后缀）；键名含文件系统不安全字符时退化哈希文件名，
// 保证各平台一致可用——标签列表键（前缀-TAG-大写标签名）允许含冒号，
// 而 Windows 文件名禁止 \ / : * ? " < > | 与控制字符，裸键直接作文件名会导致写入静默失败
func (this *FileStore) dest(key string) string {
	name := safeFileName(key) + "." + this.Config.Suffix
	return path.Join(this.Config.Root, shardOf(name), name)
}

// legacyDest - 旧版平铺路径（分片改造前的产物）：写入一律走分片，读取与删除兼容旧路径
func (this *FileStore) legacyDest(key string) string {
	return path.Join(this.Config.Root, safeFileName(key)+"."+this.Config.Suffix)
}

// legacyOf - 由分片路径推导旧版平铺路径（root/shard/name → root/name；非本驱动分片路径返回空）
func (this *FileStore) legacyOf(dest string) string {
	dir := path.Dir(dest)
	if path.Dir(dir) != this.Config.Root || !isShardDir(path.Base(dir)) {
		return ""
	}
	return path.Join(this.Config.Root, path.Base(dest))
}

// readAlive - 读缓存文件：先分片路径，未命中回退旧版平铺路径（返回实际命中的路径，供过期删除定位）
func (this *FileStore) readAlive(key string) (row fileBody, dest string, err error) {
	dest = this.dest(key)
	if row, err = this.read(dest); err == nil {
		return row, dest, nil
	}
	legacy := this.legacyDest(key)
	row, err = this.read(legacy)
	return row, legacy, err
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

// get - 读取缓存值：文件不存在、解析失败或已过期返回 nil（过期文件顺带删除；兼容旧版平铺路径）
func (this *FileStore) get(key string) any {

	row, dest, err := this.readAlive(key)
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

// sweep - 单轮清扫：删除过期缓存文件、损坏文件与崩溃残留的临时文件（只触碰本驱动产物，目录不存在直接跳过）。
// 遍历根目录旧版平铺文件与全部 256 个分片目录；文件总量超过 MaxFiles 时按写入时间从最旧强制淘汰到 90%，
// 保证任何高基数键族都无法让磁盘与目录项无限膨胀。
func (this *FileStore) sweep() {

	entries, err := afero.ReadDir(this.Fs, this.Config.Root)
	if err != nil {
		return
	}

	now := time.Now()
	suffix := "." + this.Config.Suffix

	// 收集本驱动产物：缓存文件（过期/损坏判定）与临时文件（陈旧判定），候选携带完整路径
	type candidate struct {
		dest    string
		modTime time.Time
	}
	var files, tmps []candidate
	collect := func(dir string, list []os.FileInfo) {
		for _, entry := range list {
			if entry.IsDir() {
				continue
			}
			name := entry.Name()
			item := candidate{dest: path.Join(dir, name), modTime: entry.ModTime()}
			if strings.HasSuffix(name, suffix+".tmp") {
				tmps = append(tmps, item)
				continue
			}
			if !strings.HasSuffix(name, suffix) {
				continue
			}
			files = append(files, item)
		}
	}
	collect(this.Config.Root, entries)
	for _, entry := range entries {
		if !entry.IsDir() || !isShardDir(entry.Name()) {
			continue
		}
		dir := path.Join(this.Config.Root, entry.Name())
		sub, readErr := afero.ReadDir(this.Fs, dir)
		if readErr != nil {
			continue
		}
		collect(dir, sub)
	}

	// 崩溃残留的临时文件（写入中途进程被杀）：超过容忍时间直接删除，
	// 未超过的可能是正在写入的临时文件，删除会破坏原子写入
	for _, item := range tmps {
		if now.Sub(item.modTime) > staleTmpMaxAge {
			_ = this.Fs.Remove(item.dest)
		}
	}

	// 总量硬上限：缓存是易失语义，超限宁可提前逐出（按写入时间最旧优先，免读内容），
	// 也不让单目录条目膨胀到拖垮文件系统（生产事故：平铺 520 万个文件卡死部署重启）
	if maxFiles := this.maxFiles(); len(files) > maxFiles {
		sort.Slice(files, func(i, j int) bool { return files[i].modTime.Before(files[j].modTime) })
		evict := len(files) - maxFiles + maxFiles/10 // 淘汰到上限的 90%，留出回弹余量
		for _, item := range files[:evict] {
			_ = this.Fs.Remove(item.dest)
		}
		files = files[evict:]
	}

	// 过期/损坏判定：并发读（大目录下单轮串行逐文件读是清理瓶颈）
	var wg sync.WaitGroup
	sem := make(chan struct{}, sweepConcurrency)
	for _, item := range files {
		wg.Add(1)
		sem <- struct{}{}
		go func(item candidate) {
			defer wg.Done()
			defer func() { <-sem }()
			row, readErr := this.read(item.dest)
			if readErr != nil {
				// 解析失败的损坏文件永远是缓存未命中，删除避免永久占位
				_ = this.Fs.Remove(item.dest)
				return
			}
			if row.Expired < now.Unix() {
				_ = this.Fs.Remove(item.dest)
			}
		}(item)
	}
	wg.Wait()
}

// maxFiles - 总量硬上限（配置缺失时按默认值）
func (this *FileStore) maxFiles() int {
	if this.Config.MaxFiles > 0 {
		return this.Config.MaxFiles
	}
	return defaultMaxFiles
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
