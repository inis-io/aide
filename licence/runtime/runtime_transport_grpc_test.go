package runtime

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"os"
	"testing"
	"time"

	licencev1 "github.com/inis-io/aide/licence/proto/licence/v1"
	LicenceProtocol "github.com/inis-io/aide/licence/protocol"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"
)

type runtimeLicenseServer struct {
	licencev1.UnimplementedLicenseRuntimeServiceServer
	t *testing.T
}

type rejectingRuntimeLicenseServer struct {
	licencev1.UnimplementedLicenseRuntimeServiceServer
}

func (rejectingRuntimeLicenseServer) Activate(context.Context, *licencev1.ActivateRequest) (*licencev1.RuntimeResponse, error) {
	// 终态拒绝：自然过期（EXPIRED）已被产品语义放开为免费版激活，拒绝语义无信封不落盘以吊销态为例
	return &licencev1.RuntimeResponse{Status: LicenceProtocol.StatusRevoked, ServerTime: time.Now().UnixMilli()}, nil
}

func (s runtimeLicenseServer) check(ctx context.Context, signed bool) {
	s.t.Helper()
	if !signed {
		return
	}
	md, _ := metadata.FromIncomingContext(ctx)
	for _, key := range []string{LicenceProtocol.MetadataToken, LicenceProtocol.MetadataTimestamp, LicenceProtocol.MetadataNonce, LicenceProtocol.MetadataSignature, LicenceProtocol.MetadataSignVersion} {
		if len(md.Get(key)) == 0 {
			s.t.Fatalf("缺少签名 metadata %s", key)
		}
	}
}
func (s runtimeLicenseServer) Activate(context.Context, *licencev1.ActivateRequest) (*licencev1.RuntimeResponse, error) {
	return &licencev1.RuntimeResponse{Status: LicenceProtocol.StatusValid, ServerTime: time.Now().UnixMilli()}, nil
}
func (s runtimeLicenseServer) Validate(ctx context.Context, _ *licencev1.ValidateRequest) (*licencev1.RuntimeResponse, error) {
	s.check(ctx, true)
	return &licencev1.RuntimeResponse{Status: LicenceProtocol.StatusValid, ServerTime: time.Now().UnixMilli()}, nil
}
func (s runtimeLicenseServer) Current(ctx context.Context, _ *licencev1.CurrentLicenseRequest) (*licencev1.RuntimeResponse, error) {
	s.check(ctx, true)
	return &licencev1.RuntimeResponse{Status: LicenceProtocol.StatusValid, ServerTime: time.Now().UnixMilli()}, nil
}

type runtimeUpdateServer struct {
	licencev1.UnimplementedUpdateRuntimeServiceServer
}

func (runtimeUpdateServer) Check(context.Context, *licencev1.UpdateCheckRequest) (*licencev1.UpdateCheckResponse, error) {
	return &licencev1.UpdateCheckResponse{Status: LicenceProtocol.StatusValid}, nil
}
func (runtimeUpdateServer) Report(context.Context, *licencev1.UpdateReportRequest) (*licencev1.UpdateReportResponse, error) {
	return &licencev1.UpdateReportResponse{Status: LicenceProtocol.StatusValid}, nil
}
func (runtimeUpdateServer) AppendLogs(context.Context, *licencev1.UpdateLogsRequest) (*licencev1.UpdateReportResponse, error) {
	return &licencev1.UpdateReportResponse{Status: LicenceProtocol.StatusValid}, nil
}

type runtimeSaasServer struct {
	licencev1.UnimplementedSaasRuntimeServiceServer
}

func (runtimeSaasServer) Sync(context.Context, *licencev1.TenantSyncRequest) (*licencev1.TenantSyncResponse, error) {
	return &licencev1.TenantSyncResponse{
		Status:           LicenceProtocol.StatusValid,
		PlatformManifest: &licencev1.TenantManifest{Version: 2, MenusJson: []byte(`[{"code":"console"}]`)},
		TenantManifest:   &licencev1.TenantManifest{Version: 3, MenusJson: []byte(`[{"code":"workspace"}]`)},
	}, nil
}
func (runtimeSaasServer) Search(context.Context, *licencev1.TenantSearchRequest) (*licencev1.TenantSearchResponse, error) {
	return &licencev1.TenantSearchResponse{
		Status:  LicenceProtocol.StatusValid,
		Tenants: []*licencev1.TenantSearchItem{{TenantCode: "mes-east", TenantName: "华东工厂"}},
	}, nil
}
func (runtimeSaasServer) Validate(context.Context, *licencev1.TenantValidateRequest) (*licencev1.TenantResponse, error) {
	return &licencev1.TenantResponse{Status: LicenceProtocol.StatusValid}, nil
}
func (runtimeSaasServer) Current(context.Context, *licencev1.TenantCurrentRequest) (*licencev1.TenantResponse, error) {
	return &licencev1.TenantResponse{Status: LicenceProtocol.StatusValid}, nil
}

type runtimePlatformConfigServer struct {
	licencev1.UnimplementedPlatformConfigRuntimeServiceServer
}

func (runtimePlatformConfigServer) Sync(context.Context, *licencev1.PlatformConfigSyncRequest) (*licencev1.PlatformConfigSyncResponse, error) {
	return &licencev1.PlatformConfigSyncResponse{Status: LicenceProtocol.StatusValid}, nil
}

