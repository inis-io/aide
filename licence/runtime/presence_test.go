package runtime

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	licencev1 "github.com/inis-io/aide/licence/proto/licence/v1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/test/bufconn"
)

// ============================= 部署存在感心跳（HTTP/gRPC 双协议） =============================

// TestPresenceRoundTripHTTP - 存在感上报 HTTP：匿名无签名、字段与服务端契约逐一对齐。
func TestPresenceRoundTripHTTP(t *testing.T) {

	var captured presenceBody
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.Method != http.MethodPost || request.URL.Path != "/api/v1/licenses/presence" {
			writer.WriteHeader(http.StatusNotFound)
			return
		}
		if request.Header.Get("X-License-Token") != "" {
			t.Errorf("存在感上报不应携带激活凭证")
		}
		if err := json.NewDecoder(request.Body).Decode(&captured); err != nil {
			t.Errorf("解析请求失败: %v", err)
		}
		writer.Header().Set("Content-Type", "application/json")
		_, _ = writer.Write([]byte(`{"status":"OK","serverTime":1,"instanceNo":"INS-TEST-0001"}`))
	}))
	defer server.Close()

	client := &Client{
		options: Options{
			ServerURL: server.URL, ProjectNo: "PRJ-PRESENCE-0001",
			Version: "5.0.0", SiteDomain: "https://inis.cn", HTTPTimeout: 2 * time.Second,
		},
		fingerprint: "fp-presence-0001",
	}
	client.transport = newHTTPRuntimeTransport(client)
	client.reportPresenceOnce(context.Background(), "SN-PRESENCE-0001")

	if captured.ProjectNo != "PRJ-PRESENCE-0001" || captured.InstallSN != "SN-PRESENCE-0001" ||
		captured.FingerprintHash != "fp-presence-0001" || captured.Version != "5.0.0" ||
		captured.SiteDomain != "https://inis.cn" || captured.Integrity != "unknown" {
		t.Fatalf("存在感上报字段不符: %+v", captured)
	}
}

// presenceGRPCStub - gRPC LicenseRuntimeService 存在感测试桩。
type presenceGRPCStub struct {
	licencev1.UnimplementedLicenseRuntimeServiceServer
	got *licencev1.PresenceRequest
}

// Presence - 记录请求并返回成功。
func (this *presenceGRPCStub) Presence(_ context.Context, request *licencev1.PresenceRequest) (*licencev1.PresenceResponse, error) {
	this.got = request
	return &licencev1.PresenceResponse{Status: "OK", ServerTime: 1, InstanceNo: "INS-GRPC-0001"}, nil
}

// TestPresenceRoundTripGRPC - 存在感上报 gRPC：经 LicenseRuntimeService.Presence 一等 RPC 透传字段。
func TestPresenceRoundTripGRPC(t *testing.T) {

	stub := &presenceGRPCStub{}
	listener := bufconn.Listen(1 << 20)
	server := grpc.NewServer()
	licencev1.RegisterLicenseRuntimeServiceServer(server, stub)
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(server.Stop)
	conn, err := grpc.NewClient("passthrough:///bufnet", grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) { return listener.Dial() }))
	if err != nil {
		t.Fatalf("bufconn 建连失败: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })

	client := &Client{
		options: Options{
			ServerURL: "http://bufnet", ProjectNo: "PRJ-PRESENCE-0001",
			Version: "5.0.0", SiteDomain: "https://inis.cn", HTTPTimeout: 2 * time.Second,
		},
		fingerprint: "fp-presence-0001",
	}
	client.transport = &grpcRuntimeTransport{
		client: client, conn: conn, license: licencev1.NewLicenseRuntimeServiceClient(conn),
	}
	client.reportPresenceOnce(context.Background(), "SN-PRESENCE-0001")

	if stub.got == nil {
		t.Fatal("gRPC 服务端未收到存在感请求")
	}
	got := stub.got
	if got.GetProjectNo() != "PRJ-PRESENCE-0001" || got.GetInstallSn() != "SN-PRESENCE-0001" ||
		got.GetFingerprintHash() != "fp-presence-0001" || got.GetVersion() != "5.0.0" ||
		got.GetSiteDomain() != "https://inis.cn" || got.GetIntegrity() != "unknown" {
		t.Fatalf("gRPC 存在感字段不符: %+v", got)
	}
}

// TestPullTelemetry - 遥测字段：版本/站点域名/完整性状态。
func TestPullTelemetry(t *testing.T) {

	client := &Client{options: Options{Version: " 5.0.0 ", SiteDomain: "https://inis.cn"}}
	version, domain, integrity := client.pullTelemetry()
	if version != "5.0.0" || domain != "https://inis.cn" || integrity != "unknown" {
		t.Fatalf("遥测字段不符: %q %q %q", version, domain, integrity)
	}
}
