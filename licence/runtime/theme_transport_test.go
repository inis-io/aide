package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/inis-io/aide/licence/apis"
	licencev1 "github.com/inis-io/aide/licence/proto/licence/v1"
	LicenceProtocol "github.com/inis-io/aide/licence/protocol"
	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"
	"google.golang.org/protobuf/proto"
)

// 本文件覆盖主题商城运行面订单 4 路径（theme-orders/create、theme-orders/query、
// theme-orders/cancel、theme-orders/rows）的 SDK 传输绑定：同一组用例分别跑 HTTP httptest 与
// gRPC bufconn（licence/AGENTS.md 双协议同组用例纪律），断言订单字段解析、幂等键
// （X-Request-Id / metadata x-request-id）一致性、业务错误等价、未激活闸门、参数校验、
// 取消/超时/网络故障在两种传输下逐项一致。
// 假平台按「服务端视角」自声明字段名（不复用 runtime 业务类型），避免客户端字段漂移自我掩盖。

// ============================= 假平台罐头数据 =============================

const (
	// themeOrderCannedOrderNo - 罐头订单号
	themeOrderCannedOrderNo = "TO-20261126-0001"
	// themeOrderCannedPayUrl - 罐头收银台链接
	themeOrderCannedPayUrl = "https://pay.example.com/cash-desk/trade/" + themeOrderCannedOrderNo
	// themeOrderCannedExpiredAt - 罐头收银台过期时间（毫秒）
	themeOrderCannedExpiredAt = int64(1700000900000)
	// themeOrderCannedCreateAt - 罐头下单时间（毫秒）
	themeOrderCannedCreateAt = int64(1700000005000)
)

// themeOrderCannedOrder - 罐头主题订单（status 可变体；pending 带收银台链接，其余状态为空串）
func themeOrderCannedOrder(orderStatus string) map[string]any {
	payUrl := ""
	if orderStatus == "pending" {
		payUrl = themeOrderCannedPayUrl
	}
	return map[string]any{
		"orderNo": themeOrderCannedOrderNo, "themeCode": "aurora", "themeName": "极光",
		"amount": 99.0, "status": orderStatus, "payUrl": payUrl,
		"paidAt": int64(0), "createAt": themeOrderCannedCreateAt,
	}
}

// themeOrderCannedProtoOrder - 罐头订单 proto（与 themeOrderCannedOrder 字段值逐一对齐）
func themeOrderCannedProtoOrder(orderStatus string) *licencev1.ThemeOrderItem {
	payUrl := ""
	if orderStatus == "pending" {
		payUrl = themeOrderCannedPayUrl
	}
	return &licencev1.ThemeOrderItem{
		OrderNo: themeOrderCannedOrderNo, ThemeCode: "aurora", ThemeName: "极光",
		Amount: 99, Status: orderStatus, PayUrl: payUrl,
		PaidAt: 0, CreateAt: themeOrderCannedCreateAt,
	}
}

// ============================= 假平台模型（HTTP 与 gRPC 共用） =============================

// themeOrderFake - 主题订单运行面假平台：罐头响应 + 请求留痕 + 失败态开关 + 幂等键防呆镜像。
type themeOrderFake struct {
	// t - 用例句柄（HTTP handler / gRPC 方法在服务端 goroutine 内运行，失败用 Errorf 记录）
	t *testing.T
	// mu - 状态与留痕读写锁
	mu sync.Mutex
	// clientPublicKey - SDK 客户端验签公钥（假平台复核请求签名，证明幂等键不进 canonical）
	clientPublicKey string
	// failCode/failMsg/failDetail - 非空时返回业务失败
	failCode   string
	failMsg    string
	failDetail map[string]any
	// requests - 请求留痕（幂等键为 HTTP 头 X-Request-Id / gRPC metadata x-request-id）
	requests []themeOrderFakeRequest
	// bodies - 请求体留痕（按路径最近一次；rows 的页码统一以 {"page": N} 落痕）
	bodies map[string]map[string]any
	// delay - 响应前人为延迟（超时用例专用）
	delay time.Duration
}

// themeOrderFakeRequest - 单向请求留痕
type themeOrderFakeRequest struct {
	method    string
	path      string
	requestId string
}

// newThemeOrderFake - 新建假平台模型
func newThemeOrderFake(t *testing.T) *themeOrderFake {
	return &themeOrderFake{t: t, bodies: map[string]map[string]any{}}
}