// runtimeEventServer - 事件订阅 gRPC 服务端流假实现：
// 校验签名 metadata 齐全；按 sinceEventId 过滤并现场重签；failCode 非零时直接报错（非放行态模拟）
type runtimeEventServer struct {
	licencev1.UnimplementedEventRuntimeServiceServer
	t        *testing.T
	seed     []byte
	events   []fakeEvent
	failCode codes.Code
}

func (s runtimeEventServer) Subscribe(request *licencev1.EventSubscribeRequest, stream licencev1.EventRuntimeService_SubscribeServer) error {
	s.t.Helper()
	md, _ := metadata.FromIncomingContext(stream.Context())
	for _, key := range []string{LicenceProtocol.MetadataToken, LicenceProtocol.MetadataTimestamp, LicenceProtocol.MetadataNonce, LicenceProtocol.MetadataSignature, LicenceProtocol.MetadataSignVersion} {
		if len(md.Get(key)) == 0 {
			s.t.Fatalf("缺少签名 metadata %s", key)
		}
	}
	if s.failCode != codes.OK {
		return status.Error(s.failCode, "许可证非放行态：SUSPENDED")
	}
	for _, event := range s.events {
		if event.eventId <= request.GetSinceEventId() {
			continue
		}
		envelope, err := signCallbackEnvelope(s.seed, event)
		if err != nil {
			return err
		}
		if err := stream.Send(&licencev1.EventMessage{EventId: event.eventId, EnvelopeJson: envelope}); err != nil {
			return err
		}
	}
	return nil
}

func newTestEventTransport(t *testing.T, eventServer licencev1.EventRuntimeServiceServer) (*grpcRuntimeTransport, error) {
	t.Helper()
	listener := bufconn.Listen(1 << 20)
	server := grpc.NewServer()
	licencev1.RegisterEventRuntimeServiceServer(server, eventServer)
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(server.Stop)
	conn, err := grpc.NewClient("passthrough:///bufnet", grpc.WithTransportCredentials(insecure.NewCredentials()), grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) { return listener.Dial() }))
	if err != nil {
		return nil, err
	}
	t.Cleanup(func() { _ = conn.Close() })
	seed, _, err := LicenceProtocol.GenerateKeyPair()
	if err != nil {
		return nil, err
	}
	client := &Client{options: Options{HTTPTimeout: time.Second}, state: runtimeState{ActivationToken: "token", ClientSeed: hex.EncodeToString(seed)}}
	return &grpcRuntimeTransport{client: client, conn: conn, event: licencev1.NewEventRuntimeServiceClient(conn)}, nil
}

// TestGRPCRejectedActivationDoesNotPoisonState - gRPC 拒绝响应与 HTTP 共用无信封不落盘语义。
func TestGRPCRejectedActivationDoesNotPoisonState(t *testing.T) {

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	server := grpc.NewServer()
	licencev1.RegisterLicenseRuntimeServiceServer(server, rejectingRuntimeLicenseServer{})
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(server.Stop)
	dir := t.TempDir()
	options := Options{
		ServerURL: "grpc://" + listener.Addr().String(), LicenseNo: "LIC-2026-000123", Salt: "test-salt",
		PublicKeys: map[string]string{"license-key-2026-01": "unused-for-rejected-activation"},
		StorageDir: dir, Fingerprint: "test-fingerprint", HTTPTimeout: time.Second,
		Transport: TransportGRPC, GRPC: GRPCOptions{AllowInsecure: true},
	}

	first, err := New(options)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = first.Close() })
	if err = first.Start(t.Context()); err == nil || err.Error() != "激活被拒绝："+LicenceProtocol.StatusRevoked {
		t.Fatalf("gRPC 首次激活应返回业务拒绝，实际: %v", err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("gRPC 激活被拒绝不应保留无信封状态文件: %v", entries)
	}

	second, err := New(options)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = second.Close() })
	if err = second.Start(t.Context()); err == nil || err.Error() != "激活被拒绝："+LicenceProtocol.StatusRevoked {
		t.Fatalf("gRPC 重启后应继续返回业务拒绝，实际: %v", err)
	}
}

// TestGRPCRuntimeTransportSubscribeEvents - gRPC 服务端流订阅：收集事件 + metadata 签名齐全 + 非放行态错误归一
func TestGRPCRuntimeTransportSubscribeEvents(t *testing.T) {

	seed, _, err := LicenceProtocol.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	server := runtimeEventServer{t: t, seed: seed, events: []fakeEvent{
		{eventId: 1, eventNo: "EVT-2026-000001", event: "saas.tenant.created", data: json.RawMessage(`{"tenantNo":"T1"}`)},
		{eventId: 2, eventNo: "EVT-2026-000002", event: "saas.plan.updated", data: json.RawMessage(`{"planCode":"pro"}`)},
	}}
	transport, err := newTestEventTransport(t, server)
	if err != nil {
		t.Fatal(err)
	}

	result, err := transport.SubscribeEvents(context.Background(), "LIC-2026-000123", 0, 100*time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Events) != 2 {
		t.Fatalf("应收集 2 条事件，实际 %d", len(result.Events))
	}
	if result.Events[0].EventId != 1 || result.Events[1].EventId != 2 {
		t.Fatalf("事件顺序错误: %d %d", result.Events[0].EventId, result.Events[1].EventId)
	}
	// 匿名结构内联解析信封（根包测试不反向依赖 callback 子包的 ParseCallbackEnvelope）
	var envelope struct {
		Payload struct {
			Event string `json:"event"`
		} `json:"payload"`
	}
	if err = json.Unmarshal(result.Events[1].Envelope, &envelope); err != nil || envelope.Payload.Event != "saas.plan.updated" {
		t.Fatalf("信封解析失败: %v %v", envelope.Payload.Event, err)
	}

	// sinceEventId 过滤：只返回 > since 的事件
	result, err = transport.SubscribeEvents(context.Background(), "LIC-2026-000123", 1, 100*time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Events) != 1 || result.Events[0].EventId != 2 {
		t.Fatalf("sinceEventId 过滤错误: %d 条 %+v", len(result.Events), result.Events)
	}
}

