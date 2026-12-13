package cachex

import (
	"errors"
	"fmt"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
	"github.com/spf13/afero"
	"github.com/spf13/cast"
)

// fakeStore - 测试用驱动：内存 map 记录写入，不触发任何网络与磁盘请求
type fakeStore struct {
	// 写入记录：键 -> 值与过期时间
	items map[string]fakeItem
}

// fakeItem - 写入记录项
type fakeItem struct {
	// 缓存值
	value any
	// 过期时间
	expired time.Duration
}

// Has - 判断键是否存在
func (this *fakeStore) Has(key string) bool {
	_, ok := this.items[key]
	return ok
}

// Get - 获取键值
func (this *fakeStore) Get(key string) any {
	item, ok := this.items[key]
	if !ok {
		return nil
	}
	return item.value
}

// Set - 记录键值与过期时间
func (this *fakeStore) Set(key string, value any, expired time.Duration) bool {
	this.items[key] = fakeItem{value: value, expired: expired}
	return true
}

// Delete - 删除键
func (this *fakeStore) Delete(key ...string) bool {
	for _, item := range key {
		delete(this.items, item)
	}
	return true
}

// Clear - 清空全部记录
func (this *fakeStore) Clear() bool {
	this.items = map[string]fakeItem{}
	return true
}

// Incr - 原子自增 1（测试实现：仅首次写入记录过期时间）
func (this *fakeStore) Incr(key string, expired time.Duration) (int64, error) {
	item, ok := this.items[key]
	if !ok {
		this.items[key] = fakeItem{value: int64(1), expired: expired}
		return 1, nil
	}
	count := cast.ToInt64(item.value) + 1
	item.value = count
	this.items[key] = item
	return count, nil
}

// IncrBy - 原子累加 n（测试实现：键由本次调用创建时记录过期时间）
func (this *fakeStore) IncrBy(key string, n int64, expired time.Duration) (int64, error) {
	item, ok := this.items[key]
	if !ok {
		this.items[key] = fakeItem{value: n, expired: expired}
		return n, nil
	}
	count := cast.ToInt64(item.value) + n
	item.value = count
	this.items[key] = item
	return count, nil
}

// Decr - 原子自减 1（测试实现：键由本次调用创建时记录过期时间）
func (this *fakeStore) Decr(key string, expired time.Duration) (int64, error) {
	return this.IncrBy(key, -1, expired)
}

// SetNX - 仅当键不存在时设置（测试实现）
func (this *fakeStore) SetNX(key string, value any, expired time.Duration) (bool, error) {
	if _, ok := this.items[key]; ok {
		return false, nil
	}
	this.items[key] = fakeItem{value: value, expired: expired}
	return true, nil
}

// TTL - 剩余存活秒数（测试实现：不存在返回 0，永不过期返回 -1）
func (this *fakeStore) TTL(key string) (int64, error) {
	item, ok := this.items[key]
	if !ok {
		return 0, nil
	}
	if item.expired <= 0 {
		return -1, nil
	}
	return int64(item.expired / time.Second), nil
}

// registerFake - 注册一个测试驱动并返回其实例（同名覆盖，互不影响）
func registerFake(name string) *fakeStore {
	fake := &fakeStore{items: map[string]fakeItem{}}
	Register(name, func(config Config) (Store, error) {
		return fake, nil
	})
	return fake
}

// TestRegisterAndNew - 验证注册表：内置驱动登记在册、列表有序、注册后能按名称创建、未注册名称报错且提示可用列表
func TestRegisterAndNew(t *testing.T) {

	registerFake("mock")

	names := Names()
	if !sort.StringsAreSorted(names) {
		t.Fatalf("Names() 应返回有序列表，实际: %v", names)
	}

	// 内置驱动应在变量初始化时登记，无需任何 init 调用
	for _, want := range []string{"file", "memory", "redis", "layered", "mock"} {
		if !contains(names, want) {
			t.Fatalf("驱动[%s]应出现在 Names() 中，实际: %v", want, names)
		}
	}

	if _, err := New("mock", Config{}); err != nil {
		t.Fatalf("按已注册名称创建驱动不应报错: %v", err)
	}

	// 未注册名称应报错，且错误中提示可用驱动列表
	if _, err := New("not-exists", Config{}); err == nil || !strings.Contains(err.Error(), "可用") {
		t.Fatalf("未注册的驱动名称应返回带可用列表的错误，实际: %v", err)
	}
}

// contains - 判断字符串切片是否包含目标值
func contains(items []string, target string) bool {
	for _, item := range items {
		if item == target {
			return true
		}
	}
	return false
}

// TestNormConfig - 验证配置归一化：默认值补齐、未知引擎回退、Hash 生成
func TestNormConfig(t *testing.T) {

	conf := normConfig(Config{})

	cases := []struct {
		name string
		got  any
		want any
	}{
		{"引擎默认值", conf.Engine, "file"},
		{"Redis主机默认值", conf.Redis.Host, "127.0.0.1"},
		{"Redis端口默认值", conf.Redis.Port, 6379},
		{"Redis过期默认值", conf.Redis.Expired, 7200},
		{"Redis前缀默认值", conf.Redis.Prefix, "AIDE"},
		{"文件根目录默认值", conf.File.Root, "./runtime/cache"},
		{"文件后缀默认值", conf.File.Suffix, "json"},
		{"文件过期默认值", conf.File.Expired, 7200},
		{"文件前缀默认值", conf.File.Prefix, "AIDE"},
		{"内存最大条目默认值", conf.Memory.MaxEntries, int64(10000)},
		{"内存过期默认值", conf.Memory.Expired, 7200},
		{"内存前缀默认值", conf.Memory.Prefix, "AIDE"},
	}
	for _, item := range cases {
		if item.got != item.want {
			t.Errorf("%s: 期望 %v，实际 %v", item.name, item.want, item.got)
		}
	}

	if conf.Hash == "" {
		t.Error("Hash 应自动生成")
	}

	// 未注册的引擎名称应回退到默认值
	conf = normConfig(Config{Engine: "unknown"})
	if conf.Engine != "file" {
		t.Errorf("未知引擎应回退默认值，实际: %s", conf.Engine)
	}

	// defaultContext：按引擎取对应分段的前缀与过期时间
	ctx := defaultContext("memory", conf)
	if ctx.prefix != "AIDE" || ctx.expired != 7200*time.Second {
		t.Errorf("memory 段应取默认前缀与过期，实际: %+v", ctx)
	}
	custom := normConfig(Config{Memory: MemoryConfig{Prefix: "MEM", Expired: 60}})
	ctx = defaultContext("memory", custom)
	if ctx.prefix != "MEM" || ctx.expired != time.Minute {
		t.Errorf("memory 段应取自定义前缀与过期，实际: %+v", ctx)
	}
	// layered 复用 Memory 段（两层共用 Driver 命名的同一键）
	ctx = defaultContext("layered", custom)
	if ctx.prefix != "MEM" || ctx.expired != time.Minute {
		t.Errorf("layered 段应复用 memory 段配置，实际: %+v", ctx)
	}
	ctx = defaultContext("unknown", conf)
	if ctx.prefix != conf.File.Prefix || ctx.expired != time.Duration(conf.File.Expired)*time.Second {
		t.Errorf("未知引擎应回退 file 段，实际: %+v", ctx)
	}
}

// TestParseExpired - 验证过期时间解析：Duration、duration 字符串、数值按秒
func TestParseExpired(t *testing.T) {

	cases := []struct {
		name  string
		input any
		want  time.Duration
	}{
		{"Duration 类型", 5 * time.Second, 5 * time.Second},
		{"duration 字符串", "1m", time.Minute},
		{"数字字符串按秒", "60", 60 * time.Second},
		{"整数按秒", 60, 60 * time.Second},
		{"int64 按秒", int64(10), 10 * time.Second},
		{"非法字符串", "abc", 0},
	}
	for _, item := range cases {
		if got := parseExpired(item.input); got != item.want {
			t.Errorf("%s: 期望 %v，实际 %v", item.name, item.want, got)
		}
	}
}

// TestDriverChain - 验证链式实例：值语义上下文隔离、链式参数透传
func TestDriverChain(t *testing.T) {

	fake := registerFake("mock")

	base := NewDriver(fake, "TEST", time.Hour)
	child := base.Tag("a", "b").Key("k1").Expired(60)

	// 值语义：链式调用不影响原实例
	if len(base.tags) != 0 || len(base.keys) != 0 || base.expired != time.Hour {
		t.Fatal("链式调用不应修改原实例的上下文")
	}

	if !child.Set("x", "1") {
		t.Fatal("链式设置缓存不应失败")
	}

	// 过期时间应透传到底层驱动
	if item := fake.items[child.name("x")]; item.expired != time.Minute {
		t.Fatalf("链式过期时间应透传，实际: %v", item.expired)
	}

	// 底层驱动为 nil 时各操作应安全返回失败
	var empty Driver
	if empty.Set("x", "1") || empty.Has("x") || empty.Get("x") != nil || empty.Delete("x") || empty.Clear() {
		t.Fatal("底层驱动为空时应返回失败")
	}
}