// setClientPublicKey - 注入 SDK 客户端验签公钥
func (this *themeOrderFake) setClientPublicKey(publicKey string) {
	this.mu.Lock()
	defer this.mu.Unlock()
	this.clientPublicKey = publicKey
}

// publicKey - 读取验签公钥
func (this *themeOrderFake) publicKey() string {
	this.mu.Lock()
	defer this.mu.Unlock()
	return this.clientPublicKey
}

// record - 记录一次请求与请求体（body 键名统一 camelCase，双协议同形比对）
func (this *themeOrderFake) record(method, path, requestId string, body map[string]any) {
	this.mu.Lock()
	defer this.mu.Unlock()
	this.requests = append(this.requests, themeOrderFakeRequest{method: method, path: path, requestId: requestId})
	if body != nil {
		this.bodies[path] = body
	}
}

// lastRequest - 最近一次请求（无请求即测试失败）
func (this *themeOrderFake) lastRequest(t *testing.T) themeOrderFakeRequest {
	t.Helper()
	this.mu.Lock()
	defer this.mu.Unlock()
	if len(this.requests) == 0 {
		t.Fatalf("主题订单假平台未收到任何请求")
	}
	return this.requests[len(this.requests)-1]
}

// bodyOf - 指定路径最近一次请求体（无记录即测试失败）
func (this *themeOrderFake) bodyOf(t *testing.T, path string) map[string]any {
	t.Helper()
	this.mu.Lock()
	defer this.mu.Unlock()
	body, exists := this.bodies[path]
	if !exists {
		t.Fatalf("主题订单假平台未收到 %s 请求体", path)
	}
	return body
}

// requestsSnapshot - 请求留痕副本
func (this *themeOrderFake) requestsSnapshot() []themeOrderFakeRequest {
	this.mu.Lock()
	defer this.mu.Unlock()
	return append([]themeOrderFakeRequest(nil), this.requests...)
}

// setFailure - 设置业务失败态（后续请求按该业务码拒绝）
func (this *themeOrderFake) setFailure(code, message string, detail map[string]any) {
	this.mu.Lock()
	defer this.mu.Unlock()
	this.failCode, this.failMsg, this.failDetail = code, message, detail
}

// snapshotFailure - 读取当前失败态
func (this *themeOrderFake) snapshotFailure() (string, string, map[string]any) {
	this.mu.Lock()
	defer this.mu.Unlock()
	return this.failCode, this.failMsg, this.failDetail
}

// setDelay - 设置人为响应延迟（超时用例）
func (this *themeOrderFake) setDelay(delay time.Duration) {
	this.mu.Lock()
	defer this.mu.Unlock()
	this.delay = delay
}

// maybeDelay - 按 delay 设置人为延迟响应
func (this *themeOrderFake) maybeDelay() {
	this.mu.Lock()
	delay := this.delay
	this.mu.Unlock()
	if delay > 0 {
		time.Sleep(delay)
	}
}

// checkRequestIdMatch - 幂等键防呆镜像（与服务端 requireRequestIdMatch 同口径）：
// 非空幂等键必须等于请求体内的业务值；不一致即服务端视角的 INVALID_ARGUMENT，用例随之失败。
func (this *themeOrderFake) checkRequestIdMatch(requestId, expected, label string) {
	if requestId != expected {
		this.t.Errorf("幂等键防呆：%s %q 与预期 %q 不一致（服务端应拒 INVALID_ARGUMENT）", label, requestId, expected)
	}
}

// ============================= 假平台 HTTP 侧 =============================