// TestGRPCRuntimeTransportSubscribeNonPassThrough - 非放行态 gRPC 服务端流报错 → 归一为同一错误文本
func TestGRPCRuntimeTransportSubscribeNonPassThrough(t *testing.T) {

	seed, _, err := LicenceProtocol.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	transport, err := newTestEventTransport(t, runtimeEventServer{t: t, seed: seed, failCode: codes.FailedPrecondition})
	if err != nil {
		t.Fatal(err)
	}
	_, err = transport.SubscribeEvents(context.Background(), "LIC-2026-000123", 0, 100*time.Millisecond)
	if err == nil || err.Error() != "许可证非放行态：SUSPENDED" {
		t.Fatalf("非放行态错误文本应归一为'许可证非放行态：SUSPENDED'，实际 %v", err)
	}
}

func TestGRPCRuntimeTransportMapsAllRoutes(t *testing.T) {
	listener := bufconn.Listen(1 << 20)
	server := grpc.NewServer()
	licencev1.RegisterLicenseRuntimeServiceServer(server, runtimeLicenseServer{t: t})
	licencev1.RegisterUpdateRuntimeServiceServer(server, runtimeUpdateServer{})
	licencev1.RegisterSaasRuntimeServiceServer(server, runtimeSaasServer{})
	licencev1.RegisterPlatformConfigRuntimeServiceServer(server, runtimePlatformConfigServer{})
	go func() { _ = server.Serve(listener) }()
	defer server.Stop()
	conn, err := grpc.NewClient("passthrough:///bufnet", grpc.WithTransportCredentials(insecure.NewCredentials()), grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) { return listener.Dial() }))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	seed, _, err := LicenceProtocol.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	client := &Client{options: Options{HTTPTimeout: time.Second}, state: runtimeState{ActivationToken: "token", ClientSeed: hex.EncodeToString(seed)}}
	transport := &grpcRuntimeTransport{client: client, conn: conn, license: licencev1.NewLicenseRuntimeServiceClient(conn), update: licencev1.NewUpdateRuntimeServiceClient(conn), saas: licencev1.NewSaasRuntimeServiceClient(conn), platformConfig: licencev1.NewPlatformConfigRuntimeServiceClient(conn)}
	cases := []struct {
		name, method, uri, body string
		signed                  bool
	}{
		{"activate", http.MethodPost, "/api/v1/licenses/activate", `{"licenseNo":"LIC-1"}`, false}, {"validate", http.MethodPost, "/api/v1/licenses/validate", `{"licenseNo":"LIC-1"}`, true}, {"current", http.MethodGet, "/api/v1/licenses/current?licenseNo=LIC-1", "", true},
		{"update-check", http.MethodPost, "/api/v1/updates/check", `{"licenseNo":"LIC-1"}`, true}, {"update-report", http.MethodPost, "/api/v1/updates/report", `{"licenseNo":"LIC-1"}`, true}, {"update-logs", http.MethodPost, "/api/v1/updates/logs", `{"licenseNo":"LIC-1"}`, true},
		{"tenant-sync", http.MethodPost, "/api/v1/saas/tenants/sync", `{"licenseNo":"LIC-1"}`, true}, {"tenant-search", http.MethodPost, "/api/v1/saas/tenants/search", `{"licenseNo":"LIC-1","prefix":"mes"}`, true}, {"tenant-validate", http.MethodPost, "/api/v1/saas/tenants/validate", `{"licenseNo":"LIC-1","tenantCode":"t1"}`, true}, {"tenant-current", http.MethodGet, "/api/v1/saas/tenants/current?licenseNo=LIC-1&tenantCode=t1", "", true}, {"platform-config-sync", http.MethodPost, "/api/v1/platform/configs/sync", `{"licenseNo":"LIC-1"}`, true},
	}
	for _, item := range cases {
		t.Run(item.name, func(t *testing.T) {
			code, _, err := transport.RoundTrip(context.Background(), item.method, item.uri, []byte(item.body), item.signed)
			if err != nil {
				t.Fatal(err)
			}
			if code != http.StatusOK {
				t.Fatalf("code=%d", code)
			}
		})
	}
	_, raw, err := transport.RoundTrip(context.Background(), http.MethodPost, "/api/v1/saas/tenants/sync", []byte(`{"licenseNo":"LIC-1"}`), true)
	if err != nil {
		t.Fatal(err)
	}
	var syncResult syncResponse
	if err = json.Unmarshal(raw, &syncResult); err != nil {
		t.Fatal(err)
	}
	if syncResult.Manifests == nil || syncResult.Manifests.Platform == nil || syncResult.Manifests.Platform.Version != 2 || syncResult.Manifests.Tenant == nil || syncResult.Manifests.Tenant.Version != 3 {
		t.Fatalf("gRPC 双轨菜单映射不符: %s", raw)
	}
	if err = transport.Close(); err != nil {
		t.Fatal(err)
	}
	if err = transport.Close(); err != nil {
		t.Fatal(err)
	}
}