// TestDriverCrud - 验证链式实例的增删查改与清空
func TestDriverCrud(t *testing.T) {

	fake := registerFake("mock")
	driver := NewDriver(fake, "TEST", time.Hour)

	if !driver.Set("foo", map[string]any{"a": 1}) {
		t.Fatal("Set 不应失败")
	}
	if !driver.Has("foo") {
		t.Fatal("Set 后 Has 应为 true")
	}
	if got := driver.Get("foo"); cast.ToInt(cast.ToStringMap(got)["a"]) != 1 {
		t.Fatalf("Get 应返回写入的值，实际: %+v", got)
	}

	driver.Delete("foo")
	if driver.Has("foo") {
		t.Fatal("Delete 后 Has 应为 false")
	}

	// Key 链式累积的键应随 Delete 一并删除
	driver.Set("a", 1)
	driver.Set("b", 2)
	driver.Key("a", "b").Delete()
	if driver.Has("a") || driver.Has("b") {
		t.Fatal("Key 累积的键应一并删除")
	}

	// Clear 应清空全部
	driver.Set("c", 3)
	driver.Clear()
	if driver.Has("c") {
		t.Fatal("Clear 后缓存应清空")
	}
}

// TestDriverRemember - 验证读穿缓存：命中不执行回源、未命中回源并写缓存、错误透传不写缓存、nil 值不写缓存
func TestDriverRemember(t *testing.T) {

	fake := registerFake("mock")
	driver := NewDriver(fake, "AIDE", time.Minute)

	// 预置命中键（默认过期时间 1 分钟）
	driver.Set("hit", "cached")

	failed := errors.New("回源失败")
	cases := []struct {
		name        string
		key         string
		expired     any
		fn          func() (any, error)
		want        any
		wantErr     bool
		wantCalled  bool
		wantCached  bool
		wantExpired time.Duration
	}{
		{"命中直接返回缓存值", "hit", 2 * time.Hour, func() (any, error) { return "fresh", nil }, "cached", false, false, true, time.Minute},
		{"未命中回源并写缓存", "miss", 2 * time.Hour, func() (any, error) { return "fresh", nil }, "fresh", false, true, true, 2 * time.Hour},
		{"回源错误透传且不写缓存", "fail", time.Minute, func() (any, error) { return "ignored", failed }, nil, true, true, false, 0},
		{"回源 nil 不写缓存", "empty", time.Minute, func() (any, error) { return nil, nil }, nil, false, true, false, 0},
	}
	for _, item := range cases {
		called := false
		fn := item.fn
		value, err := driver.Remember(item.key, item.expired, func() (any, error) {
			called = true
			return fn()
		})
		if (err != nil) != item.wantErr {
			t.Errorf("%s: 错误预期不符，实际: %v", item.name, err)
		}
		if item.wantErr && !errors.Is(err, failed) {
			t.Errorf("%s: 回源错误应原样透传，实际: %v", item.name, err)
		}
		if value != item.want {
			t.Errorf("%s: 返回值预期 %v，实际 %v", item.name, item.want, value)
		}
		if called != item.wantCalled {
			t.Errorf("%s: 回源调用预期 %v，实际 %v", item.name, item.wantCalled, called)
		}
		if driver.Has(item.key) != item.wantCached {
			t.Errorf("%s: 缓存写入预期 %v，实际 %v", item.name, item.wantCached, driver.Has(item.key))
		}
		if item.wantCached {
			if got := fake.items[driver.name(item.key)].expired; got != item.wantExpired {
				t.Errorf("%s: 缓存过期预期 %v，实际 %v", item.name, item.wantExpired, got)
			}
		}
	}

	// 缓存写入失败不视为错误：降级返回回源结果（storeError 的 Set 恒失败）
	broken := NewDriver(storeError{name: "broken", err: failed}, "AIDE", time.Minute)
	if value, err := broken.Remember("k", time.Minute, func() (any, error) { return "v", nil }); err != nil || value != "v" {
		t.Fatalf("缓存写入失败应降级返回回源结果，实际: %v, err=%v", value, err)
	}
}

// TestDriverTags - 验证标签簿记：成员累积（旧版 Redis 标签会被覆盖的回归）、按标签整组删除
func TestDriverTags(t *testing.T) {

	fake := registerFake("mock")
	driver := NewDriver(fake, "AIDE", time.Hour)

	driver.Tag("user").Set("k1", "v1")
	driver.Tag("user").Set("k2", "v2")

	// 标签成员列表应累积两个成员（旧版实现每次覆盖只剩最后一个）
	members := cast.ToStringSlice(fake.Get("AIDE-TAG-USER"))
	if len(members) != 2 || !contains(members, driver.name("k1")) || !contains(members, driver.name("k2")) {
		t.Fatalf("标签成员应累积，实际: %v", members)
	}

	// 同一成员重复写入不应重复簿记
	driver.Tag("user").Set("k1", "v1-again")
	if members = cast.ToStringSlice(fake.Get("AIDE-TAG-USER")); len(members) != 2 {
		t.Fatalf("同一成员不应重复簿记，实际: %v", members)
	}

	// 按标签删除：成员与标签列表一并删除
	driver.Tag("user").Delete()
	if driver.Has("k1") || driver.Has("k2") {
		t.Fatal("按标签删除后成员应全部移除")
	}
	if fake.Has("AIDE-TAG-USER") {
		t.Fatal("按标签删除后标签列表应移除")
	}
}

// TestDriverDeleteByTag - 验证标签整组删除别名：空标签列表不动作、单/多标签成员与标签列表一并删除
func TestDriverDeleteByTag(t *testing.T) {

	cases := []struct {
		name string
		tags []string
		// 期望删除后仍存在的键（不存在的键恒为 false）
		want map[string]bool
	}{
		{"空标签列表不动作", nil, map[string]bool{"k1": true, "k2": true, "g1": true}},
		{"单标签整组删除", []string{"user"}, map[string]bool{"k1": false, "k2": false, "g1": true}},
		{"多标签整组删除", []string{"user", "goods"}, map[string]bool{"k1": false, "k2": false, "g1": false}},
	}
	for _, item := range cases {
		fake := registerFake("mock")
		driver := NewDriver(fake, "AIDE", time.Minute)
		driver.Tag("user").Set("k1", "v1")
		driver.Tag("user").Set("k2", "v2")
		driver.Tag("goods").Set("g1", "v1")

		if !driver.DeleteByTag(item.tags...) {
			t.Errorf("%s: DeleteByTag 应返回 true", item.name)
		}
		for key, want := range item.want {
			if got := driver.Has(key); got != want {
				t.Errorf("%s: 键[%s]存在性预期 %v，实际 %v", item.name, key, want, got)
			}
		}
		for _, tag := range []string{"user", "goods"} {
			deleted := false
			for _, selected := range item.tags {
				if tag == selected {
					deleted = true
				}
			}
			if exists := fake.Has(driver.tagName(tag)); exists == deleted {
				t.Errorf("%s: 标签[%s]列表存在性与预期不符（期望已删除: %v）", item.name, tag, deleted)
			}
		}
	}
}

// TestFileStore - 验证文件驱动：基于内存文件系统的真实读写、过期语义、落盘命名
func TestFileStore(t *testing.T) {

	store := &FileStore{Fs: afero.NewMemMapFs(), Config: FileConfig{Root: "cache", Suffix: "json"}}

	// expired <= 0 表示永不过期
	if !store.Set("k", "v", 0) {
		t.Fatal("Set 不应失败")
	}
	if !store.Has("k") || store.Get("k") != "v" {
		t.Fatal("Set 后应能读到写入的值")
	}

	// 落盘文件应追加后缀并写入分片子目录（分片稀释单目录条目数）
	if exist, _ := afero.Exists(store.Fs, store.dest("k")); !exist {
		t.Fatal("落盘文件应为 根目录/分片/键名.后缀 格式")
	}
	if shard := path.Base(path.Dir(store.dest("k"))); !isShardDir(shard) {
		t.Fatalf("分片目录应为 2 位小写十六进制，实际: %s", shard)
	}

	// 对象值应 JSON 往返
	store.Set("obj", map[string]any{"a": 1}, time.Hour)
	if got := store.Get("obj"); cast.ToInt(cast.ToStringMap(got)["a"]) != 1 {
		t.Fatalf("对象值应 JSON 往返，实际: %+v", got)
	}

	// 过期后视为不存在（落盘为秒级时间戳，等待需越过秒边界）
	store.Set("e", "v", time.Second)
	time.Sleep(2100 * time.Millisecond)
	if store.Has("e") || store.Get("e") != nil {
		t.Fatal("过期缓存应视为不存在")
	}

	// 删除与清空
	store.Delete("k")
	if store.Has("k") {
		t.Fatal("Delete 后缓存应移除")
	}
	if !store.Clear() || store.Has("obj") {
		t.Fatal("Clear 后缓存应清空")
	}
	if exist, _ := afero.Exists(store.Fs, "cache"); !exist {
		t.Fatal("Clear 后应重建根目录")
	}
}

// TestControllerInitAndReload - 验证控制器：配置注入后全局实例生效，Hash 变化时热重载
func TestControllerInitAndReload(t *testing.T) {

	fake := registerFake("mock")

	inst := &Controller{}
	inst.Init(Config{Engine: "mock"})

	if !inst.HasConfig {
		t.Fatal("注入配置后 HasConfig 应为 true")
	}

	// 全局链式实例应能读写
	if !Cache.Set("foo", "bar") || Cache.Get("foo") != "bar" {
		t.Fatal("全局实例应路由到已注册驱动")
	}
	if !fake.Has(Cache.name("foo")) {
		t.Fatal("全局实例底层应为已注册驱动")
	}

	// Hash 未变化时不重载，变化后才重载
	hashBefore := inst.Hash
	inst.ReloadIfChanged()
	if inst.Hash != hashBefore {
		t.Fatal("配置未变化时不应重载")
	}

	other := registerFake("mock2")
	inst.ReloadIfChanged(Config{Engine: "mock2"})
	if !Cache.Set("x", "y") || !other.Has(Cache.name("x")) {
		t.Fatal("配置变化后应重载到新注册的驱动")
	}

	// 测试结束后恢复默认门面，避免影响其他用例
	inst.HasConfig = false
	inst.useDefault()
}