// serveHTTP - 假平台 HTTP 适配：签名复核 → 幂等键防呆 → 失败态/成功态信封（{code,msg,data,detail}）
func (this *themeOrderFake) serveHTTP(writer http.ResponseWriter, request *http.Request) {
	body, _ := io.ReadAll(request.Body)
	if !this.verifyHTTP(request, body) {
		return
	}
	this.maybeDelay()
	requestId := request.Header.Get(apisRequestIDHeader)
	var decoded map[string]any
	if len(body) > 0 {
		_ = json.Unmarshal(body, &decoded)
	}
	text := func(key string) string { value, _ := decoded[key].(string); return value }
	switch request.URL.Path {
	case "/api/v1/theme-orders/create":
		this.record(request.Method, request.URL.Path, requestId, decoded)
		this.checkRequestIdMatch(requestId, text("requestId"), "下单幂等键")
		if code, message, detail := this.snapshotFailure(); code != "" {
			this.writeFailureEnvelope(writer, code, message, detail)
			return
		}
		this.writeSuccessEnvelope(writer, map[string]any{
			"orderNo": themeOrderCannedOrderNo, "amount": 99.0, "payUrl": themeOrderCannedPayUrl,
			"expiredAt": themeOrderCannedExpiredAt, "status": "pending",
			"pointsAmount": 0.0, "pointsUsed": 0.0, "cashAmount": 99.0,
		})
	case "/api/v1/theme-orders/query":
		this.record(request.Method, request.URL.Path, requestId, decoded)
		if code, message, detail := this.snapshotFailure(); code != "" {
			this.writeFailureEnvelope(writer, code, message, detail)
			return
		}
		this.writeSuccessEnvelope(writer, themeOrderCannedOrder("pending"))
	case "/api/v1/theme-orders/cancel":
		this.record(request.Method, request.URL.Path, requestId, decoded)
		this.checkRequestIdMatch(requestId, text("orderNo"), "取消幂等键")
		if code, message, detail := this.snapshotFailure(); code != "" {
			this.writeFailureEnvelope(writer, code, message, detail)
			return
		}
		this.writeSuccessEnvelope(writer, themeOrderCannedOrder("cancelled"))
	case "/api/v1/theme-orders/rows":
		page, _ := strconv.Atoi(request.URL.Query().Get("page"))
		this.record(request.Method, request.URL.Path, requestId, map[string]any{"page": page})
		if code, message, detail := this.snapshotFailure(); code != "" {
			this.writeFailureEnvelope(writer, code, message, detail)
			return
		}
		this.writeSuccessEnvelope(writer, map[string]any{
			"records": []map[string]any{themeOrderCannedOrder("paid")}, "count": 1, "page": page,
		})
	default:
		writer.WriteHeader(http.StatusNotFound)
	}
}

// writeSuccessEnvelope - 成功信封 {code:0,msg:"ok",data:…}（与平台主题运行面同形）
func (this *themeOrderFake) writeSuccessEnvelope(writer http.ResponseWriter, data map[string]any) {
	raw, err := json.Marshal(map[string]any{"code": 0, "msg": "ok", "data": data})
	if err != nil {
		writer.WriteHeader(http.StatusInternalServerError)
		return
	}
	writer.Header().Set("Content-Type", "application/json")
	_, _ = writer.Write(raw)
}

// writeFailureEnvelope - 失败信封 {code:"业务码",msg,detail} + 业务码对应的 HTTP 状态码
func (this *themeOrderFake) writeFailureEnvelope(writer http.ResponseWriter, code, message string, detail map[string]any) {
	payload := map[string]any{"code": code, "msg": message}
	if len(detail) > 0 {
		payload["detail"] = detail
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		writer.WriteHeader(http.StatusInternalServerError)
		return
	}
	writer.Header().Set("Content-Type", "application/json")
	writer.WriteHeader(apis.HTTPStatusByCode(code))
	_, _ = writer.Write(raw)
}

// verifyHTTP - 请求签名复核（契约 §2.4 canonical：METHOD\nuri\nts\nnonce\nsha256hex(body)）。
// X-Request-Id 不在 canonical 内：带幂等键不影响验签，签名通过即证明幂等键未被塞进签名内容。
func (this *themeOrderFake) verifyHTTP(request *http.Request, body []byte) bool {
	publicKey := this.publicKey()
	if publicKey == "" {
		return true
	}
	content := LicenceProtocol.HTTPContent(request.Method, request.URL.RequestURI(),
		request.Header.Get("X-License-Timestamp"), request.Header.Get("X-License-Nonce"), body)
	if !LicenceProtocol.Licence.VerifyRaw(content, request.Header.Get("X-License-Sign"), publicKey) {
		this.t.Errorf("主题订单假平台验签失败：%s %s", request.Method, request.URL.RequestURI())
		request.Close = true
		return false
	}
	return true
}

// ============================= 假平台 gRPC 侧 =============================

// themeOrderFakeGRPCServer - 假平台 gRPC 适配：ThemeRuntimeService 单服务注册，与 HTTP 侧同一罐头模型。
type themeOrderFakeGRPCServer struct {
	licencev1.UnimplementedThemeRuntimeServiceServer
	t    *testing.T
	fake *themeOrderFake
}