// runtimeSaasPlatformNilServer - platform 轨未发布的租户运行面假服务端：只返回 tenant 轨清单
type runtimeSaasPlatformNilServer struct {
	licencev1.UnimplementedSaasRuntimeServiceServer
}

func (runtimeSaasPlatformNilServer) Sync(context.Context, *licencev1.TenantSyncRequest) (*licencev1.TenantSyncResponse, error) {
	return &licencev1.TenantSyncResponse{
		Status:         LicenceProtocol.StatusValid,
		TenantManifest: &licencev1.TenantManifest{Version: 3, MenusJson: []byte(`[{"code":"workspace"}]`)},
	}, nil
}

// TestGRPCRuntimeTenantSyncAllowsNilPlatformManifest - 双清单 platform 轨为 nil 的分支：
// gRPC 映射必须原样保留 platform=nil（未发布轨），不得误报缺失或填充空清单
func TestGRPCRuntimeTenantSyncAllowsNilPlatformManifest(t *testing.T) {

	listener := bufconn.Listen(1 << 20)
	server := grpc.NewServer()
	licencev1.RegisterSaasRuntimeServiceServer(server, runtimeSaasPlatformNilServer{})
	go func() { _ = server.Serve(listener) }()
	defer server.Stop()
	conn, err := grpc.NewClient("passthrough:///bufnet", grpc.WithTransportCredentials(insecure.NewCredentials()), grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) { return listener.Dial() }))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	seed, _, err := LicenceProtocol.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	client := &Client{options: Options{HTTPTimeout: time.Second}, state: runtimeState{ActivationToken: "token", ClientSeed: hex.EncodeToString(seed)}}
	transport := &grpcRuntimeTransport{client: client, conn: conn, saas: licencev1.NewSaasRuntimeServiceClient(conn)}

	_, raw, err := transport.RoundTrip(context.Background(), http.MethodPost, "/api/v1/saas/tenants/sync", []byte(`{"licenseNo":"LIC-1"}`), true)
	if err != nil {
		t.Fatal(err)
	}
	var syncResult syncResponse
	if err = json.Unmarshal(raw, &syncResult); err != nil {
		t.Fatal(err)
	}
	if syncResult.Manifests == nil || syncResult.Manifests.Platform != nil || syncResult.Manifests.Tenant == nil || syncResult.Manifests.Tenant.Version != 3 {
		t.Fatalf("platform 轨为 nil 的双轨菜单映射不符: %s", raw)
	}
	_ = transport.Close()
}

// runtimeSeatServer - 席位映射断言用运行面假服务端：
// Activate 捕获 deviceName 上送并返回 seatNo/activationNo/expiresAt，
// 验证 gRPC activate 的 device_name 上送与 seat_no 回填映射
type runtimeSeatServer struct {
	licencev1.UnimplementedLicenseRuntimeServiceServer
	t          *testing.T
	deviceName string
	// siteDomain - activate/validate 捕获的站点域名
	siteDomain string
	// validateDomain - validate 捕获的站点域名（与 activate 分开记录）
	validateDomain string
}

func (s *runtimeSeatServer) Activate(_ context.Context, request *licencev1.ActivateRequest) (*licencev1.RuntimeResponse, error) {
	s.deviceName = request.GetDeviceName()
	s.siteDomain = request.GetSiteDomain()
	return &licencev1.RuntimeResponse{
		Status: LicenceProtocol.StatusValid, ServerTime: time.Now().UnixMilli(),
		ActivationNo: "ACT-2026-000007", SeatNo: "SEAT-2026-000007",
		ExpiresAt: time.Now().UnixMilli() + 7*24*3600*1000,
	}, nil
}

func (s *runtimeSeatServer) Validate(_ context.Context, request *licencev1.ValidateRequest) (*licencev1.RuntimeResponse, error) {
	s.validateDomain = request.GetSiteDomain()
	return &licencev1.RuntimeResponse{
		Status: LicenceProtocol.StatusValid, ServerTime: time.Now().UnixMilli(),
		ExpiresAt: time.Now().UnixMilli() + 7*24*3600*1000,
	}, nil
}

// TestGRPCRuntimeActivateMapsDeviceNameAndSeatNo - gRPC activate：
// deviceName 随 ActivateRequest 上送，seatNo 经 runtimeMap 回填进协议无关 JSON 响应
func TestGRPCRuntimeActivateMapsDeviceNameAndSeatNo(t *testing.T) {

	listener := bufconn.Listen(1 << 20)
	server := grpc.NewServer()
	seatServer := &runtimeSeatServer{t: t}
	licencev1.RegisterLicenseRuntimeServiceServer(server, seatServer)
	go func() { _ = server.Serve(listener) }()
	defer server.Stop()
	conn, err := grpc.NewClient("passthrough:///bufnet", grpc.WithTransportCredentials(insecure.NewCredentials()), grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) { return listener.Dial() }))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	seed, _, err := LicenceProtocol.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	client := &Client{options: Options{HTTPTimeout: time.Second}, state: runtimeState{ActivationToken: "token", ClientSeed: hex.EncodeToString(seed)}}
	transport := &grpcRuntimeTransport{client: client, conn: conn, license: licencev1.NewLicenseRuntimeServiceClient(conn)}

	body, err := json.Marshal(activateBody{
		LicenseNo: "LIC-2026-000123", FingerprintHash: "fp-hash", ClientPublicKey: "pub", DeviceName: "dev-notebook",
	})
	if err != nil {
		t.Fatal(err)
	}
	code, raw, err := transport.RoundTrip(context.Background(), http.MethodPost, "/api/v1/licenses/activate", body, false)
	if err != nil {
		t.Fatal(err)
	}
	if code != http.StatusOK {
		t.Fatalf("code=%d", code)
	}
	if seatServer.deviceName != "dev-notebook" {
		t.Fatalf("deviceName 未随 gRPC 请求上送: %q", seatServer.deviceName)
	}
	var response runtimeResponse
	if err = json.Unmarshal(raw, &response); err != nil {
		t.Fatal(err)
	}
	if response.SeatNo != "SEAT-2026-000007" || response.ActivationNo != "ACT-2026-000007" {
		t.Fatalf("seatNo 回填映射不符: %s", string(raw))
	}
	if response.ExpiresAt <= 0 {
		t.Fatalf("expiresAt 回填映射不符: %s", string(raw))
	}
}