// TestStoreError - 验证驱动初始化失败的占位实现：所有操作返回失败
func TestStoreError(t *testing.T) {

	Register("broken", func(config Config) (Store, error) {
		return nil, errors.New("连接失败")
	})

	inst := &Controller{}
	inst.Init(Config{Engine: "broken"})

	if Cache.Set("x", "y") || Cache.Has("x") || Cache.Get("x") != nil || Cache.Delete("x") || Cache.Clear() {
		t.Fatal("初始化失败的驱动应所有操作返回失败")
	}

	// 原子方法应返回初始化错误（fail-closed 场景依赖该错误感知后端故障）
	if _, err := Cache.Incr("x"); err == nil {
		t.Fatal("初始化失败的驱动 Incr 应返回错误")
	}
	if _, err := Cache.IncrBy("x", 1); err == nil {
		t.Fatal("初始化失败的驱动 IncrBy 应返回错误")
	}
	if _, err := Cache.Decr("x"); err == nil {
		t.Fatal("初始化失败的驱动 Decr 应返回错误")
	}
	if _, err := Cache.SetNX("x", 1); err == nil {
		t.Fatal("初始化失败的驱动 SetNX 应返回错误")
	}
	if _, err := Cache.TTL("x"); err == nil {
		t.Fatal("初始化失败的驱动 TTL 应返回错误")
	}

	inst.HasConfig = false
	inst.useDefault()
}

// TestDriverTagsConcurrent - 验证并发下同标签簿记不丢成员（键控锁回归测试）
func TestDriverTagsConcurrent(t *testing.T) {

	store := &FileStore{Fs: afero.NewMemMapFs(), Config: FileConfig{Root: "cache", Suffix: "json"}}
	driver := NewDriver(store, "AIDE", 7200*time.Second)

	const total = 20
	var group sync.WaitGroup
	for i := 0; i < total; i++ {
		group.Add(1)
		go func(i int) {
			defer group.Done()
			if !driver.Tag("user").Set(fmt.Sprintf("k%d", i), i) {
				t.Errorf("并发写入 k%d 失败", i)
			}
		}(i)
	}
	group.Wait()

	// 标签成员列表应完整记录全部 20 个键
	members := cast.ToStringSlice(store.Get("AIDE-TAG-USER"))
	if len(members) != total {
		t.Fatalf("标签成员数应为 %d，实际 %d：%v", total, len(members), members)
	}

	// 按标签删除后成员键与标签列表应一并清除
	if !driver.Tag("user").Delete() {
		t.Fatal("按标签删除失败")
	}
	if store.Get("AIDE-TAG-USER") != nil || store.Has(driver.name("k0")) {
		t.Fatal("按标签删除后成员与标签列表应已清除")
	}
}

// TestDriverIncrSetNxTtl - 验证链式实例的原子方法：自增序列、过期时间透传、占位不覆盖、存活查询、空驱动返回错误
func TestDriverIncrSetNxTtl(t *testing.T) {

	fake := registerFake("mock")
	driver := NewDriver(fake, "TEST", time.Minute)

	// 自增序列与过期时间透传（仅首次写入记录）
	for want := int64(1); want <= 3; want++ {
		count, err := driver.Incr("counter")
		if err != nil || count != want {
			t.Fatalf("自增应为 %d，实际: %d, err=%v", want, count, err)
		}
	}
	if item := fake.items[driver.name("counter")]; item.expired != time.Minute {
		t.Fatalf("链式过期时间应透传到 Incr，实际: %v", item.expired)
	}

	// SetNX：已存在不覆盖，不存在则写入
	if ok, _ := driver.SetNX("counter", 99); ok {
		t.Fatal("键已存在时 SetNX 应返回 false")
	}
	if got := cast.ToInt64(fake.items[driver.name("counter")].value); got != 3 {
		t.Fatalf("SetNX 不应覆盖已有值，实际: %d", got)
	}
	if ok, _ := driver.SetNX("fresh", 1); !ok {
		t.Fatal("键不存在时 SetNX 应返回 true")
	}

	// TTL：有窗口返回剩余秒，永不过期返回 -1，不存在返回 0
	if seconds, _ := driver.TTL("counter"); seconds != 60 {
		t.Fatalf("TTL 应返回窗口秒数，实际: %d", seconds)
	}
	forever := NewDriver(fake, "TEST", 0)
	if _, err := forever.SetNX("forever", 1); err != nil {
		t.Fatal(err)
	}
	if seconds, _ := forever.TTL("forever"); seconds != -1 {
		t.Fatalf("永不过期的键 TTL 应为 -1，实际: %d", seconds)
	}
	if seconds, _ := driver.TTL("missing"); seconds != 0 {
		t.Fatalf("不存在的键 TTL 应为 0，实际: %d", seconds)
	}

	// 底层驱动为 nil 时应返回错误
	var empty Driver
	if _, err := empty.Incr("x"); err == nil {
		t.Fatal("底层驱动为空时 Incr 应返回错误")
	}
	if _, err := empty.SetNX("x", 1); err == nil {
		t.Fatal("底层驱动为空时 SetNX 应返回错误")
	}
	if _, err := empty.TTL("x"); err == nil {
		t.Fatal("底层驱动为空时 TTL 应返回错误")
	}
}

// TestDriverIncrByDecr - 验证链式实例的增减方法：累加/自减序列、过期时间透传、空驱动返回错误
func TestDriverIncrByDecr(t *testing.T) {

	fake := registerFake("mock")
	driver := NewDriver(fake, "TEST", time.Minute)

	// 新建键：从 0 起算并透传链式过期时间
	if count, err := driver.IncrBy("quota", 25); err != nil || count != 25 {
		t.Fatalf("首次累加应为 25，实际: %d, err=%v", count, err)
	}
	if item := fake.items[driver.name("quota")]; item.expired != time.Minute {
		t.Fatalf("链式过期时间应透传到 IncrBy，实际: %v", item.expired)
	}

	// 已有键：继续累加且不改写原过期时间（固定窗口语义）
	if count, err := driver.Expired(time.Hour).IncrBy("quota", 5); err != nil || count != 30 {
		t.Fatalf("累加应为 30，实际: %d, err=%v", count, err)
	}
	if item := fake.items[driver.name("quota")]; item.expired != time.Minute {
		t.Fatalf("已有键累加不应改写过期时间，实际: %v", item.expired)
	}

	// 自减：已有键递减，键不存在时从 0 起算得 -1
	if count, err := driver.Decr("quota"); err != nil || count != 29 {
		t.Fatalf("自减应为 29，实际: %d, err=%v", count, err)
	}
	if count, err := driver.Decr("missing"); err != nil || count != -1 {
		t.Fatalf("键不存在时自减应为 -1，实际: %d, err=%v", count, err)
	}

	// 底层驱动为 nil 时应返回错误
	var empty Driver
	if _, err := empty.IncrBy("x", 1); err == nil {
		t.Fatal("底层驱动为空时 IncrBy 应返回错误")
	}
	if _, err := empty.Decr("x"); err == nil {
		t.Fatal("底层驱动为空时 Decr 应返回错误")
	}
}

// TestFileStoreAtomic - 验证文件驱动的原子方法：固定窗口自增、过期时间保留、SetNX、TTL 映射、过期重计
func TestFileStoreAtomic(t *testing.T) {

	store := &FileStore{Fs: afero.NewMemMapFs(), Config: FileConfig{Root: "cache", Suffix: "json"}}

	// 固定窗口：首次自增写入过期时间，后续自增保留原时间戳
	if count, _ := store.Incr("c", 10*time.Minute); count != 1 {
		t.Fatalf("首次自增应为 1，实际: %d", count)
	}
	row, _ := store.read(store.dest("c"))
	if count, _ := store.Incr("c", time.Hour); count != 2 {
		t.Fatalf("第二次自增应为 2，实际: %d", count)
	}
	row2, _ := store.read(store.dest("c"))
	if row.Expired != row2.Expired {
		t.Fatalf("后续自增不应改写过期时间戳: %d → %d", row.Expired, row2.Expired)
	}

	// TTL：窗口内返回剩余秒（秒级精度，容差 2 秒），永不过期返回 -1，不存在返回 0
	if seconds, _ := store.TTL("c"); seconds < 598 || seconds > 600 {
		t.Fatalf("TTL 应接近 600 秒，实际: %d", seconds)
	}
	store.Set("f", "v", 0)
	if seconds, _ := store.TTL("f"); seconds != -1 {
		t.Fatalf("永不过期的键 TTL 应为 -1，实际: %d", seconds)
	}
	if seconds, _ := store.TTL("none"); seconds != 0 {
		t.Fatalf("不存在的键 TTL 应为 0，实际: %d", seconds)
	}

	// SetNX：已存在不覆盖，不存在则写入
	if ok, _ := store.SetNX("c", 99, time.Minute); ok {
		t.Fatal("键已存在时 SetNX 应返回 false")
	}
	if count, _ := store.Incr("c", 0); count != 3 {
		t.Fatalf("SetNX 不应覆盖已有值，实际计数: %d", count)
	}
	if ok, _ := store.SetNX("n", 1, time.Minute); !ok {
		t.Fatal("键不存在时 SetNX 应返回 true")
	}

	// 窗口过期后从 1 重新计数（落盘为秒级时间戳，等待需越过秒边界）
	if _, err := store.Incr("e", time.Second); err != nil {
		t.Fatal(err)
	}
	time.Sleep(2100 * time.Millisecond)
	if count, _ := store.Incr("e", 10*time.Minute); count != 1 {
		t.Fatalf("窗口过期后应重新从 1 计数，实际: %d", count)
	}
}

