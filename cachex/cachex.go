// Package cachex - 缓存包：以接口模式封装文件、内存、Redis 等缓存能力
//
// 设计要点：
//   - Store 是唯一扩展点：新后端实现 Has/Get/Set/Delete/Clear 五个读写方法，
//     以及 Incr/IncrBy/Decr/SetNX/TTL 五个原子方法（计数增减、占位、存活查询）
//   - 内置驱动在注册表变量初始化时登记（不依赖文件 init 顺序）；外部驱动在自己包内
//     通过 init() + Register 注册，同名注册会覆盖先注册者（可借此替换内置实现）
//   - 扩展驱动的自定义配置通过 Config.Options 传入（key 为驱动名）
//   - Driver 在 Store 之上提供链式调用（值语义，天然隔离上下文，无需 clone），
//     键命名（前缀 + Hash）与标签簿记统一收敛在 Driver 层，后端不感知
//   - Inst + Cache 提供与 facade 层一致的全局单例入口
package cachex

import (
	"fmt"
	"hash/fnv"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/inis-io/aide/utils"
	"github.com/spf13/cast"
)

// ================================== 接口与注册表 - 开始 ==================================

// Store - 缓存驱动接口：文件、Redis 及未来接入的后端统一实现该接口
//
// 约定：键由 Driver 层命名（前缀 + Hash），驱动按原名持久化；
// Set 的 value 须可 JSON 序列化，expired <= 0 表示永不过期；
// Get 未命中返回 nil；读写方法以 bool 表示成功与否；
// 原子方法（Incr/IncrBy/Decr/SetNX/TTL）返回 error，调用方可据此区分"未命中"与"后端故障"
// （安全限流等 fail-closed 场景必须感知故障，不得静默放行）。
// 计数三方法（Incr/IncrBy/Decr）统一采用固定窗口语义：键不存在或已过期时从 0 起算，
// 已有键一律保留原过期时间；Incr 沿用既有判定（自增结果为 1 时写过期时间），
// IncrBy/Decr 则只在本次调用创建键（新建或过期重开窗口）时写入过期时间。
type Store interface {
	// Has - 判断缓存是否存在（过期视为不存在）
	Has(key string) (ok bool)
	// Get - 获取缓存（未命中或已过期返回 nil）
	Get(key string) (value any)
	// Set - 设置缓存（expired <= 0 表示永不过期）
	Set(key string, value any, expired time.Duration) (ok bool)
	// Delete - 删除缓存
	Delete(key ...string) (ok bool)
	// Clear - 清空缓存
	Clear() (ok bool)
	// Incr - 原子自增 1（仅当自增结果为 1 时写入过期时间，实现固定窗口计数语义；expired <= 0 表示永不过期）
	Incr(key string, expired time.Duration) (count int64, err error)
	// IncrBy - 原子累加 n（键不存在或已过期时从 0 起算得 n；仅当本次调用创建键时写入过期时间；n 为负等价于自减；expired <= 0 表示永不过期）
	IncrBy(key string, n int64, expired time.Duration) (count int64, err error)
	// Decr - 原子自减 1（键不存在或已过期时从 0 起算得 -1，与 Redis DECR 口径一致；仅当本次调用创建键时写入过期时间；expired <= 0 表示永不过期）
	Decr(key string, expired time.Duration) (count int64, err error)
	// SetNX - 仅当键不存在时设置（已存在不覆盖、不续期；expired <= 0 表示永不过期）
	SetNX(key string, value any, expired time.Duration) (ok bool, err error)
	// TTL - 剩余存活秒数（>0 有效；0 = 不存在或已过期；-1 = 存在但永不过期）
	TTL(key string) (seconds int64, err error)
}

// Factory - 驱动工厂：按配置构建驱动实例（传入的 Config 已归一化）
type Factory func(config Config) (Store, error)

// registry - 驱动注册表（读写锁保护并发注册与查找）
// 内置驱动在变量初始化时登记，保证包初始化期间即可用；外部驱动通过 Register 注册
var registry = struct {
	sync.RWMutex
	items map[string]Factory
}{items: map[string]Factory{
	"file":    newFileStore,
	"redis":   newRedisStore,
	"memory":  newMemoryStore,
	"layered": newLayeredStore,
}}

// Register - 注册缓存驱动
/**
 * @param name    string  - 驱动名称（不区分大小写，同名后注册覆盖先注册）
 * @param factory Factory - 驱动工厂
 * @example：
 * 	func init() { cachex.Register("memory", newMemoryStore) }
 */