// TestGRPCRuntimeSiteDomain - gRPC：siteDomain 随 activate/validate 双请求上送（site_domain 字段映射）
func TestGRPCRuntimeSiteDomain(t *testing.T) {

	listener := bufconn.Listen(1 << 20)
	server := grpc.NewServer()
	seatServer := &runtimeSeatServer{t: t}
	licencev1.RegisterLicenseRuntimeServiceServer(server, seatServer)
	go func() { _ = server.Serve(listener) }()
	defer server.Stop()
	conn, err := grpc.NewClient("passthrough:///bufnet", grpc.WithTransportCredentials(insecure.NewCredentials()), grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) { return listener.Dial() }))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	seed, _, err := LicenceProtocol.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	client := &Client{options: Options{HTTPTimeout: time.Second}, state: runtimeState{ActivationToken: "token", ClientSeed: hex.EncodeToString(seed)}}
	transport := &grpcRuntimeTransport{client: client, conn: conn, license: licencev1.NewLicenseRuntimeServiceClient(conn)}

	activate, err := json.Marshal(activateBody{
		LicenseNo: "LIC-2026-000123", FingerprintHash: "fp-hash", ClientPublicKey: "pub", SiteDomain: "https://demo.example.com",
	})
	if err != nil {
		t.Fatal(err)
	}
	code, _, err := transport.RoundTrip(context.Background(), http.MethodPost, "/api/v1/licenses/activate", activate, false)
	if err != nil {
		t.Fatal(err)
	}
	if code != http.StatusOK {
		t.Fatalf("activate code=%d", code)
	}
	if seatServer.siteDomain != "https://demo.example.com" {
		t.Fatalf("siteDomain 未随 gRPC activate 上送: %q", seatServer.siteDomain)
	}

	validate, err := json.Marshal(validateBody{
		LicenseNo: "LIC-2026-000123", FingerprintHash: "fp-hash", Version: "1.0.0", SiteDomain: "https://demo.example.com",
	})
	if err != nil {
		t.Fatal(err)
	}
	code, _, err = transport.RoundTrip(context.Background(), http.MethodPost, "/api/v1/licenses/validate", validate, false)
	if err != nil {
		t.Fatal(err)
	}
	if code != http.StatusOK {
		t.Fatalf("validate code=%d", code)
	}
	if seatServer.validateDomain != "https://demo.example.com" {
		t.Fatalf("siteDomain 未随 gRPC validate 上送: %q", seatServer.validateDomain)
	}
}

// ============================= 激活码换证入座（ActivateByCode / provision 分支） =============================

// runtimeProvisionCodeServer - 激活码 provision 分支 gRPC 假服务端：校验签名 metadata、
// 捕获激活码四要素；status 非空且非 OK 时返回业务拒绝（与 HTTP 侧同形的 status/message），
// conflict 非空时随 ACTIVATION_CONFLICT 下发对比载荷；licenseNo 空 = 与当前证同号（同证幂等短路）。
type runtimeProvisionCodeServer struct {
	licencev1.UnimplementedLicenseRuntimeServiceServer
	activationCode     string
	currentLicenseNo   string
	releaseOldSeat     bool
	confirmReplace     bool
	status             string
	message            string
	retryAfterMs       int64
	licenseNo          string
	fingerprintHash    string
	requireFingerprint bool
	provisionCalls     int
	conflict           *licencev1.ProvisionConflictView
	missing            []string
	failCode           codes.Code
}