// TestFileStoreIncrConcurrent - 验证并发自增计数准确（互斥锁回归测试）
func TestFileStoreIncrConcurrent(t *testing.T) {

	store := &FileStore{Fs: afero.NewMemMapFs(), Config: FileConfig{Root: "cache", Suffix: "json"}}

	const goroutines = 50
	const each = 4
	var group sync.WaitGroup
	for i := 0; i < goroutines; i++ {
		group.Add(1)
		go func() {
			defer group.Done()
			for j := 0; j < each; j++ {
				if _, err := store.Incr("c", 10*time.Minute); err != nil {
					t.Errorf("并发自增失败: %v", err)
				}
			}
		}()
	}
	group.Wait()

	count, _ := store.Incr("c", 0)
	if want := int64(goroutines*each + 1); count != want {
		t.Fatalf("并发自增计数应准确为 %d，实际: %d", want, count)
	}
}

// TestFileStoreIncrByDecr - 验证文件驱动的增减方法：从 0 起算、固定窗口只写一次过期时间、n 可为负、过期后重开窗口
func TestFileStoreIncrByDecr(t *testing.T) {

	store := &FileStore{Fs: afero.NewMemMapFs(), Config: FileConfig{Root: "cache", Suffix: "json"}}

	// 键不存在时从 0 起算：累加得 n
	if count, _ := store.IncrBy("c", 100, 10*time.Minute); count != 100 {
		t.Fatalf("首次累加应为 100，实际: %d", count)
	}
	row, _ := store.read(store.dest("c"))
	// 已有键累加：保留原过期时间戳，n 为负等价于自减
	if count, _ := store.IncrBy("c", -30, time.Hour); count != 70 {
		t.Fatalf("负数累加应等价于自减，实际: %d", count)
	}
	row2, _ := store.read(store.dest("c"))
	if row.Expired != row2.Expired {
		t.Fatalf("已有键累加不应改写过期时间戳: %d → %d", row.Expired, row2.Expired)
	}
	if seconds, _ := store.TTL("c"); seconds < 598 || seconds > 600 {
		t.Fatalf("TTL 应接近 600 秒，实际: %d", seconds)
	}

	// 自减序列；键不存在时从 0 起算得 -1 并按传入窗口写入过期时间
	if count, _ := store.Decr("c", 10*time.Minute); count != 69 {
		t.Fatalf("自减应为 69，实际: %d", count)
	}
	if count, _ := store.Decr("gate", 10*time.Minute); count != -1 {
		t.Fatalf("键不存在时自减应为 -1，实际: %d", count)
	}
	if seconds, _ := store.TTL("gate"); seconds < 598 || seconds > 600 {
		t.Fatalf("新建键应写入过期时间，TTL 应接近 600 秒，实际: %d", seconds)
	}

	// 窗口过期后重新从 0 起算并重写过期时间（落盘为秒级时间戳，等待需越过秒边界）
	if _, err := store.IncrBy("e", 5, time.Second); err != nil {
		t.Fatal(err)
	}
	time.Sleep(2100 * time.Millisecond)
	if count, _ := store.IncrBy("e", 5, 10*time.Minute); count != 5 {
		t.Fatalf("窗口过期后应重新从 0 起算，实际: %d", count)
	}
}

// TestFileStoreDecrOnFreshRoot - 验证全新存储目录（多级不存在）首次 IncrBy/Decr/Incr 也能落盘：目录创建收敛在 write 内部
func TestFileStoreDecrOnFreshRoot(t *testing.T) {

	// 真实文件系统 + 尚不存在的多级目录：复现「全新部署首次原子方法报路径不存在」的回归
	root := filepath.Join(t.TempDir(), "cache", "nested")
	store := &FileStore{Fs: afero.NewOsFs(), Config: FileConfig{Root: root, Suffix: "json"}}

	if count, err := store.Decr("gate", 10*time.Minute); err != nil || count != -1 {
		t.Fatalf("全新目录首次自减应为 -1，实际: %d, err=%v", count, err)
	}
	if count, err := store.IncrBy("quota", 70, 10*time.Minute); err != nil || count != 70 {
		t.Fatalf("全新目录首次累加应为 70，实际: %d, err=%v", count, err)
	}
	if count, err := store.Incr("hit", 10*time.Minute); err != nil || count != 1 {
		t.Fatalf("全新目录首次自增应为 1，实际: %d, err=%v", count, err)
	}

	// 落盘可回读（目录确实建好、JSON 写入成功）
	if got := cast.ToInt64(store.Get("quota")); got != 70 {
		t.Fatalf("全新目录落盘后应可回读 70，实际: %d", got)
	}
	if seconds, _ := store.TTL("gate"); seconds < 598 || seconds > 600 {
		t.Fatalf("全新目录自减应写入过期时间，TTL 应接近 600 秒，实际: %d", seconds)
	}
}

// TestFileStoreIncrByDecrConcurrent - 验证文件驱动并发增减：闸门场景（进入累加、退出自减）计数不丢，
// 并追加不平衡段（只累加不自减）以暴露对称丢更新
func TestFileStoreIncrByDecrConcurrent(t *testing.T) {

	store := &FileStore{Fs: afero.NewMemMapFs(), Config: FileConfig{Root: "cache", Suffix: "json"}}

	const goroutines = 50
	const each = 4
	var group sync.WaitGroup
	for i := 0; i < goroutines; i++ {
		group.Add(1)
		go func() {
			defer group.Done()
			for j := 0; j < each; j++ {
				if _, err := store.IncrBy("gate", 1, 10*time.Minute); err != nil {
					t.Errorf("并发累加失败: %v", err)
				}
				if _, err := store.Decr("gate", 10*time.Minute); err != nil {
					t.Errorf("并发自减失败: %v", err)
				}
			}
		}()
	}
	group.Wait()

	// 进入与退出次数相同，最终计数应精确归零（同键读-改-写未丢更新）
	if got := cast.ToInt64(store.Get("gate")); got != 0 {
		t.Fatalf("并发增减配平后计数应为 0，实际: %d", got)
	}

	// 不平衡段：只累加不自减，计数必须恰为总次数（对称丢更新在配平段可能互相抵消，这里无法掩盖）
	var burst sync.WaitGroup
	for i := 0; i < goroutines; i++ {
		burst.Add(1)
		go func() {
			defer burst.Done()
			for j := 0; j < each; j++ {
				if _, err := store.IncrBy("burst", 1, 10*time.Minute); err != nil {
					t.Errorf("并发累加失败: %v", err)
				}
			}
		}()
	}
	burst.Wait()
	if got := cast.ToInt64(store.Get("burst")); got != goroutines*each {
		t.Fatalf("不平衡段并发累加应恰为 %d，实际: %d", goroutines*each, got)
	}
}

// TestRedisStoreAtomic - 验证 Redis 驱动的原子方法（miniredis 进程内实例，不触网；Incr 走 Lua 脚本路径）
func TestRedisStoreAtomic(t *testing.T) {

	server := miniredis.RunT(t)

	store := &RedisStore{
		Client: redis.NewClient(&redis.Options{Addr: server.Addr()}),
		Config: RedisConfig{Host: "127.0.0.1", Port: cast.ToInt(server.Port())},
	}

	// 自增序列（Lua 脚本原子执行）
	for want := int64(1); want <= 3; want++ {
		count, err := store.Incr("c", 10*time.Minute)
		if err != nil || count != want {
			t.Fatalf("自增应为 %d，实际: %d, err=%v", want, count, err)
		}
	}
	// 首次自增已写入过期时间
	if seconds, _ := store.TTL("c"); seconds < 598 || seconds > 600 {
		t.Fatalf("TTL 应接近 600 秒，实际: %d", seconds)
	}
	// 永不过期返回 -1
	if _, err := store.Incr("f", 0); err != nil {
		t.Fatal(err)
	}
	if seconds, _ := store.TTL("f"); seconds != -1 {
		t.Fatalf("永不过期的键 TTL 应为 -1，实际: %d", seconds)
	}
	// 不存在返回 0
	if seconds, _ := store.TTL("none"); seconds != 0 {
		t.Fatalf("不存在的键 TTL 应为 0，实际: %d", seconds)
	}

	// SetNX：已存在不覆盖、不续期，不存在则写入
	if ok, _ := store.SetNX("c", 99, time.Hour); ok {
		t.Fatal("键已存在时 SetNX 应返回 false")
	}
	if got := cast.ToInt64(store.Get("c")); got != 3 {
		t.Fatalf("SetNX 不应覆盖已有值，实际: %d", got)
	}
	if ok, _ := store.SetNX("n", 1, 10*time.Minute); !ok {
		t.Fatal("键不存在时 SetNX 应返回 true")
	}
}

