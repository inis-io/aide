package theme

import (
	"archive/zip"
	"bytes"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/inis-io/aide/licence/protocol"
)

// TestStoreResolveRollbackUninstall - 本机期望状态纯逻辑：清单验签通过才解析、
// 回滚指针切换、内置保留键拒绝卸载（不触网）。
func TestStoreResolveRollbackUninstall(t *testing.T) {
	dir := t.TempDir()
	seed, publicKey, err := protocol.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	keyVersion := "release-key-test"
	store, err := NewThemeStore(nil, Options{
		Dir: dir, HostVersion: "5.2.0", LicenseNo: "LIC-1",
		Reserved:          []string{"im"},
		ReleasePublicKeys: map[string]string{keyVersion: hex.EncodeToString(publicKey)},
	})
	if err != nil {
		t.Fatal(err)
	}

	// 构造已签名清单并保存旁车文件
	payload := protocol.ThemeTicketPayload{
		ProjectId: 1, LicenseNo: "LIC-1", ThemeCode: "aurora", Version: "1.0.0",
		HostRange: ">=5.0.0 <6.0.0", Spec: "spa-v1",
		Grant: protocol.ThemeTicketGrant{Mode: "full", Source: "free"}, KeyVersion: keyVersion,
	}
	raw, _ := protocol.MarshalThemeTicketPayload(payload)
	signature, err := protocol.SignPayload(raw, seed)
	if err != nil {
		t.Fatal(err)
	}
	envelopeRaw, _ := json.Marshal(protocol.ThemeTicketEnvelope{
		Payload: raw, Signature: signature, KeyVersion: keyVersion,
	})
	if err := store.SaveTicket("aurora", "1.0.0", envelopeRaw); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(store.ThemeDir("aurora", "1.0.0"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := store.UpdateRecord(ThemeRecord{Code: "aurora", Version: "1.0.0", Source: SourceMarket}); err != nil {
		t.Fatal(err)
	}

	resolved, err := store.Resolve("aurora")
	if err != nil {
		t.Fatalf("解析应通过：%v", err)
	}
	if resolved.Version != "1.0.0" || resolved.Dir == "" {
		t.Fatalf("解析结果不完整：%+v", resolved)
	}

	// 回滚：无上一版本时拒绝；有上一版本（目录存在）时切换指针
	if err := store.Rollback("aurora"); err == nil {
		t.Fatal("无上一版本时回滚必须失败")
	}
	if err := os.MkdirAll(store.ThemeDir("aurora", "0.9.0"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := store.UpdateRecord(ThemeRecord{Code: "aurora", Version: "1.0.0", PrevVersion: "0.9.0"}); err != nil {
		t.Fatal(err)
	}
	if err := store.Rollback("aurora"); err != nil {
		t.Fatalf("回滚应成功：%v", err)
	}
	if record := store.Record("aurora"); record == nil || record.Version != "0.9.0" || record.PrevVersion != "1.0.0" {
		t.Fatalf("回滚指针不一致：%+v", record)
	}

	// 内置保留键拒绝卸载
	if err := store.Uninstall("im"); err != ErrReserved {
		t.Fatalf("内置主题卸载应返回 ErrReserved，实际 %v", err)
	}
	if err := store.Uninstall("aurora"); err != nil {
		t.Fatalf("卸载应成功：%v", err)
	}
	if store.Record("aurora") != nil || fileExists(store.ThemeDir("aurora", "0.9.0")) {
		t.Fatal("卸载后状态与目录必须清理")
	}
}

// TestVerifyRejectsBindingMismatch - 许可证号/试用模式/宿主范围不匹配时验签拒绝。
func TestVerifyRejectsBindingMismatch(t *testing.T) {
	dir := t.TempDir()
	seed, publicKey, _ := protocol.GenerateKeyPair()
	keyVersion := "release-key-test"
	store, _ := NewThemeStore(nil, Options{
		Dir: dir, HostVersion: "5.2.0", LicenseNo: "LIC-1",
		ReleasePublicKeys: map[string]string{keyVersion: hex.EncodeToString(publicKey)},
	})
	cases := []protocol.ThemeTicketPayload{
		{LicenseNo: "LIC-OTHER", ThemeCode: "aurora", Version: "1.0.0", Grant: protocol.ThemeTicketGrant{Mode: "full"}},
		{LicenseNo: "LIC-1", ThemeCode: "aurora", Version: "1.0.0", Grant: protocol.ThemeTicketGrant{Mode: "trial"}},
		{LicenseNo: "LIC-1", ThemeCode: "aurora", Version: "1.0.0", HostRange: ">=6.0.0 <7.0.0", Grant: protocol.ThemeTicketGrant{Mode: "full"}},
	}
	for index, payload := range cases {
		payload.KeyVersion = keyVersion
		raw, _ := protocol.MarshalThemeTicketPayload(payload)
		signature, _ := protocol.SignPayload(raw, seed)
		envelopeRaw, _ := json.Marshal(protocol.ThemeTicketEnvelope{Payload: raw, Signature: signature, KeyVersion: keyVersion})
		if err := store.SaveTicket("aurora", "1.0.0", envelopeRaw); err != nil {
			t.Fatal(err)
		}
		if _, err := store.Verify("aurora", "1.0.0"); err != ErrTicketInvalid {
			t.Fatalf("用例 %d 应返回 ErrTicketInvalid，实际 %v", index, err)
		}
	}
}

func fileExists(path string) bool {
	_, err := os.Stat(filepath.Clean(path))
	return err == nil
}

// TestActivateRequiresValidTicket - 启用前置：本地验签与绑定校验通过才置 Active；
// 未装主题返回 ErrNotInstalled。
func TestActivateRequiresValidTicket(t *testing.T) {
	dir := t.TempDir()
	seed, publicKey, _ := protocol.GenerateKeyPair()
	keyVersion := "release-key-test"
	store, _ := NewThemeStore(nil, Options{
		Dir: dir, HostVersion: "5.2.0", LicenseNo: "LIC-1",
		ReleasePublicKeys: map[string]string{keyVersion: hex.EncodeToString(publicKey)},
	})
	if err := store.Activate("missing"); err != ErrNotInstalled {
		t.Fatalf("未安装主题启用应返回 ErrNotInstalled，实际 %v", err)
	}
	payload := protocol.ThemeTicketPayload{
		LicenseNo: "LIC-1", ThemeCode: "aurora", Version: "1.0.0", HostRange: ">=5.0.0 <6.0.0",
		Grant: protocol.ThemeTicketGrant{Mode: "full"}, KeyVersion: keyVersion,
	}
	raw, _ := protocol.MarshalThemeTicketPayload(payload)
	signature, _ := protocol.SignPayload(raw, seed)
	envelopeRaw, _ := json.Marshal(protocol.ThemeTicketEnvelope{Payload: raw, Signature: signature, KeyVersion: keyVersion})
	if err := store.SaveTicket("aurora", "1.0.0", envelopeRaw); err != nil {
		t.Fatal(err)
	}
	if err := store.UpdateRecord(ThemeRecord{Code: "aurora", Version: "1.0.0"}); err != nil {
		t.Fatal(err)
	}
	if err := store.Activate("aurora"); err != nil {
		t.Fatalf("验签通过后启用应成功：%v", err)
	}
	if record := store.Record("aurora"); record == nil || !record.Active {
		t.Fatal("启用后 Active 必须为 true")
	}
	if err := store.Deactivate("aurora"); err != nil {
		t.Fatal(err)
	}
	if record := store.Record("aurora"); record != nil && record.Active {
		t.Fatal("停用后 Active 必须为 false")
	}
}

// TestValidatePackage - 包校验：合法包通过、缺 theme.json / 路径逃逸 / 键不一致拒绝。
func TestValidatePackage(t *testing.T) {
	build := func(files map[string]string) []byte {
		var buf bytes.Buffer
		writer := zip.NewWriter(&buf)
		for name, content := range files {
			entry, _ := writer.Create(name)
			_, _ = entry.Write([]byte(content))
		}
		_ = writer.Close()
		return buf.Bytes()
	}
	manifest := `{"spec":"spa-v1","key":"aurora","version":"1.0.0","engines":{"kit":"1.4.0"}}`
	good := build(map[string]string{"theme.json": manifest, "index.html": "<html></html>"})
	if info, err := ValidatePackage(good, "aurora", "1.0.0"); err != nil || info.Kit != "1.4.0" {
		t.Fatalf("合法包应通过：%v %+v", err, info)
	}
	if _, err := ValidatePackage(build(map[string]string{"index.html": "x"}), "aurora", "1.0.0"); err == nil {
		t.Fatal("缺 theme.json 必须拒绝")
	}
	if _, err := ValidatePackage(build(map[string]string{"theme.json": manifest, "../evil.js": "x"}), "aurora", "1.0.0"); err == nil {
		t.Fatal("路径逃逸必须拒绝")
	}
	if _, err := ValidatePackage(good, "other", "1.0.0"); err == nil {
		t.Fatal("键不一致必须拒绝")
	}
}