func (this *runtimeProvisionCodeServer) ProvisionByPlan(ctx context.Context, request *licencev1.ProvisionRequest) (*licencev1.ProvisionResponse, error) {

	md, _ := metadata.FromIncomingContext(ctx)
	for _, key := range []string{LicenceProtocol.MetadataToken, LicenceProtocol.MetadataTimestamp, LicenceProtocol.MetadataNonce, LicenceProtocol.MetadataSignature, LicenceProtocol.MetadataSignVersion} {
		if len(md.Get(key)) == 0 {
			this.missing = append(this.missing, key)
		}
	}
	this.activationCode = request.GetActivationCode()
	this.currentLicenseNo = request.GetCurrentLicenseNo()
	this.releaseOldSeat = request.GetReleaseOldSeat()
	this.confirmReplace = request.GetConfirmReplace()
	if this.failCode != codes.OK {
		return nil, status.Error(this.failCode, "许可证或实例信息无效")
	}
	this.provisionCalls++
	if this.requireFingerprint && request.GetFingerprintHash() == "" {
		return &licencev1.ProvisionResponse{Status: "FINGERPRINT_REQUIRED", Salt: "salt-grpc", ServerTime: time.Now().UnixMilli()}, nil
	}
	this.fingerprintHash = request.GetFingerprintHash()
	code := this.status
	if code == "" {
		code = "OK"
	}
	response := &licencev1.ProvisionResponse{
		Status: code, ServerTime: time.Now().UnixMilli(), Message: this.message,
		Conflict: this.conflict, RetryAfterMs: this.retryAfterMs,
	}
	if code != "OK" {
		return response, nil
	}
	response.LicenseNo = this.licenseNo
	if response.LicenseNo == "" {
		response.LicenseNo = "LIC-2026-000123"
	}
	response.Salt = "salt-grpc"
	response.Customer = &licencev1.ProvisionCustomerView{MaskAccount: "r***@x.com", BoundAt: 123}
	return response, nil
}

// newProvisionCodeGRPCClient - bufconn 内存 gRPC 承载的裸 Client（预置 token/私钥，免激活）。
func newProvisionCodeGRPCClient(t *testing.T, server licencev1.LicenseRuntimeServiceServer) *Client {

	t.Helper()
	listener := bufconn.Listen(1 << 20)
	grpcServer := grpc.NewServer()
	licencev1.RegisterLicenseRuntimeServiceServer(grpcServer, server)
	go func() { _ = grpcServer.Serve(listener) }()
	t.Cleanup(grpcServer.Stop)
	conn, err := grpc.NewClient("passthrough:///bufnet", grpc.WithTransportCredentials(insecure.NewCredentials()), grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) { return listener.Dial() }))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	seed, _, err := LicenceProtocol.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	client := &Client{options: Options{
		HTTPTimeout: time.Second, StorageDir: t.TempDir(),
		ProjectNo: "INIS-TEST", LicenseNo: "LIC-2026-000123",
	}, state: runtimeState{ActivationToken: "token", ClientSeed: hex.EncodeToString(seed)}}
	client.transport = &grpcRuntimeTransport{client: client, conn: conn, license: licencev1.NewLicenseRuntimeServiceClient(conn)}
	return client
}

// TestGRPCActivateByCodeFields - gRPC 激活码换证：激活码四要素随 ProvisionRequest 上送、
// 签名 metadata 齐全（withSign 透传）。平台返回与当前证同号走同证幂等短路（Reactivate 因假服务端
// 未实现 Activate 而报错，请求映射断言在错误返回前已完成；同证全链路见 HTTP 侧 TestClientActivateByCodeSameLicence）。
func TestGRPCActivateByCodeFields(t *testing.T) {

	server := &runtimeProvisionCodeServer{requireFingerprint: true}
	client := newProvisionCodeGRPCClient(t, server)
	client.options.Fingerprint = "test-fingerprint"
	_, err := client.ActivateByCode(context.Background(), "ABCD-EFGH-IJKL", true)
	if err == nil {
		t.Fatal("假服务端未实现 Activate，同证幂等应随 Reactivate 报错")
	}
	if len(server.missing) > 0 {
		t.Fatalf("缺少签名 metadata: %v", server.missing)
	}
	if server.activationCode != "ABCD-EFGH-IJKL" {
		t.Fatalf("激活码未随 gRPC 上送: %q", server.activationCode)
	}
	if server.currentLicenseNo != "LIC-2026-000123" {
		t.Fatalf("当前许可证编号未随 gRPC 上送: %q", server.currentLicenseNo)
	}
	if !server.releaseOldSeat {
		t.Fatal("旧席位释放标记未随 gRPC 上送")
	}
	if !server.confirmReplace {
		t.Fatal("冲突确认标记未随 gRPC 上送")
	}
	if server.provisionCalls != 2 || server.fingerprintHash == "" {
		t.Fatalf("缺指纹应挑战后重试并携带指纹: calls=%d fingerprint=%q", server.provisionCalls, server.fingerprintHash)
	}
}

// TestGRPCActivateByCodeConflict - gRPC 冲突载荷：ACTIVATION_CONFLICT + conflict 经
// provisionMap 合成同形 JSON 后解析为 *ActivationConflictError。
func TestGRPCActivateByCodeConflict(t *testing.T) {

	server := &runtimeProvisionCodeServer{
		status:  "ACTIVATION_CONFLICT",
		message: "当前许可证已持付费套餐",
		conflict: &licencev1.ProvisionConflictView{
			CurrentPlan: &licencev1.ProvisionConflictPlan{LicenseNo: "LIC-2026-000123", PlanCode: "std", PlanName: "标准版", Billing: "yearly", Paid: true},
			TargetPlan:  &licencev1.ProvisionConflictPlan{LicenseNo: "LIC-2026-000999", PlanCode: "pro", PlanName: "专业版", Billing: "monthly", Paid: true},
			SeatUsed:    1, SeatLimit: 3,
		},
	}
	client := newProvisionCodeGRPCClient(t, server)
	_, err := client.ActivateByCode(context.Background(), "ABCD-EFGH-IJKL", false)
	var conflict *ActivationConflictError
	if !errors.As(err, &conflict) {
		t.Fatalf("gRPC 冲突应可断言为 *ActivationConflictError，实际 %T（%v）", err, err)
	}
	if conflict.CurrentPlan.PlanCode != "std" || conflict.TargetPlan.PlanCode != "pro" {
		t.Fatalf("gRPC 冲突对比载荷不符: %+v", conflict)
	}
	if conflict.SeatUsed != 1 || conflict.SeatLimit != 3 {
		t.Fatalf("gRPC 席位占用载荷不符: %d/%d", conflict.SeatUsed, conflict.SeatLimit)
	}
}