// TestRedisStoreIncrByDecr - 验证 Redis 驱动的增减方法（miniredis 进程内实例，不触网；走 Lua 脚本路径）
func TestRedisStoreIncrByDecr(t *testing.T) {

	server := miniredis.RunT(t)

	store := &RedisStore{
		Client: redis.NewClient(&redis.Options{Addr: server.Addr()}),
		Config: RedisConfig{Host: "127.0.0.1", Port: cast.ToInt(server.Port())},
	}

	// 键不存在时从 0 起算，新建键写入过期时间
	if count, err := store.IncrBy("c", 100, 10*time.Minute); err != nil || count != 100 {
		t.Fatalf("首次累加应为 100，实际: %d, err=%v", count, err)
	}
	if seconds, _ := store.TTL("c"); seconds < 598 || seconds > 600 {
		t.Fatalf("新建键应写入过期时间，TTL 应接近 600 秒，实际: %d", seconds)
	}

	// 已有键累加与自减均不续期（固定窗口语义），n 为负等价于自减
	if count, err := store.IncrBy("c", -30, time.Hour); err != nil || count != 70 {
		t.Fatalf("负数累加应为 70，实际: %d, err=%v", count, err)
	}
	if seconds, _ := store.TTL("c"); seconds < 598 || seconds > 600 {
		t.Fatalf("已有键累加不应续期，TTL 应接近 600 秒，实际: %d", seconds)
	}
	if count, err := store.Decr("c", 10*time.Minute); err != nil || count != 69 {
		t.Fatalf("自减应为 69，实际: %d, err=%v", count, err)
	}
	if seconds, _ := store.TTL("c"); seconds < 598 || seconds > 600 {
		t.Fatalf("已有键自减不应续期，TTL 应接近 600 秒，实际: %d", seconds)
	}

	// 键不存在时自减得 -1（与 Redis DECR 口径一致），expired <= 0 表示永不过期
	if count, err := store.Decr("f", 0); err != nil || count != -1 {
		t.Fatalf("键不存在时自减应为 -1，实际: %d, err=%v", count, err)
	}
	if seconds, _ := store.TTL("f"); seconds != -1 {
		t.Fatalf("expired <= 0 时新建键应永不过期，实际 TTL: %d", seconds)
	}
}

// newMemory - 构建内存驱动测试实例（自动注册清理时关闭，避免测试进程泄漏 ristretto goroutine）
func newMemory(t *testing.T, conf MemoryConfig) *MemoryStore {
	t.Helper()
	// 工厂契约要求配置已归一化（与 setActive/New 的调用路径一致）
	store, err := newMemoryStore(normConfig(Config{Memory: conf}))
	if err != nil {
		t.Fatalf("构建内存驱动失败: %v", err)
	}
	t.Cleanup(func() { _ = store.(*MemoryStore).Close() })
	return store.(*MemoryStore)
}

// TestMemoryStore - 验证内存驱动：读写、类型保留、TTL 三态、过期、删除清空、Close 幂等与关闭后行为
func TestMemoryStore(t *testing.T) {

	store := newMemory(t, MemoryConfig{})

	// 永不过期读写
	if !store.Set("k", "v", 0) {
		t.Fatal("Set 不应失败")
	}
	if !store.Has("k") || store.Get("k") != "v" {
		t.Fatal("Set 后应能读到写入的值")
	}

	// 类型保留：内存驱动不经 JSON 往返，int64 不应变成 float64
	store.Set("n", int64(42), 0)
	if got, ok := store.Get("n").(int64); !ok || got != 42 {
		t.Fatalf("内存驱动应保留原始类型，实际: %+v", store.Get("n"))
	}

	// TTL 三态：永不过期 -1、带窗口 >0、不存在 0
	if seconds, _ := store.TTL("k"); seconds != -1 {
		t.Fatalf("永不过期的键 TTL 应为 -1，实际: %d", seconds)
	}
	store.Set("e", "v", 2*time.Second)
	if seconds, _ := store.TTL("e"); seconds <= 0 || seconds > 2 {
		t.Fatalf("带窗口的键 TTL 应在 (0,2] 秒内，实际: %d", seconds)
	}
	if seconds, _ := store.TTL("none"); seconds != 0 {
		t.Fatalf("不存在的键 TTL 应为 0，实际: %d", seconds)
	}

	// 过期后视为不存在（短 TTL + 睡眠，Get 惰性判定过期）
	store.Set("x", "v", 100*time.Millisecond)
	time.Sleep(200 * time.Millisecond)
	if store.Has("x") || store.Get("x") != nil {
		t.Fatal("过期缓存应视为不存在")
	}

	// 删除与清空
	store.Delete("k")
	if store.Has("k") {
		t.Fatal("Delete 后缓存应移除")
	}
	store.Set("c", 1, 0)
	if !store.Clear() || store.Has("c") {
		t.Fatal("Clear 后缓存应清空")
	}

	// Close 幂等：连续两次不报错；关闭后读写全部失败
	if err := store.Close(); err != nil {
		t.Fatalf("首次 Close 不应报错: %v", err)
	}
	if err := store.Close(); err != nil {
		t.Fatalf("重复 Close 应幂等: %v", err)
	}
	if store.Set("a", "b", 0) || store.Has("a") || store.Get("a") != nil {
		t.Fatal("关闭后所有读写应返回失败")
	}
}

// TestMemoryStoreAtomic - 验证内存驱动原子方法：固定窗口自增、过期保留、SetNX 不覆盖不续期、TTL 映射、过期重计
func TestMemoryStoreAtomic(t *testing.T) {

	store := newMemory(t, MemoryConfig{})

	// 固定窗口：首次自增写入过期时间，后续自增保留原时间戳
	if count, _ := store.Incr("c", 10*time.Minute); count != 1 {
		t.Fatalf("首次自增应为 1，实际: %d", count)
	}
	if count, _ := store.Incr("c", time.Hour); count != 2 {
		t.Fatalf("第二次自增应为 2，实际: %d", count)
	}
	if seconds, _ := store.TTL("c"); seconds < 598 || seconds > 600 {
		t.Fatalf("后续自增不应改写过期时间，TTL 应接近 600 秒，实际: %d", seconds)
	}

	// 永不过期返回 -1
	if count, _ := store.Incr("f", 0); count != 1 {
		t.Fatalf("永不过期自增应为 1，实际: %d", count)
	}
	if seconds, _ := store.TTL("f"); seconds != -1 {
		t.Fatalf("永不过期的键 TTL 应为 -1，实际: %d", seconds)
	}

	// SetNX：已存在不覆盖、不续期，不存在则写入
	store.Set("k", "v", 10*time.Minute)
	if ok, _ := store.SetNX("k", "v2", time.Second); ok {
		t.Fatal("键已存在时 SetNX 应返回 false")
	}
	if store.Get("k") != "v" {
		t.Fatalf("SetNX 不应覆盖已有值，实际: %+v", store.Get("k"))
	}
	if seconds, _ := store.TTL("k"); seconds < 598 || seconds > 600 {
		t.Fatalf("SetNX 不应续期，TTL 应接近 600 秒，实际: %d", seconds)
	}
	if ok, _ := store.SetNX("n", 1, time.Minute); !ok {
		t.Fatal("键不存在时 SetNX 应返回 true")
	}

	// 窗口过期后从 1 重新计数
	if count, _ := store.Incr("e", time.Second); count != 1 {
		t.Fatalf("过期窗口自增应为 1，实际: %d", count)
	}
	time.Sleep(2100 * time.Millisecond)
	if count, _ := store.Incr("e", 10*time.Minute); count != 1 {
		t.Fatalf("窗口过期后应重新从 1 计数，实际: %d", count)
	}
}

// TestMemoryStoreIncrByDecr - 验证内存驱动增减方法：从 0 起算、固定窗口只写一次过期时间、n 可为负、并发配平
func TestMemoryStoreIncrByDecr(t *testing.T) {

	store := newMemory(t, MemoryConfig{})

	// 键不存在时从 0 起算：累加得 n
	if count, _ := store.IncrBy("c", 100, 10*time.Minute); count != 100 {
		t.Fatalf("首次累加应为 100，实际: %d", count)
	}
	// 已有键累加：保留原过期时间，n 为负等价于自减
	if count, _ := store.IncrBy("c", -30, time.Hour); count != 70 {
		t.Fatalf("负数累加应等价于自减，实际: %d", count)
	}
	if seconds, _ := store.TTL("c"); seconds < 598 || seconds > 600 {
		t.Fatalf("已有键累加不应改写过期时间，TTL 应接近 600 秒，实际: %d", seconds)
	}

	// 自减序列；键不存在时从 0 起算得 -1 并按传入窗口写入过期时间
	if count, _ := store.Decr("c", 10*time.Minute); count != 69 {
		t.Fatalf("自减应为 69，实际: %d", count)
	}
	if count, _ := store.Decr("gate", 10*time.Minute); count != -1 {
		t.Fatalf("键不存在时自减应为 -1，实际: %d", count)
	}
	if seconds, _ := store.TTL("gate"); seconds < 598 || seconds > 600 {
		t.Fatalf("新建键应写入过期时间，TTL 应接近 600 秒，实际: %d", seconds)
	}

	// 并发配平：进入累加、退出自减次数相同，最终计数应精确归零
	const goroutines = 50
	const each = 4
	var group sync.WaitGroup
	for i := 0; i < goroutines; i++ {
		group.Add(1)
		go func() {
			defer group.Done()
			for j := 0; j < each; j++ {
				if _, err := store.IncrBy("g", 1, 10*time.Minute); err != nil {
					t.Errorf("并发累加失败: %v", err)
				}
				if _, err := store.Decr("g", 10*time.Minute); err != nil {
					t.Errorf("并发自减失败: %v", err)
				}
			}
		}()
	}
	group.Wait()
	if got := cast.ToInt64(store.Get("g")); got != 0 {
		t.Fatalf("并发增减配平后计数应为 0，实际: %d", got)
	}

	// 不平衡段：只累加不自减，计数必须恰为总次数（对称丢更新在配平段可能互相抵消，这里无法掩盖）
	var burst sync.WaitGroup
	for i := 0; i < goroutines; i++ {
		burst.Add(1)
		go func() {
			defer burst.Done()
			for j := 0; j < each; j++ {
				if _, err := store.IncrBy("burst", 1, 10*time.Minute); err != nil {
					t.Errorf("并发累加失败: %v", err)
				}
			}
		}()
	}
	burst.Wait()
	if got := cast.ToInt64(store.Get("burst")); got != goroutines*each {
		t.Fatalf("不平衡段并发累加应恰为 %d，实际: %d", goroutines*each, got)
	}
}