// check - 签名 metadata 齐备 + 请求签名复核 + 读取幂等键（取自 metadata x-request-id）。
// canonical 复核用生成代码 FullMethodName 常量原值（含前导 /），幂等键不在其中。
func (this *themeOrderFakeGRPCServer) check(ctx context.Context, fullMethod string, request proto.Message) string {
	this.t.Helper()
	md, _ := metadata.FromIncomingContext(ctx)
	for _, key := range []string{
		LicenceProtocol.MetadataToken, LicenceProtocol.MetadataTimestamp, LicenceProtocol.MetadataNonce,
		LicenceProtocol.MetadataSignature, LicenceProtocol.MetadataSignVersion,
	} {
		if len(md.Get(key)) == 0 {
			this.t.Errorf("gRPC 请求缺少签名 metadata %s", key)
		}
	}
	requestId := metadataFirst(md, LicenceProtocol.MetadataRequestID)
	this.fake.maybeDelay()
	if publicKey := this.fake.publicKey(); publicKey != "" {
		content, err := LicenceProtocol.GRPCContent(fullMethod, metadataFirst(md, LicenceProtocol.MetadataTimestamp), metadataFirst(md, LicenceProtocol.MetadataNonce), request)
		if err != nil {
			this.t.Errorf("gRPC 签名原文构造失败：%v", err)
		} else if !LicenceProtocol.Licence.VerifyRaw(content, metadataFirst(md, LicenceProtocol.MetadataSignature), publicKey) {
			this.t.Errorf("gRPC 请求验签失败（%s）", fullMethod)
		}
	}
	return requestId
}

// failure - 当前失败态 → gRPC status（恒挂 errdetails.ErrorInfo，Reason 逐字等于业务码）
func (this *themeOrderFakeGRPCServer) failure() error {
	code, message, detail := this.fake.snapshotFailure()
	if code == "" {
		return nil
	}
	st := status.New(apisCannedGRPCCode(code), message)
	var flattened map[string]string
	if len(detail) > 0 {
		flattened = make(map[string]string, len(detail))
		for key, value := range detail {
			flattened[key] = value.(string)
		}
	}
	detailed, err := st.WithDetails(&errdetails.ErrorInfo{Reason: code, Metadata: flattened})
	if err != nil {
		return st.Err()
	}
	return detailed.Err()
}

// OrderCreate - 主题下单：幂等键防呆（x-request-id = 请求体 request_id）
func (this *themeOrderFakeGRPCServer) OrderCreate(ctx context.Context, request *licencev1.ThemeOrderCreateRequest) (*licencev1.ThemeOrderCreateResponse, error) {
	requestId := this.check(ctx, licencev1.ThemeRuntimeService_OrderCreate_FullMethodName, request)
	this.fake.record(http.MethodPost, "/api/v1/theme-orders/create", requestId, map[string]any{
		"code": request.GetCode(), "requestId": request.GetRequestId(), "usePoints": request.GetUsePoints(),
	})
	this.fake.checkRequestIdMatch(requestId, request.GetRequestId(), "下单幂等键")
	if err := this.failure(); err != nil {
		return nil, err
	}
	return &licencev1.ThemeOrderCreateResponse{
		OrderNo: themeOrderCannedOrderNo, Amount: 99, PayUrl: themeOrderCannedPayUrl,
		ExpiredAt: themeOrderCannedExpiredAt, Status: "pending",
		PointsAmount: 0, PointsUsed: 0, CashAmount: 99,
	}, nil
}

// OrderQuery - 查单
func (this *themeOrderFakeGRPCServer) OrderQuery(ctx context.Context, request *licencev1.ThemeOrderQueryRequest) (*licencev1.ThemeOrderResponse, error) {
	requestId := this.check(ctx, licencev1.ThemeRuntimeService_OrderQuery_FullMethodName, request)
	this.fake.record(http.MethodPost, "/api/v1/theme-orders/query", requestId, map[string]any{"orderNo": request.GetOrderNo()})
	if err := this.failure(); err != nil {
		return nil, err
	}
	return &licencev1.ThemeOrderResponse{Order: themeOrderCannedProtoOrder("pending")}, nil
}