// TestGRPCActivateByCodeRejected - gRPC 业务拒绝：status/message 原样以 *ProvisionError 透传。
func TestGRPCActivateByCodeRejected(t *testing.T) {

	server := &runtimeProvisionCodeServer{status: "ACTIVATION_INVALID", message: "激活码无效或已过期"}
	client := newProvisionCodeGRPCClient(t, server)
	_, err := client.ActivateByCode(context.Background(), "ABCD-EFGH-IJKL", false)
	provisionErr, ok := err.(*ProvisionError)
	if !ok {
		t.Fatalf("gRPC 业务拒绝应可断言为 *ProvisionError，实际 %T", err)
	}
	if provisionErr.Status != "ACTIVATION_INVALID" || provisionErr.Message != "激活码无效或已过期" {
		t.Fatalf("gRPC 业务拒绝透传不符: %+v", provisionErr)
	}
}

// TestGRPCProvisionRateLimitedRetryAfter - gRPC 限流退避提示：retry_after_ms 经 provisionMap
// 合成同形 JSON 后透传为 *ProvisionError.RetryAfterMs（与 HTTP 侧语义一致）。
func TestGRPCProvisionRateLimitedRetryAfter(t *testing.T) {

	server := &runtimeProvisionCodeServer{status: "RATE_LIMITED", message: "请求过于频繁", retryAfterMs: 599000}
	client := newProvisionCodeGRPCClient(t, server)
	_, err := client.ActivateByCode(context.Background(), "ABCD-EFGH-IJKL", false)
	provisionErr, ok := err.(*ProvisionError)
	if !ok {
		t.Fatalf("gRPC 限流拒绝应可断言为 *ProvisionError，实际 %T", err)
	}
	if provisionErr.Status != "RATE_LIMITED" || provisionErr.RetryAfterMs != 599000 {
		t.Fatalf("gRPC 限流退避提示透传不符: %+v", provisionErr)
	}
}

// TestGRPCActivateByCodeNotFound - gRPC NotFound（许可证已删除）经 transport 归一为 404 + 空 body，
// 公开方法必须返回「许可证或实例信息无效」而非空 body 的 JSON 解析错误。
func TestGRPCActivateByCodeNotFound(t *testing.T) {

	server := &runtimeProvisionCodeServer{failCode: codes.NotFound}
	client := newProvisionCodeGRPCClient(t, server)
	_, err := client.ActivateByCode(context.Background(), "ABCD-EFGH-IJKL", false)
	if err == nil || err.Error() != "许可证或实例信息无效" {
		t.Fatalf("gRPC NotFound 应归一为「许可证或实例信息无效」，实际 %v", err)
	}
}

// ============================= 客户账号绑定（CustomerBind） =============================

// runtimeCustomerBindServer - 客户账号绑定 gRPC 假服务端：校验签名 metadata、捕获授权票据。
type runtimeCustomerBindServer struct {
	licencev1.UnimplementedLicenseRuntimeServiceServer
	code        string
	redirectUri string
	state       string
	status      string
	message     string
	missing     []string
	failCode    codes.Code
}

func (this *runtimeCustomerBindServer) CustomerBind(ctx context.Context, request *licencev1.CustomerBindRequest) (*licencev1.CustomerBindResponse, error) {
	md, _ := metadata.FromIncomingContext(ctx)
	for _, key := range []string{LicenceProtocol.MetadataToken, LicenceProtocol.MetadataTimestamp, LicenceProtocol.MetadataNonce, LicenceProtocol.MetadataSignature, LicenceProtocol.MetadataSignVersion} {
		if len(md.Get(key)) == 0 {
			this.missing = append(this.missing, key)
		}
	}
	this.code = request.GetCode()
	if this.failCode != codes.OK {
		return nil, status.Error(this.failCode, "许可证或实例信息无效")
	}
	code := this.status
	if code == "" {
		code = "OK"
	}
	response := &licencev1.CustomerBindResponse{Status: code}
	if code != "OK" {
		response.Message = this.message
		return response, nil
	}
	response.Customer = &licencev1.ProvisionCustomerView{MaskAccount: "r***@x.com", BoundAt: 123}
	return response, nil
}

func (this *runtimeCustomerBindServer) CustomerBindPrepare(ctx context.Context, request *licencev1.CustomerBindPrepareRequest) (*licencev1.CustomerBindPrepareResponse, error) {
	md, _ := metadata.FromIncomingContext(ctx)
	for _, key := range []string{LicenceProtocol.MetadataToken, LicenceProtocol.MetadataTimestamp, LicenceProtocol.MetadataNonce, LicenceProtocol.MetadataSignature, LicenceProtocol.MetadataSignVersion} {
		if len(md.Get(key)) == 0 {
			this.missing = append(this.missing, key)
		}
	}
	this.redirectUri = request.GetRedirectUri()
	this.state = request.GetState()
	if this.failCode != codes.OK {
		return nil, status.Error(this.failCode, "许可证或实例信息无效")
	}
	code := this.status
	if code == "" {
		code = "OK"
	}
	response := &licencev1.CustomerBindPrepareResponse{Status: code, ServerTime: time.Now().UnixMilli()}
	if code != "OK" && code != "CUSTOMER_BOUND" {
		response.Message = this.message
		return response, nil
	}
	if code == "CUSTOMER_BOUND" {
		response.Customer = &licencev1.ProvisionCustomerView{MaskAccount: "r***@x.com", BoundAt: 123}
		return response, nil
	}
	response.RequestNo = "REQ-GRPC-0001"
	response.ExpiresAt = 1735689600000
	return response, nil
}