// TestMemoryStoreIncrConcurrent - 验证内存驱动并发自增：同键计数准确（分段锁同键串行）、异键互不错串
func TestMemoryStoreIncrConcurrent(t *testing.T) {

	store := newMemory(t, MemoryConfig{})

	// 同键并发：50 goroutine × 4 次，最终计数应精确
	const goroutines = 50
	const each = 4
	var group sync.WaitGroup
	for i := 0; i < goroutines; i++ {
		group.Add(1)
		go func() {
			defer group.Done()
			for j := 0; j < each; j++ {
				if _, err := store.Incr("c", 10*time.Minute); err != nil {
					t.Errorf("并发自增失败: %v", err)
				}
			}
		}()
	}
	group.Wait()
	if count, _ := store.Incr("c", 0); count != goroutines*each+1 {
		t.Fatalf("同键并发自增计数应准确为 %d，实际: %d", goroutines*each+1, count)
	}

	// 异键并发：30 goroutine 各自增 a × 5、b × 7，两个键的计数互不错串
	var group2 sync.WaitGroup
	for i := 0; i < 30; i++ {
		group2.Add(2)
		go func() {
			defer group2.Done()
			for j := 0; j < 5; j++ {
				_, _ = store.Incr("a", time.Minute)
			}
		}()
		go func() {
			defer group2.Done()
			for j := 0; j < 7; j++ {
				_, _ = store.Incr("b", time.Minute)
			}
		}()
	}
	group2.Wait()
	if count, _ := store.Incr("a", 0); count != 30*5+1 {
		t.Fatalf("键 a 计数应准确为 %d，实际: %d", 30*5+1, count)
	}
	if count, _ := store.Incr("b", 0); count != 30*7+1 {
		t.Fatalf("键 b 计数应准确为 %d，实际: %d", 30*7+1, count)
	}
}

// TestFileStoreIncrConcurrentStripes - 验证文件驱动分段锁：异键并发自增互不错串（分段锁回归测试）
func TestFileStoreIncrConcurrentStripes(t *testing.T) {

	store := &FileStore{Fs: afero.NewMemMapFs(), Config: FileConfig{Root: "cache", Suffix: "json"}}

	var group sync.WaitGroup
	for i := 0; i < 30; i++ {
		group.Add(2)
		go func() {
			defer group.Done()
			for j := 0; j < 5; j++ {
				if _, err := store.Incr("a", time.Minute); err != nil {
					t.Errorf("键 a 并发自增失败: %v", err)
				}
			}
		}()
		go func() {
			defer group.Done()
			for j := 0; j < 7; j++ {
				if _, err := store.Incr("b", time.Minute); err != nil {
					t.Errorf("键 b 并发自增失败: %v", err)
				}
			}
		}()
	}
	group.Wait()

	if count, _ := store.Incr("a", 0); count != 30*5+1 {
		t.Fatalf("键 a 计数应准确为 %d，实际: %d", 30*5+1, count)
	}
	if count, _ := store.Incr("b", 0); count != 30*7+1 {
		t.Fatalf("键 b 计数应准确为 %d，实际: %d", 30*7+1, count)
	}
}

// TestControllerReloadClosesOldStore - 验证门面热重载关闭旧 memory 实例（防 ristretto goroutine 泄漏）
func TestControllerReloadClosesOldStore(t *testing.T) {

	inst := &Controller{}
	inst.Init(Config{Engine: "memory", Memory: MemoryConfig{MaxEntries: 1000}})

	old, ok := Cache.Store().(*MemoryStore)
	if !ok {
		t.Fatal("全局实例底层应为 memory 驱动")
	}
	if !Cache.Set("k", "v") {
		t.Fatal("memory 引擎应可正常读写")
	}

	// 热重载到 file 引擎（临时目录，避免污染仓库）
	inst.ReloadIfChanged(Config{Engine: "file", File: FileConfig{Root: t.TempDir()}})
	if !Cache.Set("k2", "v2") {
		t.Fatal("重载后新实例应可正常读写")
	}

	// 旧 memory 实例应已由门面关闭（ristretto 关闭后 Set 返回 false）
	if old.Set("k3", "v3", 0) {
		t.Fatal("旧 memory 实例应已被关闭")
	}

	// 测试结束后恢复默认门面，避免影响其他用例
	inst.HasConfig = false
	inst.useDefault()
}

// newLayered - 构建分层驱动测试实例（L2 注入内存文件系统；清理时关闭 L1）
func newLayered(t *testing.T, fs afero.Fs) *LayeredStore {
	t.Helper()
	conf := normConfig(Config{File: FileConfig{Root: "cache", Suffix: "json"}})
	l1, err := newMemoryStore(conf)
	if err != nil {
		t.Fatalf("构建内存层失败: %v", err)
	}
	l2 := &FileStore{Fs: fs, Config: conf.File}
	store := &LayeredStore{L1: l1, L2: l2}
	t.Cleanup(func() { _ = store.Close() })
	return store
}

// TestLayeredStore - 验证分层驱动：读写、回源回灌、写失效一致性、过期、删除清空双层生效
func TestLayeredStore(t *testing.T) {

	store := newLayered(t, afero.NewMemMapFs())

	// Set 后 Get 命中（写已失效 L1，首次读走 L2 回源）
	if !store.Set("k", "v", 0) {
		t.Fatal("Set 不应失败")
	}
	if !store.Has("k") || store.Get("k") != "v" {
		t.Fatal("Set 后应能读到写入的值")
	}
	// 回源后应回灌 L1（再次读不触发磁盘）
	if !store.L1.Has("k") {
		t.Fatal("Get 回源后应回灌 L1")
	}

	// 写失效一致性：Set 新值后读必为新值，无 L1 残留
	store.Set("k", "A", 0)
	if got := store.Get("k"); got != "A" {
		t.Fatalf("写后失效不应残留旧值，实际: %+v", got)
	}

	// 过期语义（L2 为秒级时间戳，1 秒 TTL + 睡眠越过秒边界；先回灌 L1 再验证两层同时失效）
	store.Set("e", "v", time.Second)
	if store.Get("e") != "v" {
		t.Fatal("窗口内应可读")
	}
	time.Sleep(2100 * time.Millisecond)
	if store.Has("e") || store.Get("e") != nil {
		t.Fatal("过期缓存应视为不存在")
	}

	// 删除：回灌后的键删除后两层均无残留（file 层 JSON 往返为 float64，用 cast 比较）
	store.Set("d", 1, 0)
	if cast.ToInt64(store.Get("d")) != 1 {
		t.Fatal("读以触发回灌")
	}
	store.Delete("d")
	if store.Has("d") || store.L1.Has("d") {
		t.Fatal("Delete 后两层均应移除")
	}

	// Clear：两层同时清空
	store.Set("c", 1, 0)
	if !store.Clear() || store.Has("c") || store.L1.Has("c") {
		t.Fatal("Clear 后两层均应清空")
	}
}

// TestLayeredRestartPersist - 验证分层驱动重启恢复：同一文件系统 + 全新内存层，数据与计数连续
func TestLayeredRestartPersist(t *testing.T) {

	fs := afero.NewMemMapFs()
	store := newLayered(t, fs)

	store.Set("ticket", "T-1", 10*time.Minute)
	store.Set("forever", "F", 0)
	if count, _ := store.Incr("counter", 10*time.Minute); count != 1 {
		t.Fatalf("首次自增应为 1，实际: %d", count)
	}
	if count, _ := store.Incr("counter", 10*time.Minute); count != 2 {
		t.Fatalf("第二次自增应为 2，实际: %d", count)
	}
	store.Close() // 模拟进程结束：L1 释放，L2 落盘数据仍在

	// 重启：同一文件系统（磁盘），全新内存层
	store2 := newLayered(t, fs)
	if got := store2.Get("ticket"); got != "T-1" {
		t.Fatalf("重启后应能从文件层恢复 ticket，实际: %+v", got)
	}
	if got := store2.Get("forever"); got != "F" {
		t.Fatalf("重启后应能恢复永不过期键，实际: %+v", got)
	}
	if seconds, _ := store2.TTL("forever"); seconds != -1 {
		t.Fatalf("重启后永不过期键 TTL 应为 -1，实际: %d", seconds)
	}
	// 计数连续：文件层权威
	if count, _ := store2.Incr("counter", 10*time.Minute); count != 3 {
		t.Fatalf("重启后计数应连续为 3，实际: %d", count)
	}
}

// TestLayeredAtomic - 验证分层驱动原子方法：SetNX 语义、TTL 三态
func TestLayeredAtomic(t *testing.T) {

	store := newLayered(t, afero.NewMemMapFs())

	// SetNX：已存在不覆盖，不存在则写入
	store.Set("k", "v", 10*time.Minute)
	if ok, _ := store.SetNX("k", "v2", time.Second); ok {
		t.Fatal("键已存在时 SetNX 应返回 false")
	}
	if store.Get("k") != "v" {
		t.Fatalf("SetNX 不应覆盖已有值，实际: %+v", store.Get("k"))
	}
	if ok, _ := store.SetNX("n", 1, time.Minute); !ok {
		t.Fatal("键不存在时 SetNX 应返回 true")
	}

	// TTL 三态：永不过期 -1、带窗口 >0、不存在 0
	store.Set("f", "v", 0)
	if seconds, _ := store.TTL("f"); seconds != -1 {
		t.Fatalf("永不过期的键 TTL 应为 -1，实际: %d", seconds)
	}
	store.Set("e", "v", 2*time.Second)
	if seconds, _ := store.TTL("e"); seconds <= 0 || seconds > 2 {
		t.Fatalf("带窗口的键 TTL 应在 (0,2] 秒内，实际: %d", seconds)
	}
	if seconds, _ := store.TTL("none"); seconds != 0 {
		t.Fatalf("不存在的键 TTL 应为 0，实际: %d", seconds)
	}
}

