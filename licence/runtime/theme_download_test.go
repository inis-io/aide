package runtime

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// 本文件覆盖主题包下载（文件传输豁免，08-1 §4.7）：
// 清单内相对路径走平台代理并签名、绝对 URL（预签名/CDN）裸 GET、SHA-256/体积复核、
// 未激活闸门，以及「gRPC 传输的客户端同样走 HTTP」这一豁免语义。

// themeTestPackageBytes - 主题包罐头字节（下载层不解析内容，只复核摘要与体积）
func themeTestPackageBytes() []byte {
	return []byte("PK\x03\x04-theme-package-canned-bytes-for-download-test")
}

func themeTestSha(content []byte) string {
	sum := sha256.Sum256(content)
	return hex.EncodeToString(sum[:])
}

// newThemeDownloadClient - 已激活的 HTTP 客户端（指向假平台）
func newThemeDownloadClient(t *testing.T, serverURL string) *Client {
	t.Helper()
	client, err := New(Options{
		ServerURL: serverURL, LicenseNo: "LIC-2026-000123", Salt: "theme-test-salt",
		PublicKeys: map[string]string{"license-key-2026-01": "unused-in-theme-test"},
		StorageDir: t.TempDir(), Fingerprint: "theme-test-fingerprint", HTTPTimeout: 2 * time.Second,
	})
	if err != nil {
		t.Fatalf("New 失败: %v", err)
	}
	t.Cleanup(func() { _ = client.Close() })
	activateApisClient(t, client)
	return client
}

// TestThemeDownloadRelativeURLSigned - 清单内相对路径：拼 ServerURL、带 activation 签名头，
// 回源端点返回的 X-License-Sha256 参与校验。
func TestThemeDownloadRelativeURLSigned(t *testing.T) {
	content := themeTestPackageBytes()
	expectedSha := themeTestSha(content)
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.URL.Path != "/api/v1/themes/download" {
			t.Errorf("下载路径错误: %s", request.URL.Path)
		}
		if request.URL.Query().Get("versionNo") != "1.0.0" {
			t.Errorf("versionNo 缺失: %s", request.URL.RawQuery)
		}
		if request.Header.Get("X-License-Token") == "" || request.Header.Get("X-License-Sign") == "" {
			t.Error("平台代理下载必须携带 activation 签名头")
		}
		writer.Header().Set("X-License-Sha256", expectedSha)
		writer.Header().Set("Content-Disposition", `attachment; filename="aurora-1.0.0.zip"`)
		_, _ = writer.Write(content)
	}))
	defer server.Close()

	client := newThemeDownloadClient(t, server.URL)
	dest := filepath.Join(t.TempDir(), "aurora-1.0.0.zip")
	downloaded, err := client.DownloadThemePackage(context.Background(), ThemePackageTarget{VersionNo: "1.0.0"}, dest)
	if err != nil {
		t.Fatalf("下载应成功：%v", err)
	}
	stored, readErr := os.ReadFile(dest)
	if readErr != nil || string(stored) != string(content) {
		t.Fatalf("落盘内容不一致：%v", readErr)
	}
	if downloaded.Sha256 != expectedSha || downloaded.Size != int64(len(content)) {
		t.Fatalf("下载回执不一致：%+v", downloaded)
	}
	if _, statErr := os.Stat(dest + ".tmp"); !os.IsNotExist(statErr) {
		t.Fatal("临时文件必须清理")
	}
}

// TestThemeDownloadAbsoluteURLUnsigned - 预签名绝对 URL：不拼 ServerURL、不带签名头。
func TestThemeDownloadAbsoluteURLUnsigned(t *testing.T) {
	content := themeTestPackageBytes()
	packageServer := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.Header.Get("X-License-Token") != "" {
			t.Error("预签名绝对 URL 不得携带 activation 头")
		}
		_, _ = writer.Write(content)
	}))
	defer packageServer.Close()

	client := newThemeDownloadClient(t, "http://127.0.0.1:1")
	dest := filepath.Join(t.TempDir(), "aurora-1.0.0.zip")
	downloaded, err := client.DownloadThemePackage(context.Background(), ThemePackageTarget{
		Url: packageServer.URL + "/pkg/aurora-1.0.0.zip", Sha256: themeTestSha(content), Size: int64(len(content)),
	}, dest)
	if err != nil {
		t.Fatalf("预签名下载应成功：%v", err)
	}
	if downloaded.Size != int64(len(content)) {
		t.Fatalf("体积不一致：%+v", downloaded)
	}
}

// TestThemeDownloadRejectsMismatch - 摘要/体积不一致一律拒绝，且不留下任何产物。
func TestThemeDownloadRejectsMismatch(t *testing.T) {
	content := themeTestPackageBytes()
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		_, _ = writer.Write(content)
	}))
	defer server.Close()
	client := newThemeDownloadClient(t, server.URL)

	cases := []ThemePackageTarget{
		{Url: server.URL + "/pkg.zip", Sha256: themeTestSha([]byte("other"))},
		{Url: server.URL + "/pkg.zip", Size: int64(len(content)) + 1},
	}
	for index, target := range cases {
		dest := filepath.Join(t.TempDir(), "pkg.zip")
		if _, err := client.DownloadThemePackage(context.Background(), target, dest); err == nil {
			t.Fatalf("用例 %d 必须拒绝", index)
		}
		if _, err := os.Stat(dest); !os.IsNotExist(err) {
			t.Fatalf("用例 %d 失败后不得落盘", index)
		}
	}
}

// TestThemeDownloadRequiresActivation - 未激活（无 token/非放行态）本地直接拒绝，不发请求。
func TestThemeDownloadRequiresActivation(t *testing.T) {
	client, err := New(Options{
		ServerURL: "http://127.0.0.1:1", LicenseNo: "LIC-2026-000123", Salt: "theme-test-salt",
		PublicKeys: map[string]string{"license-key-2026-01": "unused"}, StorageDir: t.TempDir(),
	})
	if err != nil {
		t.Fatalf("New 失败: %v", err)
	}
	t.Cleanup(func() { _ = client.Close() })
	if _, err = client.DownloadThemePackage(context.Background(), ThemePackageTarget{VersionNo: "1.0.0"}, filepath.Join(t.TempDir(), "x.zip")); err != ErrThemeNotActivated {
		t.Fatalf("未激活应返回 ErrThemeNotActivated，实际 %v", err)
	}
}

// TestThemeDownloadGRPCClientUsesHTTP - 文件传输豁免：gRPC 传输的客户端下载仍走 HTTP。
func TestThemeDownloadGRPCClientUsesHTTP(t *testing.T) {
	content := themeTestPackageBytes()
	var hit bool
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		hit = true
		writer.Header().Set("X-License-Sha256", themeTestSha(content))
		_, _ = writer.Write(content)
	}))
	defer server.Close()

	client := &Client{options: Options{ServerURL: server.URL, HTTPTimeout: 2 * time.Second}}
	activateApisClient(t, client)
	client.transport = &grpcRuntimeTransport{client: client}
	dest := filepath.Join(t.TempDir(), "aurora-1.0.0.zip")
	if _, err := client.DownloadThemePackage(context.Background(), ThemePackageTarget{VersionNo: "1.0.0"}, dest); err != nil {
		t.Fatalf("gRPC 客户端下载应走 HTTP 并成功：%v", err)
	}
	if !hit {
		t.Fatal("gRPC 客户端未走 HTTP 下载")
	}
}