// OrderCancel - 取消订单：幂等键 = 订单号
func (this *themeOrderFakeGRPCServer) OrderCancel(ctx context.Context, request *licencev1.ThemeOrderCancelRequest) (*licencev1.ThemeOrderResponse, error) {
	requestId := this.check(ctx, licencev1.ThemeRuntimeService_OrderCancel_FullMethodName, request)
	this.fake.record(http.MethodPost, "/api/v1/theme-orders/cancel", requestId, map[string]any{"orderNo": request.GetOrderNo()})
	this.fake.checkRequestIdMatch(requestId, request.GetOrderNo(), "取消幂等键")
	if err := this.failure(); err != nil {
		return nil, err
	}
	return &licencev1.ThemeOrderResponse{Order: themeOrderCannedProtoOrder("cancelled")}, nil
}

// OrderRows - 订单分页：页码留痕并回显
func (this *themeOrderFakeGRPCServer) OrderRows(ctx context.Context, request *licencev1.ThemeOrderRowsRequest) (*licencev1.ThemeOrderRowsResponse, error) {
	requestId := this.check(ctx, licencev1.ThemeRuntimeService_OrderRows_FullMethodName, request)
	this.fake.record(http.MethodGet, "/api/v1/theme-orders/rows", requestId, map[string]any{"page": request.GetPage()})
	if err := this.failure(); err != nil {
		return nil, err
	}
	return &licencev1.ThemeOrderRowsResponse{
		Records: []*licencev1.ThemeOrderItem{themeOrderCannedProtoOrder("paid")}, Count: 1, Page: request.GetPage(),
	}, nil
}

// ============================= 双协议客户端装配与用例驱动 =============================

// newThemeOrderHTTPClient - HTTP 侧客户端：httptest 假平台（仅本机回环，禁止联网测试）
func newThemeOrderHTTPClient(t *testing.T, fake *themeOrderFake) (*Client, *httptest.Server) {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(fake.serveHTTP))
	t.Cleanup(server.Close)
	client, err := New(Options{
		ServerURL: server.URL, LicenseNo: "LIC-2026-000123", Salt: "theme-order-test-salt",
		PublicKeys: map[string]string{"license-key-2026-01": "unused-in-theme-order-test"},
		StorageDir: t.TempDir(), Fingerprint: "theme-order-test-fingerprint", HTTPTimeout: 2 * time.Second,
	})
	if err != nil {
		t.Fatalf("New 失败: %v", err)
	}
	t.Cleanup(func() { _ = client.Close() })
	fake.setClientPublicKey(activateApisClient(t, client))
	return client, server
}