// TestLayeredIncrByDecr - 验证分层驱动增减方法：委托 L2 保证计数连续、成功后失效 L1、重启后仍连续
func TestLayeredIncrByDecr(t *testing.T) {

	fs := afero.NewMemMapFs()
	store := newLayered(t, fs)

	if count, _ := store.IncrBy("c", 10, 10*time.Minute); count != 10 {
		t.Fatalf("首次累加应为 10，实际: %d", count)
	}
	if count, _ := store.Decr("c", 10*time.Minute); count != 9 {
		t.Fatalf("自减应为 9，实际: %d", count)
	}

	// 读一次触发 L1 回灌，再增减应失效 L1（下次读仍取 L2 权威值）
	if got := cast.ToInt64(store.Get("c")); got != 9 {
		t.Fatalf("回灌后应读到 L2 值 9，实际: %d", got)
	}
	if count, _ := store.Decr("c", 10*time.Minute); count != 8 {
		t.Fatalf("自减应为 8，实际: %d", count)
	}
	if store.L1.Has("c") {
		t.Fatal("增减成功后应失效 L1")
	}
	store.Close() // 模拟进程结束：L1 释放，L2 落盘数据仍在

	// 重启：同一文件系统（磁盘）+ 全新内存层，增减结果应连续
	store2 := newLayered(t, fs)
	if count, _ := store2.IncrBy("c", 2, 10*time.Minute); count != 10 {
		t.Fatalf("重启后计数应连续为 10，实际: %d", count)
	}
}

// TestLayeredIncrConcurrent - 验证分层驱动并发自增：同键计数准确（L2 分段锁生效）、异键互不错串
func TestLayeredIncrConcurrent(t *testing.T) {

	store := newLayered(t, afero.NewMemMapFs())

	const goroutines = 50
	const each = 4
	var group sync.WaitGroup
	for i := 0; i < goroutines; i++ {
		group.Add(1)
		go func() {
			defer group.Done()
			for j := 0; j < each; j++ {
				if _, err := store.Incr("c", 10*time.Minute); err != nil {
					t.Errorf("并发自增失败: %v", err)
				}
			}
		}()
	}
	group.Wait()
	if count, _ := store.Incr("c", 0); count != goroutines*each+1 {
		t.Fatalf("同键并发自增计数应准确为 %d，实际: %d", goroutines*each+1, count)
	}

	// 异键并发：互不错串
	var group2 sync.WaitGroup
	for i := 0; i < 30; i++ {
		group2.Add(2)
		go func() {
			defer group2.Done()
			for j := 0; j < 5; j++ {
				_, _ = store.Incr("a", time.Minute)
			}
		}()
		go func() {
			defer group2.Done()
			for j := 0; j < 7; j++ {
				_, _ = store.Incr("b", time.Minute)
			}
		}()
	}
	group2.Wait()
	if count, _ := store.Incr("a", 0); count != 30*5+1 {
		t.Fatalf("键 a 计数应准确为 %d，实际: %d", 30*5+1, count)
	}
	if count, _ := store.Incr("b", 0); count != 30*7+1 {
		t.Fatalf("键 b 计数应准确为 %d，实际: %d", 30*7+1, count)
	}
}

// TestLayeredReloadClosesOldStore - 验证门面热重载关闭旧 layered 实例（复用 io.Closer 断言机制）
func TestLayeredReloadClosesOldStore(t *testing.T) {

	inst := &Controller{}
	inst.Init(Config{Engine: "layered", File: FileConfig{Root: t.TempDir()}})

	old, ok := Cache.Store().(*LayeredStore)
	if !ok {
		t.Fatal("全局实例底层应为 layered 驱动")
	}
	if !Cache.Set("k", "v") {
		t.Fatal("layered 引擎应可正常读写")
	}

	// 热重载到 memory 引擎
	inst.ReloadIfChanged(Config{Engine: "memory", Memory: MemoryConfig{MaxEntries: 1000}})
	if !Cache.Set("k2", "v2") {
		t.Fatal("重载后新实例应可正常读写")
	}

	// 旧 layered 实例的 L1 应已由门面关闭（ristretto 关闭后 Set 返回 false）
	if old.L1.Set("k3", "v3", 0) {
		t.Fatal("旧实例的 L1 应已被关闭")
	}

	// 测试结束后恢复默认门面，避免影响其他用例
	inst.HasConfig = false
	inst.useDefault()
}

// TestFileStoreUnsafeKeyFilename - 键名含文件系统不安全字符（冒号等）时必须可写可读可删：
// 标签列表键（前缀-TAG-大写标签名）允许含冒号，而 Windows 文件名禁止 \ / : * ? " < > |，
// 裸键作文件名会写入静默失败、DeleteByTag 删不到成员（真实事故回归）。
// 必须用真实 OsFs + 临时目录——MemMapFs 不模拟 Windows 文件名规则，会掩盖该缺陷。
func TestFileStoreUnsafeKeyFilename(t *testing.T) {

	root := filepath.Join(t.TempDir(), "cache")
	store := &FileStore{Fs: afero.NewOsFs(), Config: FileConfig{Root: root, Suffix: "json"}}

	// 含冒号的键（标签列表键形态）：写、读、删全链路
	unsafe := "AIDE-TAG-API:BANNER"
	if !store.Set(unsafe, []string{"member-1"}, 0) {
		t.Fatal("含冒号键写入应成功（退化为哈希文件名）")
	}
	if got := cast.ToStringSlice(store.Get(unsafe)); len(got) != 1 || got[0] != "member-1" {
		t.Fatalf("含冒号键应可回读，实际: %v", got)
	}
	if !store.Delete(unsafe) || store.Has(unsafe) {
		t.Fatal("含冒号键删除后应不存在")
	}

	// 安全键保留可读原名（可调试性），不安全键不落到非法文件名
	if name := safeFileName("AIDE-abc123"); name != "AIDE-abc123" {
		t.Fatalf("安全键应保留原名，实际: %s", name)
	}
	if name := safeFileName(unsafe); name == unsafe {
		t.Fatal("含冒号键不应原样作文件名")
	}

	// Driver 级端到端：file 引擎打冒号标签 → DeleteByTag 整组删除
	driver := NewDriver(store, "AIDE", time.Hour)
	driver.Tag("api", "api:banner").Set("probe", "value")
	if !driver.Has("probe") {
		t.Fatal("打标写入后应存在")
	}
	if !driver.DeleteByTag("api:banner") || driver.Has("probe") {
		t.Fatal("DeleteByTag(含冒号标签) 应删除成员键")
	}
}

// TestFileStoreSweep - 验证过期文件单轮清扫：过期/损坏/崩溃残留临时文件被删除，
// 有效/永不过期/新鲜临时文件/非本驱动产物一律保留（nonce 类「写一次永不重读」键的堆积事故回归）
func TestFileStoreSweep(t *testing.T) {

	store := &FileStore{Fs: afero.NewMemMapFs(), Config: FileConfig{Root: "cache", Suffix: "json"}}
	past := time.Now().Add(-time.Hour).Unix()

	// 直接落盘一个已过期的缓存文件（模拟「写入后再也没被读取」的键）
	expiredBody := fmt.Sprintf(`{"expired":%d,"value":"v"}`, past)
	if err := afero.WriteFile(store.Fs, "cache/expired.json", []byte(expiredBody), 0755); err != nil {
		t.Fatal(err)
	}
	// 损坏文件（非 JSON）
	if err := afero.WriteFile(store.Fs, "cache/corrupt.json", []byte("not-json"), 0755); err != nil {
		t.Fatal(err)
	}
	// 崩溃残留的陈旧临时文件（修改时间超过容忍阈值）
	if err := afero.WriteFile(store.Fs, "cache/stale.json.tmp", []byte("{}"), 0755); err != nil {
		t.Fatal(err)
	}
	staleAt := time.Now().Add(-staleTmpMaxAge - time.Minute)
	if err := store.Fs.Chtimes("cache/stale.json.tmp", staleAt, staleAt); err != nil {
		t.Fatal(err)
	}
	// 正在写入的新鲜临时文件（不得删除，否则破坏原子写入）
	if err := afero.WriteFile(store.Fs, "cache/fresh.json.tmp", []byte("{}"), 0755); err != nil {
		t.Fatal(err)
	}
	// 非本驱动产物（其它后缀），不得触碰
	if err := afero.WriteFile(store.Fs, "cache/keep.txt", []byte("keep"), 0755); err != nil {
		t.Fatal(err)
	}
	// 有效缓存与永不过期缓存
	store.Set("alive", "v", time.Hour)
	store.Set("forever", "v", 0)

	store.sweep()

	for _, name := range []string{"expired.json", "corrupt.json", "stale.json.tmp"} {
		if exist, _ := afero.Exists(store.Fs, "cache/"+name); exist {
			t.Errorf("%s 应被清扫删除", name)
		}
	}
	// 根目录产物原位断言；有效/永不过期缓存经 Set 落入分片目录，按分片路径断言
	for _, name := range []string{"fresh.json.tmp", "keep.txt"} {
		if exist, _ := afero.Exists(store.Fs, "cache/"+name); !exist {
			t.Errorf("%s 不应被清扫删除", name)
		}
	}
	for _, key := range []string{"alive", "forever"} {
		if exist, _ := afero.Exists(store.Fs, store.dest(key)); !exist {
			t.Errorf("%s 不应被清扫删除", path.Base(store.dest(key)))
		}
	}
}

