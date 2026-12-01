package theme

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/inis-io/aide/licence/protocol"
)

// 本文件覆盖安装流水线的离线部分（08-1 §4.9）：缓存优先取包 → 验签/摘要复核 → 解包 →
// 期望状态切换 → 升级标记清理；以及启动收敛（磁盘清空后从缓存自愈）。
// 下载腿由 runtime 的 DownloadThemePackage 用例覆盖（theme 包内不重复测网络）。

const installTestKeyVersion = "release-key-test"

// memoryThemeCache - 宿主二级缓存的内存实现（键 = theme-packages/{code}/{version}.zip）
type memoryThemeCache struct{ items map[string][]byte }

func newMemoryThemeCache() *memoryThemeCache {
	return &memoryThemeCache{items: make(map[string][]byte)}
}

func (this *memoryThemeCache) Put(key string, content []byte) error {
	copied := make([]byte, len(content))
	copy(copied, content)
	this.items[key] = copied
	return nil
}

func (this *memoryThemeCache) Get(key string) ([]byte, error) {
	content, ok := this.items[key]
	if !ok {
		return nil, os.ErrNotExist
	}
	return content, nil
}

// buildThemeZip - 合法 spa-v1 主题包（根级 theme.json + 入口）
func buildThemeZip(t *testing.T, code, version string) []byte {
	t.Helper()
	var buf bytes.Buffer
	writer := zip.NewWriter(&buf)
	manifest := `{"spec":"spa-v1","key":"` + code + `","version":"` + version + `","engines":{"kit":"1.4.0"}}`
	entry, err := writer.Create("theme.json")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = entry.Write([]byte(manifest)); err != nil {
		t.Fatal(err)
	}
	page, err := writer.Create("index.html")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = page.Write([]byte("<html><body>" + code + "@" + version + "</body></html>")); err != nil {
		t.Fatal(err)
	}
	if err = writer.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// signedThemeTicket - 用测试 release-key 对清单签名并落旁车
func signedThemeTicket(t *testing.T, store *Store, seed []byte, code, version string, content []byte) {
	t.Helper()
	sum := sha256.Sum256(content)
	payload := protocol.ThemeTicketPayload{
		ProjectId: 1, LicenseNo: "LIC-1", ThemeCode: code, Version: version,
		HostRange: ">=5.0.0 <6.0.0", Spec: "spa-v1",
		Package: protocol.ThemeTicketPackage{
			FileName: code + "-" + version + ".zip", Size: int64(len(content)),
			Sha256: hex.EncodeToString(sum[:]),
		},
		Grant: protocol.ThemeTicketGrant{Mode: "full", Source: "free"}, KeyVersion: installTestKeyVersion,
	}
	raw, err := protocol.MarshalThemeTicketPayload(payload)
	if err != nil {
		t.Fatal(err)
	}
	signature, err := protocol.SignPayload(raw, seed)
	if err != nil {
		t.Fatal(err)
	}
	envelope, err := json.Marshal(protocol.ThemeTicketEnvelope{Payload: raw, Signature: signature, KeyVersion: installTestKeyVersion})
	if err != nil {
		t.Fatal(err)
	}
	if err = store.SaveTicket(code, version, envelope); err != nil {
		t.Fatal(err)
	}
}

// newInstallTestStore - 带测试 release 公钥与内存缓存的存储
func newInstallTestStore(t *testing.T, cache CacheStore) (*Store, []byte) {
	t.Helper()
	seed, publicKey, err := protocol.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	store, err := NewThemeStore(nil, Options{
		Dir: t.TempDir(), HostVersion: "5.2.0", LicenseNo: "LIC-1",
		Reserved:          []string{"im"},
		ReleasePublicKeys: map[string]string{installTestKeyVersion: hex.EncodeToString(publicKey)},
		Cache:             cache,
	})
	if err != nil {
		t.Fatal(err)
	}
	return store, seed
}

// TestInstallFromCache - 缓存命中即可完成安装：解包、清单旁车、期望状态与升级标记收敛。
func TestInstallFromCache(t *testing.T) {
	code, version := "aurora", "1.0.0"
	content := buildThemeZip(t, code, version)
	cache := newMemoryThemeCache()
	if err := cache.Put(themePackageCachePrefix+code+"/"+version+".zip", content); err != nil {
		t.Fatal(err)
	}
	store, seed := newInstallTestStore(t, cache)
	signedThemeTicket(t, store, seed, code, version, content)
	if err := store.UpdateRecord(ThemeRecord{Code: code, Version: "0.9.0", UpdateVersion: version}); err != nil {
		t.Fatal(err)
	}

	events := make([]Event, 0, 1)
	store.options.OnChange = func(event Event) { events = append(events, event) }

	info, err := store.Install(context.Background(), InstallRequest{Code: code, Version: version})
	if err != nil {
		t.Fatalf("缓存命中安装应成功：%v", err)
	}
	if info.Version != version || info.Kit != "1.4.0" {
		t.Fatalf("安装回执不完整：%+v", info)
	}
	record := store.Record(code)
	if record == nil || record.Version != version || record.PrevVersion != "0.9.0" || record.UpdateVersion != "" {
		t.Fatalf("安装后期望状态不一致：%+v", record)
	}
	if !fileExists(filepath.Join(store.ThemeDir(code, version), "index.html")) {
		t.Fatal("版本目录未物化")
	}
	if _, err = store.Verify(code, version); err != nil {
		t.Fatalf("安装后清单应可验签：%v", err)
	}
	if len(events) != 1 || events[0].Kind != "update" {
		t.Fatalf("升级应触发一次 update 事件：%+v", events)
	}
	// 重复安装同版本：幂等（不重复解包，也不产生事件）
	if _, err = store.Install(context.Background(), InstallRequest{Code: code, Version: version}); err != nil {
		t.Fatalf("重复安装应幂等：%v", err)
	}
	if len(events) != 1 {
		t.Fatalf("幂等安装不得重复通知：%+v", events)
	}
}

// TestStartSelfHealsFromCache - 磁盘清空后启动收敛：登记版本目录缺失即从缓存重新物化。
func TestStartSelfHealsFromCache(t *testing.T) {
	code, version := "aurora", "1.0.0"
	content := buildThemeZip(t, code, version)
	cache := newMemoryThemeCache()
	if err := cache.Put(themePackageCachePrefix+code+"/"+version+".zip", content); err != nil {
		t.Fatal(err)
	}
	store, seed := newInstallTestStore(t, cache)
	signedThemeTicket(t, store, seed, code, version, content)
	if _, err := store.Install(context.Background(), InstallRequest{Code: code, Version: version}); err != nil {
		t.Fatalf("首次安装失败：%v", err)
	}
	if err := os.RemoveAll(store.ThemeDir(code, version)); err != nil {
		t.Fatal(err)
	}
	if err := store.Start(context.Background()); err != nil {
		t.Fatalf("启动收敛应自愈：%v", err)
	}
	if !fileExists(filepath.Join(store.ThemeDir(code, version), "index.html")) {
		t.Fatal("清盘后应从缓存恢复版本目录")
	}
}

// TestUpdateUsesUpdateVersion - Update 读 registry 的 updateVersion（Sync 落盘），成功后清标记。
func TestUpdateUsesUpdateVersion(t *testing.T) {
	code := "aurora"
	oldContent := buildThemeZip(t, code, "0.9.0")
	newContent := buildThemeZip(t, code, "1.0.0")
	cache := newMemoryThemeCache()
	_ = cache.Put(themePackageCachePrefix+code+"/0.9.0.zip", oldContent)
	_ = cache.Put(themePackageCachePrefix+code+"/1.0.0.zip", newContent)
	store, seed := newInstallTestStore(t, cache)
	signedThemeTicket(t, store, seed, code, "0.9.0", oldContent)
	if _, err := store.Install(context.Background(), InstallRequest{Code: code, Version: "0.9.0"}); err != nil {
		t.Fatalf("基线版本安装失败：%v", err)
	}
	signedThemeTicket(t, store, seed, code, "1.0.0", newContent)
	record := store.Record(code)
	record.UpdateVersion = "1.0.0"
	if err := store.UpdateRecord(*record); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Update(context.Background(), code); err != nil {
		t.Fatalf("升级应成功：%v", err)
	}
	record = store.Record(code)
	if record.Version != "1.0.0" || record.PrevVersion != "0.9.0" || record.UpdateVersion != "" {
		t.Fatalf("升级后指针不一致：%+v", record)
	}
	if _, err := store.Update(context.Background(), code); err != ErrNotInstalled {
		t.Fatalf("无可用更新应返回 ErrNotInstalled，实际 %v", err)
	}
}

// TestInstallRejectsCorruptCache - 缓存内容与清单摘要不符且无可用下载通道时拒绝安装，
// 既有安装不受影响。
func TestInstallRejectsCorruptCache(t *testing.T) {
	code, version := "aurora", "1.0.0"
	content := buildThemeZip(t, code, version)
	cache := newMemoryThemeCache()
	_ = cache.Put(themePackageCachePrefix+code+"/"+version+".zip", []byte("corrupted"))
	store, seed := newInstallTestStore(t, cache)
	signedThemeTicket(t, store, seed, code, version, content)

	if _, err := store.Install(context.Background(), InstallRequest{Code: code, Version: version}); err == nil {
		t.Fatal("坏缓存且无法下载时必须失败")
	}
	if record := store.Record(code); record != nil && record.Version == version {
		t.Fatal("失败安装不得推进期望状态")
	}
	if fileExists(store.ThemeDir(code, version)) {
		t.Fatal("失败安装不得物化版本目录")
	}
}

// TestInstallRejectsReserved - 内置保留键不可通过安装流水线覆盖。
func TestInstallRejectsReserved(t *testing.T) {
	store, _ := newInstallTestStore(t, newMemoryThemeCache())
	if _, err := store.Install(context.Background(), InstallRequest{Code: "im"}); err != ErrReserved {
		t.Fatalf("内置键应返回 ErrReserved，实际 %v", err)
	}
}