// newThemeOrderGRPCClient - gRPC 侧客户端：bufconn 假服务端（进程内，禁止联网测试）
func newThemeOrderGRPCClient(t *testing.T, fake *themeOrderFake) (*Client, *grpc.ClientConn) {
	t.Helper()
	listener := bufconn.Listen(1 << 20)
	server := grpc.NewServer()
	licencev1.RegisterThemeRuntimeServiceServer(server, &themeOrderFakeGRPCServer{t: t, fake: fake})
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(server.Stop)
	conn, err := grpc.NewClient("passthrough:///bufnet", grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) { return listener.Dial() }))
	if err != nil {
		t.Fatalf("bufconn 建连失败: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	client := &Client{options: Options{HTTPTimeout: 2 * time.Second}}
	fake.setClientPublicKey(activateApisClient(t, client))
	client.transport = &grpcRuntimeTransport{client: client, conn: conn}
	return client, conn
}

// runThemeOrderDual - 双协议同组用例：同一断言函数分别以 HTTP（httptest）与 gRPC（bufconn）客户端执行
func runThemeOrderDual(t *testing.T, run func(t *testing.T, fake *themeOrderFake, client *Client)) {
	t.Helper()
	t.Run("http", func(t *testing.T) {
		fake := newThemeOrderFake(t)
		client, _ := newThemeOrderHTTPClient(t, fake)
		run(t, fake, client)
	})
	t.Run("grpc", func(t *testing.T) {
		fake := newThemeOrderFake(t)
		client, _ := newThemeOrderGRPCClient(t, fake)
		run(t, fake, client)
	})
}

// ============================= 用例 =============================

// TestThemeOrderDualCreate - 双协议下单：显式幂等键 → X-Request-Id 与请求体 requestId 同值；
// 缺省自动生成 req_ 前缀键并在结果中回显；金额/收银台链接/过期时间/状态解析一致
func TestThemeOrderDualCreate(t *testing.T) {

	runThemeOrderDual(t, func(t *testing.T, fake *themeOrderFake, client *Client) {
		result, err := client.ThemeOrderCreate(t.Context(), ThemeOrderCreateInput{
			Code: "aurora", RequestId: "req-theme-1", UsePoints: true,
		})
		if err != nil {
			t.Fatalf("ThemeOrderCreate 失败: %v", err)
		}
		if result.OrderNo != themeOrderCannedOrderNo || result.Amount != 99 ||
			result.PayUrl != themeOrderCannedPayUrl || result.ExpiredAt != themeOrderCannedExpiredAt ||
			result.Status != ThemeOrderStatusPending {
			t.Fatalf("下单回执不符：%+v", result)
		}
		if result.RequestId != "req-theme-1" {
			t.Fatalf("显式幂等键应原样回显：%+v", result)
		}
		if request := fake.lastRequest(t); request.requestId != "req-theme-1" {
			t.Fatalf("下单幂等键未透传：%+v", request)
		}
		if body := fake.bodyOf(t, "/api/v1/theme-orders/create"); body["code"] != "aurora" ||
			body["requestId"] != "req-theme-1" || body["usePoints"] != true {
			t.Fatalf("下单请求体不符：%+v", body)
		}

		auto, err := client.ThemeOrderCreate(t.Context(), ThemeOrderCreateInput{Code: "aurora"})
		if err != nil {
			t.Fatalf("缺省幂等键 ThemeOrderCreate 失败: %v", err)
		}
		if !strings.HasPrefix(auto.RequestId, "req_") {
			t.Fatalf("缺省幂等键应自动生成 req_ 前缀键：%+v", auto)
		}
		if request := fake.lastRequest(t); request.requestId != auto.RequestId {
			t.Fatalf("自动幂等键应同步透传：%+v ≠ %+v", request, auto)
		}
	})
}

// TestThemeOrderDualQuery - 双协议查单：订单八字段解析一致；只读调用不带幂等键
func TestThemeOrderDualQuery(t *testing.T) {

	runThemeOrderDual(t, func(t *testing.T, fake *themeOrderFake, client *Client) {
		order, err := client.ThemeOrderQuery(t.Context(), themeOrderCannedOrderNo)
		if err != nil {
			t.Fatalf("ThemeOrderQuery 失败: %v", err)
		}
		if order.OrderNo != themeOrderCannedOrderNo || order.ThemeCode != "aurora" ||
			order.ThemeName != "极光" || order.Amount != 99 ||
			order.Status != ThemeOrderStatusPending || order.PayUrl != themeOrderCannedPayUrl ||
			order.PaidAt != 0 || order.CreateAt != themeOrderCannedCreateAt {
			t.Fatalf("订单解析不符：%+v", order)
		}
		if request := fake.lastRequest(t); request.requestId != "" {
			t.Fatalf("查单为只读调用，不应下发幂等键：%+v", request)
		}
		if body := fake.bodyOf(t, "/api/v1/theme-orders/query"); body["orderNo"] != themeOrderCannedOrderNo {
			t.Fatalf("查单请求体不符：%+v", body)
		}
	})
}

// TestThemeOrderDualCancel - 双协议取消：返回已取消订单快照（收银台链接清空）；幂等键 = 订单号
func TestThemeOrderDualCancel(t *testing.T) {

	runThemeOrderDual(t, func(t *testing.T, fake *themeOrderFake, client *Client) {
		order, err := client.ThemeOrderCancel(t.Context(), themeOrderCannedOrderNo)
		if err != nil {
			t.Fatalf("ThemeOrderCancel 失败: %v", err)
		}
		if order.OrderNo != themeOrderCannedOrderNo || order.Status != ThemeOrderStatusCancelled || order.PayUrl != "" {
			t.Fatalf("取消回执不符：%+v", order)
		}
		if request := fake.lastRequest(t); request.requestId != themeOrderCannedOrderNo {
			t.Fatalf("取消幂等键应为订单号：%+v", request)
		}
		if body := fake.bodyOf(t, "/api/v1/theme-orders/cancel"); body["orderNo"] != themeOrderCannedOrderNo {
			t.Fatalf("取消请求体不符：%+v", body)
		}
	})
}

// TestThemeOrderDualRows - 双协议订单分页：页码上送（HTTP query / gRPC 字段）并回显，
// 记录逐字段解析一致；只读调用不带幂等键
func TestThemeOrderDualRows(t *testing.T) {

	runThemeOrderDual(t, func(t *testing.T, fake *themeOrderFake, client *Client) {
		rows, err := client.ThemeOrderRows(t.Context(), 2)
		if err != nil {
			t.Fatalf("ThemeOrderRows 失败: %v", err)
		}
		if rows.Page != 2 || rows.Count != 1 || len(rows.Records) != 1 {
			t.Fatalf("订单分页不符：%+v", rows)
		}
		record := rows.Records[0]
		if record.OrderNo != themeOrderCannedOrderNo || record.Status != ThemeOrderStatusPaid {
			t.Fatalf("订单记录不符：%+v", record)
		}
		if request := fake.lastRequest(t); request.requestId != "" || request.method != http.MethodGet {
			t.Fatalf("订单分页为只读 GET，不应下发幂等键：%+v", request)
		}
		if body := fake.bodyOf(t, "/api/v1/theme-orders/rows"); !numEqual(body["page"], 2) {
			t.Fatalf("分页页码不符：%+v", body)
		}
	})
}

// TestThemeOrderDualBusinessError - 双协议业务失败等价：业务码 / 提示 / HTTP 等价状态码 / 明细
// 在 HTTP 与 gRPC 下逐项一致（gRPC 侧经 errdetails.ErrorInfo.Reason 还原）
func TestThemeOrderDualBusinessError(t *testing.T) {

	cases := []struct {
		name   string
		code   string
		detail map[string]any
	}{
		{"参数错误", apis.ErrorCodeInvalidArgument, nil},
		{"模糊404认证失败", apis.ErrorCodeNotFound, nil},
		{"取消非待支付订单", apis.ErrorCodeInvalidState, nil},
		{"速率超限", apis.ErrorCodeRateLimited, map[string]any{"retryAfterMs": "2000"}},
	}
	runThemeOrderDual(t, func(t *testing.T, fake *themeOrderFake, client *Client) {
		for _, item := range cases {
			t.Run(item.name, func(t *testing.T) {
				message := "主题订单拒绝：" + item.code
				fake.setFailure(item.code, message, item.detail)
				_, err := client.ThemeOrderCancel(t.Context(), themeOrderCannedOrderNo)
				var apiErr *apis.Error
				if !errors.As(err, &apiErr) {
					t.Fatalf("业务失败应归一为 *apis.Error：%v", err)
				}
				if apiErr.Code != item.code || apiErr.Message != message {
					t.Fatalf("业务码/提示不符：%+v（期望 %s / %s）", apiErr, item.code, message)
				}
				if apiErr.HTTPStatus != apis.HTTPStatusByCode(item.code) {
					t.Fatalf("HTTP 等价状态码不符：%d（期望 %d）", apiErr.HTTPStatus, apis.HTTPStatusByCode(item.code))
				}
				for key, want := range item.detail {
					if got := apiErr.Detail[key]; got != want && got != nil && toString(got) != want {
						t.Fatalf("明细 %s 不符：%v ≠ %v", key, got, want)
					}
				}
				fake.setFailure("", "", nil)
			})
		}
	})
}

// TestThemeOrderDualGateNotActivated - 未激活闸门：无 token 或非放行状态在双协议下都本地闸住，
// 假平台收不到任何请求（服务端凭证校验仍是最终边界）
func TestThemeOrderDualGateNotActivated(t *testing.T) {

	runThemeOrderDual(t, func(t *testing.T, fake *themeOrderFake, client *Client) {
		client.mu.Lock()
		client.state.ActivationToken = ""
		client.mu.Unlock()
		if _, err := client.ThemeOrderCreate(t.Context(), ThemeOrderCreateInput{Code: "aurora"}); !errors.Is(err, ErrThemeNotActivated) {
			t.Fatalf("无 token 应返回 ErrThemeNotActivated，实际 %v", err)
		}
		for _, status := range []string{
			LicenceProtocol.StatusExpired, LicenceProtocol.StatusRevoked,
			LicenceProtocol.StatusSuspended, LicenceProtocol.StatusSeatReleased,
		} {
			client.mu.Lock()
			client.state.ActivationToken = "token"
			client.state.Status = status
			client.mu.Unlock()
			if _, err := client.ThemeOrderCreate(t.Context(), ThemeOrderCreateInput{Code: "aurora"}); !errors.Is(err, ErrThemeNotActivated) {
				t.Fatalf("状态 %s 应返回 ErrThemeNotActivated，实际 %v", status, err)
			}
		}
		if requests := fake.requestsSnapshot(); len(requests) != 0 {
			t.Fatalf("未激活闸门不得发出任何请求，实际 %d 次", len(requests))
		}
	})
}

// TestThemeOrderDualValidation - 入参本地校验：非法入参直接返回错误且不发出任何请求（双协议一致）
func TestThemeOrderDualValidation(t *testing.T) {

	runThemeOrderDual(t, func(t *testing.T, fake *themeOrderFake, client *Client) {
		if _, err := client.ThemeOrderCreate(t.Context(), ThemeOrderCreateInput{}); err == nil {
			t.Fatalf("空主题键应本地报错")
		}
		if _, err := client.ThemeOrderQuery(t.Context(), "  "); err == nil {
			t.Fatalf("空订单号查单应本地报错")
		}
		if _, err := client.ThemeOrderCancel(t.Context(), ""); err == nil {
			t.Fatalf("空订单号取消应本地报错")
		}
		if _, err := client.ThemeOrderRows(t.Context(), 0); err == nil {
			t.Fatalf("页码 0 应本地报错")
		}
		if requests := fake.requestsSnapshot(); len(requests) != 0 {
			t.Fatalf("本地校验失败不得发出任何请求，实际 %d 次", len(requests))
		}
	})
}

// TestThemeOrderDualContextCancellation - 调用方取消上下文：双协议都返回可
// errors.Is(context.Canceled) 的错误且都不是业务错误（客户端取消不是服务端拒绝）
func TestThemeOrderDualContextCancellation(t *testing.T) {

	runThemeOrderDual(t, func(t *testing.T, fake *themeOrderFake, client *Client) {
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		_, err := client.ThemeOrderQuery(ctx, themeOrderCannedOrderNo)
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("取消上下文应返回 context.Canceled，实际 %v", err)
		}
		var apiErr *apis.Error
		if errors.As(err, &apiErr) {
			t.Fatalf("客户端取消不得伪装成业务码：%+v", apiErr)
		}
	})
}