func newCustomerBindGRPCClient(t *testing.T, server licencev1.LicenseRuntimeServiceServer) *Client {
	t.Helper()
	listener := bufconn.Listen(1 << 20)
	grpcServer := grpc.NewServer()
	licencev1.RegisterLicenseRuntimeServiceServer(grpcServer, server)
	go func() { _ = grpcServer.Serve(listener) }()
	t.Cleanup(grpcServer.Stop)
	conn, err := grpc.NewClient("passthrough:///bufnet", grpc.WithTransportCredentials(insecure.NewCredentials()), grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) { return listener.Dial() }))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	seed, _, err := LicenceProtocol.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	client := &Client{options: Options{HTTPTimeout: time.Second}, state: runtimeState{ActivationToken: "token", ClientSeed: hex.EncodeToString(seed)}}
	client.transport = &grpcRuntimeTransport{client: client, conn: conn, license: licencev1.NewLicenseRuntimeServiceClient(conn)}
	return client
}

// TestGRPCCustomerBind - 绑定票据随请求上送、签名 metadata 齐全，客户视图映射一致。
func TestGRPCCustomerBind(t *testing.T) {
	server := &runtimeCustomerBindServer{}
	client := newCustomerBindGRPCClient(t, server)
	result, err := client.CustomerBind(context.Background(), "ABCD-EFGH")
	if err != nil {
		t.Fatalf("gRPC CustomerBind 失败: %v", err)
	}
	if len(server.missing) > 0 {
		t.Fatalf("缺少签名 metadata: %v", server.missing)
	}
	if server.code != "ABCD-EFGH" || result.MaskAccount != "r***@x.com" || result.BoundAt != 123 {
		t.Fatalf("gRPC 绑定请求/响应映射不符: %q %+v", server.code, result)
	}
}

// TestGRPCCustomerBindPrepare - 预注册回跳与 state 原样上送，响应字段与 HTTP 一致。
func TestGRPCCustomerBindPrepare(t *testing.T) {
	server := &runtimeCustomerBindServer{}
	client := newCustomerBindGRPCClient(t, server)
	const redirectURI = "https://im.example.com/admin/fed/bind-callback"
	const state = "0123456789abcdef0123456789abcdef"
	result, err := client.CustomerBindPrepare(context.Background(), redirectURI, state)
	if err != nil {
		t.Fatalf("gRPC 预注册失败: %v", err)
	}
	if len(server.missing) > 0 {
		t.Fatalf("缺少签名 metadata: %v", server.missing)
	}
	if server.redirectUri != redirectURI || server.state != state {
		t.Fatalf("回跳与 state 映射不符: %q %q", server.redirectUri, server.state)
	}
	if result.RequestNo != "REQ-GRPC-0001" || result.ExpiresAt != 1735689600000 {
		t.Fatalf("预注册响应映射不符: %+v", result)
	}
}

// TestGRPCCustomerBindPrepareAlreadyBound - 已绑定响应透传脱敏归属，不生成授权请求号。
func TestGRPCCustomerBindPrepareAlreadyBound(t *testing.T) {
	server := &runtimeCustomerBindServer{status: "CUSTOMER_BOUND"}
	client := newCustomerBindGRPCClient(t, server)
	result, err := client.CustomerBindPrepare(context.Background(), "https://im.example.com/callback", "state")
	if err != nil {
		t.Fatalf("gRPC 已绑定预注册失败: %v", err)
	}
	if result.RequestNo != "" || result.Customer == nil || result.Customer.MaskAccount != "r***@x.com" || result.Customer.BoundAt != 123 {
		t.Fatalf("gRPC 已绑定响应映射不符: %+v", result)
	}
}

// TestGRPCCustomerBindRejected - 业务拒绝以 *ProvisionError 原样透传。
func TestGRPCCustomerBindRejected(t *testing.T) {
	server := &runtimeCustomerBindServer{status: "BIND_INVALID", message: "授权票据无效或已过期"}
	client := newCustomerBindGRPCClient(t, server)
	_, err := client.CustomerBind(context.Background(), "ABCD-EFGH")
	provisionErr, ok := err.(*ProvisionError)
	if !ok || provisionErr.Status != "BIND_INVALID" || provisionErr.Message != "授权票据无效或已过期" {
		t.Fatalf("gRPC 业务拒绝透传不符: %T %+v", err, err)
	}
}

// TestGRPCCustomerBindNotFound - NotFound 归一为模糊凭证错误。
func TestGRPCCustomerBindNotFound(t *testing.T) {
	server := &runtimeCustomerBindServer{failCode: codes.NotFound}
	client := newCustomerBindGRPCClient(t, server)
	_, err := client.CustomerBind(context.Background(), "ABCD-EFGH")
	if err == nil || err.Error() != "许可证或实例信息无效" {
		t.Fatalf("gRPC NotFound 应归一为「许可证或实例信息无效」，实际 %v", err)
	}
}