func Register(name string, factory Factory) {
	name = strings.ToLower(strings.TrimSpace(name))
	if utils.Is.Empty(name) {
		panic("cachex: 驱动名称不能为空")
	}
	if factory == nil {
		panic("cachex: 驱动[" + name + "]工厂不能为空")
	}
	registry.Lock()
	registry.items[name] = factory
	registry.Unlock()
}

// registered - 驱动是否已注册
func registered(name string) bool {
	registry.RLock()
	defer registry.RUnlock()
	_, ok := registry.items[name]
	return ok
}

// Names - 已注册的驱动名称列表（有序）
func Names() []string {
	registry.RLock()
	defer registry.RUnlock()
	names := make([]string, 0, len(registry.items))
	for name := range registry.items {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// open - 按名称构建驱动实例（内部使用，不补齐默认值）
func open(name string, config Config) (Store, error) {
	name = strings.ToLower(strings.TrimSpace(name))
	registry.RLock()
	factory, ok := registry.items[name]
	registry.RUnlock()
	if !ok {
		return nil, fmt.Errorf("cachex: 未注册的驱动[%s]（可用: %s）", name, strings.Join(Names(), ", "))
	}
	return factory(config)
}

// New - 按驱动名称与配置创建链式缓存实例
/**
 * @param name   string - 驱动名称（file / redis / 自定义注册名）
 * @param config Config - 缓存配置
 * @example：
 * 	driver, err := cachex.New("redis", cachex.Config{...})
 * 	ok := driver.Expired(5 * time.Minute).Set("code", "123456")
 */
func New(name string, config Config) (Driver, error) {
	conf := normConfig(config)
	store, err := open(name, conf)
	if err != nil {
		return Driver{}, err
	}
	ctx := defaultContext(name, conf)
	return NewDriver(store, ctx.prefix, ctx.expired), nil
}

// ================================== 接口与注册表 - 结束 ==================================

// ================================== 链式缓存实例 - 开始 ==================================

// Driver - 链式缓存实例：在 Store 之上提供链式上下文（值语义，每次调用返回副本）
type Driver struct {
	// 底层缓存驱动
	store Store
	// 键名前缀
	prefix string
	// 默认过期时间
	expired time.Duration
	// 累积的键名（Delete 时一并删除）
	keys []string
	// 累积的标签（Set 时簿记成员，Delete 时按标签删除）
	tags []string
}

// NewDriver - 用 Store 包装出链式缓存实例
/**
 * @param store   Store         - 底层缓存驱动
 * @param prefix  string        - 键名前缀
 * @param expired time.Duration - 默认过期时间（<= 0 表示永不过期）
 */
func NewDriver(store Store, prefix string, expired time.Duration) Driver {
	return Driver{store: store, prefix: prefix, expired: expired}
}

// Store - 取出底层缓存驱动
func (this Driver) Store() Store {
	return this.store
}

// Tag - 标签（Set 时把键簿记到标签下，Delete 时按标签整组删除）
/**
 * @example：
 * 	cachex.Cache.Tag("user").Set("name", "张三")
 * 	cachex.Cache.Tag("user").Delete() // 删除该标签下所有缓存
 */
func (this Driver) Tag(tag ...string) Driver {
	tags := make([]string, 0, len(this.tags)+len(tag))
	tags = append(tags, this.tags...)
	tags = append(tags, tag...)
	this.tags = cast.ToStringSlice(utils.ArrayUnique(tags))
	return this
}

// Key - 键（Delete 时一并删除）
func (this Driver) Key(key ...string) Driver {
	keys := make([]string, 0, len(this.keys)+len(key))
	keys = append(keys, this.keys...)
	for _, item := range key {
		keys = append(keys, this.name(item))
	}
	this.keys = cast.ToStringSlice(utils.ArrayUnique(keys))
	return this
}

// Expired - 过期时间（支持 time.Duration、duration 字符串（如 "5s", "1m"）、数值（按秒））
func (this Driver) Expired(second any) Driver {
	this.expired = parseExpired(second)
	return this
}

// Has - 判断缓存是否存在
func (this Driver) Has(key string) (ok bool) {
	if this.store == nil || utils.Is.Empty(key) {
		return false
	}
	return this.store.Has(this.name(key))
}

// Get - 获取缓存
func (this Driver) Get(key string) (value any) {
	if this.store == nil || utils.Is.Empty(key) {
		return nil
	}
	return this.store.Get(this.name(key))
}

// Set - 设置缓存
func (this Driver) Set(key string, value any) (ok bool) {
	if this.store == nil || utils.Is.Empty(key) {
		return false
	}
	name := this.name(key)
	if !this.store.Set(name, value, this.expired) {
		return false
	}
	// 簿记标签成员
	this.setTags(name)
	return true
}

// Remember - 读穿缓存：命中返回缓存值；未命中执行 fn，成功且值非 nil 时写缓存后返回
// 注意：不内置防击穿（调用方按需组合 SetNX / singleflight）；fn 错误原样透传且不写缓存；
// 缓存写入失败不视为错误（降级返回 fn 结果），保持「缓存故障不影响业务」语义
/**
 * @param key     string              - 缓存键
 * @param expired any                 - 过期时间（支持 Duration、duration 字符串、数值按秒；<= 0 表示永不过期）
 * @param fn      func() (any, error) - 回源函数（未命中时执行）
 * @return value  any                 - 缓存值或回源结果（回源出错时为 nil）
 * @return err    error               - 回源错误（原样透传）
 * @example：
 * 	value, err := cachex.Cache.Remember("user:1001", 5*time.Minute, func() (any, error) {
 * 		return loadUser(1001)
 * 	})
 */
func (this Driver) Remember(key string, expired any, fn func() (any, error)) (value any, err error) {
	if this.Has(key) {
		return this.Get(key), nil
	}
	value, err = fn()
	if err != nil {
		return nil, err
	}
	// 空值不写缓存：避免把「源数据不存在」固化成缓存，是否缓存空值由调用方决定
	if value == nil {
		return nil, nil
	}
	// 写入失败静默降级，缓存故障不影响业务
	this.Expired(expired).Set(key, value)
	return value, nil
}

// Delete - 删除缓存（链式累积的键、传入的键、各标签下的成员一并删除）
func (this Driver) Delete(key ...string) (ok bool) {
	if this.store == nil {
		return false
	}

	keys := make([]string, 0, len(this.keys)+len(key))
	keys = append(keys, this.keys...)
	for _, item := range key {
		if !utils.Is.Empty(item) {
			keys = append(keys, this.name(item))
		}
	}

	// 根据标签删除成员与标签列表
	this.delTags()

	keys = cast.ToStringSlice(utils.ArrayUnique(keys))
	if len(keys) == 0 {
		return true
	}
	return this.store.Delete(keys...)
}

// DeleteByTag - 按标签整组删除（Tag(tag...).Delete() 的直白别名，语义完全一致；空标签列表不做操作返回 true）
/**
 * @param tag    ...string - 标签名
 * @return ok    bool      - 是否删除成功（空标签列表恒为 true）
 * @example：
 * 	cachex.Cache.DeleteByTag("user") // 等价于 cachex.Cache.Tag("user").Delete()
 */
func (this Driver) DeleteByTag(tag ...string) (ok bool) {
	if len(tag) == 0 {
		return true
	}
	return this.Tag(tag...).Delete()
}

// Clear - 清空缓存
func (this Driver) Clear() (ok bool) {
	if this.store == nil {
		return false
	}
	return this.store.Clear()
}

// Incr - 原子自增 1（固定窗口计数：仅首次自增写入过期时间，过期时间取链式 Expired；不参与标签簿记）
/**
 * @param key string - 缓存键
 * @return count int64 - 自增后的值
 * @return err error - 后端故障时返回错误（调用方可据此 fail-closed）
 * @example：
 * 	count, err := cachex.Cache.Expired(10 * time.Minute).Incr("sms:sign-code:count")
 */
func (this Driver) Incr(key string) (count int64, err error) {
	if this.store == nil || utils.Is.Empty(key) {
		return 0, fmt.Errorf("cachex: store 未初始化或键为空")
	}
	return this.store.Incr(this.name(key), this.expired)
}

// IncrBy - 原子累加 n（固定窗口计数：仅当本次调用创建键时写入过期时间，过期时间取链式 Expired；n 为负等价于自减；不参与标签簿记）
/**
 * @param key string - 缓存键
 * @param n   int64  - 累加量（可为负）
 * @return count int64 - 累加后的值
 * @return err error - 后端故障时返回错误（调用方可据此 fail-closed）
 * @example：
 * 	count, err := cachex.Cache.Expired(24 * time.Hour).IncrBy("apis:spend:m:1001:202608", 100)
 */
func (this Driver) IncrBy(key string, n int64) (count int64, err error) {
	if this.store == nil || utils.Is.Empty(key) {
		return 0, fmt.Errorf("cachex: store 未初始化或键为空")
	}
	return this.store.IncrBy(this.name(key), n, this.expired)
}

// Decr - 原子自减 1（固定窗口计数：仅当本次调用创建键时写入过期时间，过期时间取链式 Expired；键不存在时从 0 起算得 -1；不参与标签簿记）
/**
 * @param key string - 缓存键
 * @return count int64 - 自减后的值
 * @return err error - 后端故障时返回错误（调用方可据此 fail-closed）
 * @example：
 * 	count, err := cachex.Cache.Decr("apis:conc:1001:9")
 */
func (this Driver) Decr(key string) (count int64, err error) {
	if this.store == nil || utils.Is.Empty(key) {
		return 0, fmt.Errorf("cachex: store 未初始化或键为空")
	}
	return this.store.Decr(this.name(key), this.expired)
}

// SetNX - 仅当键不存在时设置（已存在不覆盖、不续期；过期时间取链式 Expired；不参与标签簿记）
/**
 * @param key   string - 缓存键
 * @param value any    - 缓存值（须可 JSON 序列化）
 * @return ok  bool   - 本次是否真正写入（false 表示键已存在）
 * @return err error  - 后端故障时返回错误
 * @example：
 * 	ok, err := cachex.Cache.Expired(30 * time.Minute).SetNX("sms:block", 1)
 */
func (this Driver) SetNX(key string, value any) (ok bool, err error) {
	if this.store == nil || utils.Is.Empty(key) {
		return false, fmt.Errorf("cachex: store 未初始化或键为空")
	}
	return this.store.SetNX(this.name(key), value, this.expired)
}

// TTL - 剩余存活秒数（>0 有效；0 = 不存在或已过期；-1 = 存在但永不过期）
/**
 * @param key string - 缓存键
 * @example：
 * 	seconds, err := cachex.Cache.TTL("sms:block")
 */
func (this Driver) TTL(key string) (seconds int64, err error) {
	if this.store == nil || utils.Is.Empty(key) {
		return 0, fmt.Errorf("cachex: store 未初始化或键为空")
	}
	return this.store.TTL(this.name(key))
}

// name - 缓存键命名规则：前缀 + key 的 MD5 前 16 位（64 位，碰撞概率远低于旧的 32 位哈希）
// 注意：与 Sum32 时代的旧键不兼容，旧键随默认过期时间自然淘汰
func (this Driver) name(key string) string {
	return fmt.Sprintf("%s-%s", this.prefix, utils.Hash.Token(key, 16))
}

// tagName - 标签列表键命名规则：前缀-TAG-大写标签名（与历史数据保持兼容）
func (this Driver) tagName(tag string) string {
	return fmt.Sprintf("%s-TAG-%s", this.prefix, strings.ToUpper(tag))
}

// tagLocks - 标签簿记键控锁：同一标签名的累积簿记串行化，避免并发下读-改-写丢失成员
var tagLocks sync.Map // map[string]*sync.Mutex

// tagLock - 取标签簿记键名对应的锁
func tagLock(name string) *sync.Mutex {
	lock, _ := tagLocks.LoadOrStore(name, &sync.Mutex{})
	return lock.(*sync.Mutex)
}

// shardCount - 分段锁分片数（2 的幂，位运算取模；与 ristretto 内部 shardedMap 分片数对齐）
const shardCount = 256

// shardLocks - 分段锁：按键哈希分片，同一分片内串行、不同分片并行
// 供 memory / file 驱动的 Incr、SetNX 读-改-写临界区使用（redis 驱动原子性在服务端，不需要）
type shardLocks [shardCount]sync.Mutex

// lock - 取键对应分片的锁
func (this *shardLocks) lock(key string) *sync.Mutex {
	// 热路径用 fnv 直接算索引，避免 utils.Hash.Sum32 的字符串往返开销
	h := fnv.New32a()
	_, _ = h.Write([]byte(key))
	return &this[h.Sum32()&(shardCount-1)]
}

// tagMembersMax - 单标签成员簿记上限：超过即改写为溢出哨兵，不再逐成员簿记。
// 高基数键族（如按 IP 一个键）挂标签会让成员列表无限膨胀——每次带标签写入都要
// 读-改-写一个不断变大的列表（文件引擎下是 O(n²) 的磁盘写放大），且标签列表永不过期。
// （用变量是为了让测试可临时调低上限）
var tagMembersMax = 10000

// tagOverflowSentinel - 标签簿记溢出哨兵：成员列表被替换为该哨兵后，
// DeleteByTag 退化为整库清空（缓存是易失语义，过度删除只是缓存未命中，可接受）
const tagOverflowSentinel = "*"

// setTags - 把成员键写入各标签的成员列表（标签列表永不过期；超出 tagMembersMax 改写为溢出哨兵）
func (this Driver) setTags(member string) {
	for _, tag := range this.tags {
		name := this.tagName(tag)
		lock := tagLock(name)
		lock.Lock()
		var keys []string
		if existing := this.store.Get(name); existing != nil {
			keys = cast.ToStringSlice(existing)
		}
		if len(keys) == 1 && keys[0] == tagOverflowSentinel {
			// 已溢出：簿记失去意义，等 DeleteByTag 整清
			lock.Unlock()
			continue
		}
		keys = append(keys, member)
		keys = cast.ToStringSlice(utils.ArrayUnique(keys))
		if len(keys) > tagMembersMax {
			keys = []string{tagOverflowSentinel}
		}
		this.store.Set(name, keys, 0)
		lock.Unlock()
	}
}

// delTags - 删除各标签下的全部成员键与标签列表（溢出哨兵标签退化为整库清空）
func (this Driver) delTags() {
	for _, tag := range this.tags {
		name := this.tagName(tag)
		lock := tagLock(name)
		lock.Lock()
		existing := this.store.Get(name)
		if existing == nil {
			lock.Unlock()
			continue
		}
		keys := cast.ToStringSlice(existing)
		if len(keys) == 1 && keys[0] == tagOverflowSentinel {
			// 簿记溢出：成员已不可枚举，整库清空兜底（否则溢出前写入的键将永久残留）
			this.store.Delete(name)
			this.store.Clear()
			lock.Unlock()
			continue
		}
		if len(keys) > 0 {
			this.store.Delete(keys...)
		}
		this.store.Delete(name)
		lock.Unlock()
	}
}

// ================================== 链式缓存实例 - 结束 ==================================

// parseExpired - 解析过期时间：支持 time.Duration、duration 字符串（如 "5s", "1m"）、数值（按秒）
func parseExpired(value any) time.Duration {
	switch item := value.(type) {
	case time.Duration:
		return item
	case string:
		// 尝试解析为 duration 字符串（例如 `5s`, `1m`）
		if d, err := time.ParseDuration(item); err == nil {
			return d
		}
		if i := cast.ToInt64(item); i > 0 {
			return time.Duration(i) * time.Second
		}
		return cast.ToDuration(item)
	default:
		// 对于数值类型，按秒处理；对于其他类型，尽量转换为 duration
		if cast.ToInt64(value) > 0 {
			return time.Duration(cast.ToInt64(value)) * time.Second
		}
		return cast.ToDuration(value)
	}
}

// storeError - 初始化失败的驱动占位：所有操作返回失败
type storeError struct {
	// 驱动名称
	name string
	// 初始化错误
	err error
}

// Has - 占位实现，返回 false
func (this storeError) Has(string) bool { return false }

// Get - 占位实现，返回 nil
func (this storeError) Get(string) any { return nil }

// Set - 占位实现，返回 false
func (this storeError) Set(string, any, time.Duration) bool { return false }

// Delete - 占位实现，返回 false
func (this storeError) Delete(...string) bool { return false }

// Clear - 占位实现，返回 false
func (this storeError) Clear() bool { return false }

// Incr - 占位实现，返回初始化错误
func (this storeError) Incr(string, time.Duration) (int64, error) { return 0, this.err }

// IncrBy - 占位实现，返回初始化错误
func (this storeError) IncrBy(string, int64, time.Duration) (int64, error) { return 0, this.err }

// Decr - 占位实现，返回初始化错误
func (this storeError) Decr(string, time.Duration) (int64, error) { return 0, this.err }

// SetNX - 占位实现，返回初始化错误
func (this storeError) SetNX(string, any, time.Duration) (bool, error) { return false, this.err }

// TTL - 占位实现，返回初始化错误
func (this storeError) TTL(string) (int64, error) { return 0, this.err }

// 编译期接口校验
var _ Store = storeError{}