// TestThemeOrderDualTimeout - 调用方 deadline 到期：双协议都返回可
// errors.Is(context.DeadlineExceeded) 的错误且都不是业务错误
func TestThemeOrderDualTimeout(t *testing.T) {

	runThemeOrderDual(t, func(t *testing.T, fake *themeOrderFake, client *Client) {
		fake.setDelay(600 * time.Millisecond)
		ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
		defer cancel()
		_, err := client.ThemeOrderQuery(ctx, themeOrderCannedOrderNo)
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("超时应返回 context.DeadlineExceeded，实际 %v", err)
		}
		var apiErr *apis.Error
		if errors.As(err, &apiErr) {
			t.Fatalf("超时不得伪装成业务码：%+v", apiErr)
		}
	})
}

// TestThemeOrderNetworkError - 网络故障：假平台不可达时双协议都返回传输错误（非业务错误、非闸门错误）
func TestThemeOrderNetworkError(t *testing.T) {

	assertTransportError := func(t *testing.T, err error) {
		t.Helper()
		if err == nil {
			t.Fatalf("平台不可达应返回错误")
		}
		var apiErr *apis.Error
		if errors.As(err, &apiErr) {
			t.Fatalf("网络故障不得伪装成业务码：%+v", apiErr)
		}
		if errors.Is(err, ErrThemeNotActivated) {
			t.Fatalf("网络故障不得误报未激活闸门：%v", err)
		}
	}

	t.Run("http", func(t *testing.T) {
		fake := newThemeOrderFake(t)
		client, server := newThemeOrderHTTPClient(t, fake)
		server.Close() // 立即关停，后续请求连接被拒
		_, err := client.ThemeOrderQuery(t.Context(), themeOrderCannedOrderNo)
		assertTransportError(t, err)
	})
	t.Run("grpc", func(t *testing.T) {
		fake := newThemeOrderFake(t)
		client, conn := newThemeOrderGRPCClient(t, fake)
		_ = conn.Close() // 关闭底层连接，后续 RPC 直接失败
		_, err := client.ThemeOrderQuery(t.Context(), themeOrderCannedOrderNo)
		assertTransportError(t, err)
	})
}
