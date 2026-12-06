package runtime

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
)

// TestEnsureJSONResponse - 运行面 HTTP 响应 JSON 判定：JSON 对象/数组放行；
// 空体、HTML 错误页、纯文本一律归一化为 ErrPlatformUnavailable（可恢复故障）。
func TestEnsureJSONResponse(t *testing.T) {
	for _, raw := range [][]byte{
		[]byte(`{"code":0,"msg":"ok"}`),
		[]byte("  \n{\"status\":\"OK\"}"),
		[]byte(`[{"k":"v"}]`),
	} {
		if err := ensureJSONResponse(raw); err != nil {
			t.Fatalf("JSON 响应应放行: %q → %v", raw, err)
		}
	}
	for _, raw := range [][]byte{
		{},
		[]byte("   "),
		[]byte(`<html><head><title>502 Bad Gateway</title></head></html>`),
		[]byte(`Bad Gateway`),
	} {
		if err := ensureJSONResponse(raw); !errors.Is(err, ErrPlatformUnavailable) {
			t.Fatalf("非 JSON 响应应归一化为 ErrPlatformUnavailable: %q → %v", raw, err)
		}
	}
}

// TestHTTPRoundTripHTMLNormalized - 网关返回 HTML 错误页（平台宕机/重启窗口）时，
// HTTP RoundTrip 返回 ErrPlatformUnavailable 而不是 "invalid character '<'" 解析错误原文。
func TestHTTPRoundTripHTMLNormalized(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("Content-Type", "text/html")
		writer.WriteHeader(http.StatusBadGateway)
		_, _ = writer.Write([]byte(`<html><body>502 Bad Gateway</body></html>`))
	}))
	t.Cleanup(server.Close)

	client := &Client{options: Options{ServerURL: server.URL}}
	transport := newHTTPRuntimeTransport(client)
	_, _, err := transport.RoundTrip(context.Background(), http.MethodGet, "/api/v1/plans/catalog", nil, false)
	if !errors.Is(err, ErrPlatformUnavailable) {
		t.Fatalf("HTML 错误页应归一化为 ErrPlatformUnavailable，实际 %v", err)
	}

	// 正常 JSON 响应不受影响
	server.Config.Handler = http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("Content-Type", "application/json")
		_, _ = writer.Write([]byte(`{"code":0,"msg":"ok","data":{}}`))
	})
	_, raw, err := transport.RoundTrip(context.Background(), http.MethodGet, "/api/v1/plans/catalog", nil, false)
	if err != nil || string(raw) == "" {
		t.Fatalf("JSON 响应应正常透传: %v %q", err, raw)
	}
}