// TestFileStoreClose - 验证 Close 幂等且字面量构造（无清扫器）实例调用安全
func TestFileStoreClose(t *testing.T) {

	// 字面量构造：无后台 goroutine，Close 不得 panic
	literal := &FileStore{Fs: afero.NewMemMapFs(), Config: FileConfig{Root: "cache", Suffix: "json"}}
	if err := literal.Close(); err != nil {
		t.Fatal(err)
	}
	if err := literal.Close(); err != nil {
		t.Fatal("Close 应幂等")
	}

	// 工厂构造：Close 停止清扫器，重复调用不得重复 close channel
	store, err := newFileStore(normConfig(Config{Engine: "file", File: FileConfig{Root: filepath.Join(t.TempDir(), "cache")}}))
	if err != nil {
		t.Fatal(err)
	}
	closer, ok := store.(interface{ Close() error })
	if !ok {
		t.Fatal("FileStore 应实现 io.Closer")
	}
	if err = closer.Close(); err != nil {
		t.Fatal(err)
	}
	if err = closer.Close(); err != nil {
		t.Fatal("Close 应幂等")
	}
}

// TestFileStoreJanitor - 验证后台清扫器真实运转：启动首轮清扫删除存量过期文件，周期 tick 删除新增过期文件
// 必须用真实 OsFs + 临时目录，对齐「全新根目录」类回归的测试约定
func TestFileStoreJanitor(t *testing.T) {

	root := filepath.Join(t.TempDir(), "cache")
	fs := afero.NewOsFs()
	past := time.Now().Add(-time.Hour).Unix()
	expiredBody := fmt.Sprintf(`{"expired":%d,"value":"v"}`, past)

	// 建厂前放入存量过期文件：应由 janitor 启动时的首轮清扫删除（OsFs 不会自动补父目录）
	if err := fs.MkdirAll(root, 0755); err != nil {
		t.Fatal(err)
	}
	if err := afero.WriteFile(fs, filepath.Join(root, "boot-expired.json"), []byte(expiredBody), 0755); err != nil {
		t.Fatal(err)
	}

	conf := normConfig(Config{Engine: "file", File: FileConfig{Root: root, SweepInterval: 1}})
	store, err := newFileStore(conf)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = store.(interface{ Close() error }).Close() }()

	// 等首轮清扫生效（最多 3 秒）
	bootGone := false
	for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		if exist, _ := afero.Exists(fs, filepath.Join(root, "boot-expired.json")); !exist {
			bootGone = true
			break
		}
	}
	if !bootGone {
		t.Fatal("启动首轮清扫应删除存量过期文件")
	}

	// 清扫器运行期间新增过期文件：应由周期 tick（间隔 1 秒）删除
	if err = afero.WriteFile(fs, filepath.Join(root, "tick-expired.json"), []byte(expiredBody), 0755); err != nil {
		t.Fatal(err)
	}
	tickGone := false
	for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		if exist, _ := afero.Exists(fs, filepath.Join(root, "tick-expired.json")); !exist {
			tickGone = true
			break
		}
	}
	if !tickGone {
		t.Fatal("周期清扫应删除新增过期文件")
	}
}

// TestFileStoreLegacyCompat - 验证分片改造对旧版平铺存量的兼容：
// 旧路径可读、同键写入后旧文件被清理、Delete 两条路径一并删除
func TestFileStoreLegacyCompat(t *testing.T) {

	store := &FileStore{Fs: afero.NewMemMapFs(), Config: FileConfig{Root: "cache", Suffix: "json"}}

	// 手工落一个旧版平铺文件（分片改造前写入的存量）
	body := fmt.Sprintf(`{"expired":%d,"value":"legacy"}`, time.Now().Add(time.Hour).Unix())
	if err := afero.WriteFile(store.Fs, "cache/old.json", []byte(body), 0755); err != nil {
		t.Fatal(err)
	}

	// 旧路径可读
	if got := store.Get("old"); got != "legacy" {
		t.Fatalf("旧版平铺文件应可读，实际: %+v", got)
	}
	if ttl, _ := store.TTL("old"); ttl <= 0 {
		t.Fatalf("旧版平铺文件 TTL 应有效，实际: %d", ttl)
	}

	// 同键写入走分片路径，旧平铺文件被顺带清理
	if !store.Set("old", "new", time.Hour) {
		t.Fatal("Set 不应失败")
	}
	if got := store.Get("old"); got != "new" {
		t.Fatalf("同键写入后应读到新值，实际: %+v", got)
	}
	if exist, _ := afero.Exists(store.Fs, "cache/old.json"); exist {
		t.Fatal("同键写入后旧版平铺文件应被清理")
	}
	if exist, _ := afero.Exists(store.Fs, store.dest("old")); !exist {
		t.Fatal("新值应落在分片路径")
	}

	// 两条路径并存时 Delete 一并删除
	if err := afero.WriteFile(store.Fs, "cache/old.json", []byte(body), 0755); err != nil {
		t.Fatal(err)
	}
	store.Delete("old")
	if exist, _ := afero.Exists(store.Fs, "cache/old.json"); exist {
		t.Fatal("Delete 应删除旧版平铺文件")
	}
	if exist, _ := afero.Exists(store.Fs, store.dest("old")); exist {
		t.Fatal("Delete 应删除分片文件")
	}
}

// TestFileStoreSweepSharded - 验证清扫器下沉分片目录：分片内过期文件删除、有效文件保留
func TestFileStoreSweepSharded(t *testing.T) {

	store := &FileStore{Fs: afero.NewMemMapFs(), Config: FileConfig{Root: "cache", Suffix: "json"}}

	// 过期键与有效键都经正常写入落入分片
	store.Set("gone", "v", time.Second)
	time.Sleep(2100 * time.Millisecond) // 落盘为秒级时间戳，等待需越过秒边界
	store.Set("keep", "v", time.Hour)

	store.sweep()

	if exist, _ := afero.Exists(store.Fs, store.dest("gone")); exist {
		t.Error("分片内过期文件应被清扫删除")
	}
	if exist, _ := afero.Exists(store.Fs, store.dest("keep")); !exist {
		t.Error("分片内有效文件不应被清扫删除")
	}
}

// TestFileStoreSweepMaxFiles - 验证总量硬上限：超过 MaxFiles 时按写入时间从最旧强制淘汰到 90%，
// 未过期文件也会被逐出（缓存易失语义，磁盘安全优先）
func TestFileStoreSweepMaxFiles(t *testing.T) {

	store := &FileStore{Fs: afero.NewMemMapFs(), Config: FileConfig{Root: "cache", Suffix: "json", MaxFiles: 10}}

	// 20 个永不过期文件，修改时间依次递增（淘汰数 = 20 - 10 + 10/10 = 11，保留最新 9 个）
	body := fmt.Sprintf(`{"expired":%d,"value":"v"}`, time.Now().Add(time.Hour).Unix())
	base := time.Now().Add(-time.Hour)
	for i := 0; i < 20; i++ {
		name := fmt.Sprintf("cache/f%02d.json", i)
		if err := afero.WriteFile(store.Fs, name, []byte(body), 0755); err != nil {
			t.Fatal(err)
		}
		at := base.Add(time.Duration(i) * time.Minute)
		if err := store.Fs.Chtimes(name, at, at); err != nil {
			t.Fatal(err)
		}
	}

	store.sweep()

	remain := 0
	for i := 0; i < 20; i++ {
		if exist, _ := afero.Exists(store.Fs, fmt.Sprintf("cache/f%02d.json", i)); exist {
			remain++
			if i < 11 {
				t.Errorf("f%02d.json 为最旧批次，应被强制淘汰", i)
			}
		}
	}
	if remain != 9 {
		t.Fatalf("淘汰后应保留最新 9 个文件，实际: %d", remain)
	}
}

// TestTagOverflow - 验证标签簿记溢出保护：成员数超上限改写为溢出哨兵并停止簿记，
// DeleteByTag 退化为整库清空（溢出前写入的键也被清掉，标签列表不再无界增长）
func TestTagOverflow(t *testing.T) {

	restore := tagMembersMax
	tagMembersMax = 3
	t.Cleanup(func() { tagMembersMax = restore })

	store := &FileStore{Fs: afero.NewMemMapFs(), Config: FileConfig{Root: "cache", Suffix: "json"}}
	driver := NewDriver(store, "AIDE", time.Hour)

	// 4 个成员超过上限 3：标签列表应坍缩为溢出哨兵
	for i := 0; i < 4; i++ {
		driver.Tag("hot").Set(fmt.Sprintf("k%d", i), "v")
	}
	tagName := driver.tagName("hot")
	keys := cast.ToStringSlice(store.Get(tagName))
	if len(keys) != 1 || keys[0] != tagOverflowSentinel {
		t.Fatalf("超限后标签列表应为溢出哨兵，实际: %+v", keys)
	}

	// 溢出后继续簿记不报错、列表保持哨兵
	driver.Tag("hot").Set("k4", "v")
	keys = cast.ToStringSlice(store.Get(tagName))
	if len(keys) != 1 || keys[0] != tagOverflowSentinel {
		t.Fatalf("溢出后簿记应保持哨兵，实际: %+v", keys)
	}

	// 无关联键（验证整库清空语义）
	driver.Set("other", "v")

	// DeleteByTag 退化为整库清空：成员、无关联键、标签列表全部消失
	driver.DeleteByTag("hot")
	for _, key := range []string{"k0", "k3", "k4", "other"} {
		if driver.Has(key) {
			t.Errorf("溢出标签 DeleteByTag 应整库清空，%s 不应存在", key)
		}
	}
	if store.Get(tagName) != nil {
		t.Error("溢出标签列表应被删除")
	}
}
