package runtime

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"strings"
	"time"

	LicenceProtocol "github.com/inis-io/aide/licence/protocol"
)

// runtimeTransport - 运行面底层传输抽象。
type runtimeTransport interface {
	RoundTrip(ctx context.Context, method, requestURI string, body []byte, withSign bool) (int, []byte, error)
	// SubscribeEvents - 一轮事件拉取（HTTP 长轮询单次 POST 解码批次；gRPC 服务端流 Recv 到 EOF 收集成 slice）。
	SubscribeEvents(ctx context.Context, licenseNo string, sinceEventId int64, hold time.Duration) (subscribeResult, error)
	// PullCommands - 一轮指令领取（HTTP/gRPC 均为一元长轮询：hold 收敛到 30s 上限，
	// 请求超时恒大于 hold）。
	PullCommands(ctx context.Context, licenseNo string, hold time.Duration) (commandPullResult, error)
	// ReportCommand - 指令执行回执（普通一元请求，不回写授权刷新循环的退避状态）。
	ReportCommand(ctx context.Context, licenseNo string, commandNo string, result string, outputJSON string) (commandReportResult, error)
	// UploadSuggestionImage - 建议图片上传（HTTP multipart / gRPC client-streaming；
	// 返回与其它运行面同形的 {code,msg,data} 信封原文与服务端等价 HTTP 状态码）。
	UploadSuggestionImage(ctx context.Context, meta suggestionImageMeta, reader io.Reader, requestId string) (int, []byte, error)
	Close() error
}

// SubscribedEvent - 单条订阅事件。
type SubscribedEvent struct {
	// EventId - 平台事件水位（callback_events.id），成功分发后推进
	EventId int64 `json:"eventId"`
	// Envelope - 平台现场重签的 CallbackEnvelope JSON 原文，客户端基于其中 payload 原文验签
	Envelope json.RawMessage `json:"envelope"`
}

// subscribeResult - 一轮事件订阅结果（HTTP 侧 status 来自响应体；gRPC 侧流正常结束即放行态）。
type subscribeResult struct {
	Status     string
	ServerTime int64
	Events     []SubscribedEvent
	Message    string
}

// suggestionImageMeta - 建议图片上传元数据（HTTP 表单字段 / gRPC 首帧共用）。
type suggestionImageMeta struct {
	Name      string
	Size      int64
	AuthorKey string
	Nickname  string
}

func newRuntimeTransport(client *Client) (runtimeTransport, error) {
	switch client.options.Transport {
	case "", TransportHTTP:
		client.options.Transport = TransportHTTP
		return newHTTPRuntimeTransport(client), nil
	case TransportGRPC:
		return newGRPCRuntimeTransport(client)
	default:
		return nil, errors.New("不支持的运行面传输协议：" + string(client.options.Transport))
	}
}

// ============================= HTTP 传输实现 =============================

// ErrPlatformUnavailable - 授权平台暂不可用：网关/代理返回非 JSON 响应（HTML 错误页、SPA 兜底页），
// 通常意味着平台进程不在或正在重启。属可恢复故障，调用方按既有退避/自愈策略重试。
var ErrPlatformUnavailable = errors.New("licence: 授权平台暂不可用（网关返回非 JSON 响应），请稍后重试")

// ensureJSONResponse - 运行面 HTTP 响应须为 JSON 信封：HTML 错误页归一化为 ErrPlatformUnavailable，
// 避免把 "invalid character '<'" 一类解析错误原文透传给业务方与终端用户。
func ensureJSONResponse(raw []byte) error {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || (trimmed[0] != '{' && trimmed[0] != '[') {
		return ErrPlatformUnavailable
	}
	return nil
}

// httpRuntimeTransport - HTTP JSON 运行面传输。
type httpRuntimeTransport struct {
	client *Client
	http   *http.Client
}

func newHTTPRuntimeTransport(client *Client) *httpRuntimeTransport {
	return &httpRuntimeTransport{client: client, http: &http.Client{Timeout: client.options.HTTPTimeout}}
}

func (this *httpRuntimeTransport) RoundTrip(ctx context.Context, method, requestURI string, body []byte, withSign bool) (int, []byte, error) {
	addr := strings.TrimRight(this.client.options.ServerURL, "/") + requestURI
	request, err := http.NewRequestWithContext(ctx, method, addr, bytes.NewReader(body))
	if err != nil {
		return 0, nil, err
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set(LicenceProtocol.MetadataCapabilities, LicenceProtocol.CapabilityPlanClockV1)
	if withSign {
		headers, signErr := this.client.signHeaders(method, requestURI, body)
		if signErr != nil {
			return 0, nil, signErr
		}
		for key, value := range headers {
			request.Header.Set(key, value)
		}
	}
	// 调用级幂等键（apis typed 方法经 context 注入）：与签名头族同批设置在头部，
	// 但不参与签名 canonical（04 §2.2：X-Request-Id 不进 canonical）
	if requestID := apisRequestID(ctx); requestID != "" {
		request.Header.Set(apisRequestIDHeader, requestID)
	}
	response, err := this.http.Do(request)
	if err != nil {
		return 0, nil, err
	}
	defer func() { _ = response.Body.Close() }()
	raw, err := io.ReadAll(response.Body)
	if err != nil {
		return response.StatusCode, raw, err
	}
	// 404 保持既有「凭证/路由模糊」语义（空 body 也归一为无效凭证，见 404 用例）；
	// 其余非 JSON 响应（网关 HTML 错误页/SPA 兜底）归一化为平台暂不可用，按可恢复故障重试
	if response.StatusCode == http.StatusNotFound {
		return response.StatusCode, raw, nil
	}
	return response.StatusCode, raw, ensureJSONResponse(raw)
}

// UploadSuggestionImage - 建议图片上传 HTTP multipart 实现：
// 请求原文（整个 multipart body）参与签名 canonical（与 JSON 端点同一 HTTPContent 口径）。
func (this *httpRuntimeTransport) UploadSuggestionImage(ctx context.Context, meta suggestionImageMeta, reader io.Reader, requestId string) (int, []byte, error) {
	const requestURI = "/api/v1/suggestions/uploads"
	var buffer bytes.Buffer
	writer := multipart.NewWriter(&buffer)
	_ = writer.WriteField("name", meta.Name)
	_ = writer.WriteField("authorKey", meta.AuthorKey)
	_ = writer.WriteField("nickname", meta.Nickname)
	fileName := strings.TrimSpace(meta.Name)
	if fileName == "" {
		fileName = "image"
	}
	part, err := writer.CreateFormFile("file", fileName)
	if err != nil {
		return 0, nil, err
	}
	if _, err := io.Copy(part, reader); err != nil {
		return 0, nil, err
	}
	if err := writer.Close(); err != nil {
		return 0, nil, err
	}
	body := buffer.Bytes()
	addr := strings.TrimRight(this.client.options.ServerURL, "/") + requestURI
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, addr, bytes.NewReader(body))
	if err != nil {
		return 0, nil, err
	}
	request.Header.Set("Content-Type", writer.FormDataContentType())
	request.Header.Set(LicenceProtocol.MetadataCapabilities, LicenceProtocol.CapabilityPlanClockV1)
	headers, signErr := this.client.signHeaders(http.MethodPost, requestURI, body)
	if signErr != nil {
		return 0, nil, signErr
	}
	for key, value := range headers {
		request.Header.Set(key, value)
	}
	if requestId != "" {
		request.Header.Set(apisRequestIDHeader, requestId)
	}
	response, err := this.http.Do(request)
	if err != nil {
		return 0, nil, err
	}
	defer func() { _ = response.Body.Close() }()
	raw, err := io.ReadAll(response.Body)
	if err != nil {
		return 0, nil, err
	}
	return response.StatusCode, raw, ensureJSONResponse(raw)
}

// SubscribeEvents - 事件订阅 HTTP 长轮询实现。
// hold 上界收敛到专用长轮询客户端超时 −5s，避免被默认短超时掐断。
func (this *httpRuntimeTransport) SubscribeEvents(ctx context.Context, licenseNo string, sinceEventId int64, hold time.Duration) (subscribeResult, error) {
	timeout := this.client.options.HTTPTimeout + 30*time.Second
	maxHold := timeout - 5*time.Second
	if maxHold <= 0 {
		maxHold = time.Second
	}
	if hold <= 0 {
		hold = 15 * time.Second
	}
	if hold > maxHold {
		hold = maxHold
	}
	// 服务端对 timeout_ms 有 30000ms 硬上限，显式收敛（当前 hold 默认 15s 不触顶，防御未来可配置化）
	if hold > 30*time.Second {
		hold = 30 * time.Second
	}
	body, err := json.Marshal(map[string]any{
		"licenseNo": licenseNo, "sinceEventId": sinceEventId, "timeoutMs": hold.Milliseconds(),
	})
	if err != nil {
		return subscribeResult{}, err
	}
	const uri = "/api/v1/events/subscribe"
	addr := strings.TrimRight(this.client.options.ServerURL, "/") + uri
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, addr, bytes.NewReader(body))
	if err != nil {
		return subscribeResult{}, err
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set(LicenceProtocol.MetadataCapabilities, LicenceProtocol.CapabilityPlanClockV1)
	headers, signErr := this.client.signHeaders(http.MethodPost, uri, body)
	if signErr != nil {
		return subscribeResult{}, signErr
	}
	for key, value := range headers {
		request.Header.Set(key, value)
	}
	// 长轮询专用客户端：单次请求超时 = HTTPTimeout + 30s，hold 上界已收敛到其 −5s
	client := &http.Client{Timeout: timeout}
	defer client.CloseIdleConnections()
	response, err := client.Do(request)
	if err != nil {
		return subscribeResult{}, err
	}
	defer func() { _ = response.Body.Close() }()
	raw, err := io.ReadAll(response.Body)
	if err != nil {
		return subscribeResult{}, err
	}
	if response.StatusCode == http.StatusNotFound {
		return subscribeResult{}, errors.New("许可证或项目信息无效")
	}
	if err = ensureJSONResponse(raw); err != nil {
		return subscribeResult{}, err
	}
	var result struct {
		Status     string            `json:"status"`
		ServerTime int64             `json:"serverTime"`
		Events     []SubscribedEvent `json:"events"`
		Message    string            `json:"message"`
	}
	if err = json.Unmarshal(raw, &result); err != nil {
		return subscribeResult{}, err
	}
	return subscribeResult{
		Status: result.Status, ServerTime: result.ServerTime, Message: result.Message, Events: result.Events,
	}, nil
}

func (this *httpRuntimeTransport) Close() error {
	this.http.CloseIdleConnections()
	return nil
}

// PullCommands - 指令领取 HTTP 长轮询实现。
// hold 上界收敛到专用长轮询客户端超时 −5s 与服务端硬上限 30s（与 SubscribeEvents 同口径），
// 保证单次请求超时恒大于 hold。
func (this *httpRuntimeTransport) PullCommands(ctx context.Context, licenseNo string, hold time.Duration) (commandPullResult, error) {

	timeout := this.client.options.HTTPTimeout + 30*time.Second
	maxHold := timeout - 5*time.Second
	if maxHold <= 0 {
		maxHold = time.Second
	}
	if hold <= 0 {
		hold = commandDefaultHold
	}
	if hold > maxHold {
		hold = maxHold
	}
	if hold > commandMaxHold {
		hold = commandMaxHold
	}
	version, siteDomain, integrity := this.client.pullTelemetry()
	body, err := json.Marshal(map[string]any{
		"licenseNo": licenseNo, "timeoutMs": hold.Milliseconds(),
		"version": version, "siteDomain": siteDomain, "integrity": integrity,
	})
	if err != nil {
		return commandPullResult{}, err
	}
	const uri = "/api/v1/commands/pull"
	addr := strings.TrimRight(this.client.options.ServerURL, "/") + uri
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, addr, bytes.NewReader(body))
	if err != nil {
		return commandPullResult{}, err
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set(LicenceProtocol.MetadataCapabilities, LicenceProtocol.CapabilityPlanClockV1)
	headers, signErr := this.client.signHeaders(http.MethodPost, uri, body)
	if signErr != nil {
		return commandPullResult{}, signErr
	}
	for key, value := range headers {
		request.Header.Set(key, value)
	}
	// 长轮询专用客户端：单次请求超时 = HTTPTimeout + 30s，hold 上界已收敛到其 −5s
	client := &http.Client{Timeout: timeout}
	defer client.CloseIdleConnections()
	response, err := client.Do(request)
	if err != nil {
		return commandPullResult{}, err
	}
	defer func() { _ = response.Body.Close() }()
	raw, err := io.ReadAll(response.Body)
	if err != nil {
		return commandPullResult{}, err
	}
	if response.StatusCode == http.StatusNotFound {
		return commandPullResult{}, ErrNotFound
	}
	if err = ensureJSONResponse(raw); err != nil {
		return commandPullResult{}, err
	}
	var result struct {
		Status     string        `json:"status"`
		ServerTime int64         `json:"serverTime"`
		Commands   []CommandTask `json:"commands"`
		Message    string        `json:"message"`
	}
	if err = json.Unmarshal(raw, &result); err != nil {
		return commandPullResult{}, err
	}
	return commandPullResult{
		Status: result.Status, ServerTime: result.ServerTime, Message: result.Message, Commands: result.Commands,
	}, nil
}

// ReportCommand - 指令回执 HTTP 实现（普通一元请求，走默认超时客户端）。
func (this *httpRuntimeTransport) ReportCommand(ctx context.Context, licenseNo string, commandNo string, result string, outputJSON string) (commandReportResult, error) {

	body, err := json.Marshal(map[string]any{
		"licenseNo": licenseNo, "commandNo": commandNo, "result": result,
		"outputJson": outputJSON, "clientTime": time.Now().UnixMilli(),
	})
	if err != nil {
		return commandReportResult{}, err
	}
	const uri = "/api/v1/commands/report"
	addr := strings.TrimRight(this.client.options.ServerURL, "/") + uri
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, addr, bytes.NewReader(body))
	if err != nil {
		return commandReportResult{}, err
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set(LicenceProtocol.MetadataCapabilities, LicenceProtocol.CapabilityPlanClockV1)
	headers, signErr := this.client.signHeaders(http.MethodPost, uri, body)
	if signErr != nil {
		return commandReportResult{}, signErr
	}
	for key, value := range headers {
		request.Header.Set(key, value)
	}
	response, err := this.http.Do(request)
	if err != nil {
		return commandReportResult{}, err
	}
	defer func() { _ = response.Body.Close() }()
	raw, err := io.ReadAll(response.Body)
	if err != nil {
		return commandReportResult{}, err
	}
	if response.StatusCode == http.StatusNotFound {
		return commandReportResult{Status: LicenceProtocol.StatusNotFound}, nil
	}
	if err = ensureJSONResponse(raw); err != nil {
		return commandReportResult{}, err
	}
	var parsed struct {
		Status     string `json:"status"`
		ServerTime int64  `json:"serverTime"`
		Message    string `json:"message"`
	}
	if err = json.Unmarshal(raw, &parsed); err != nil {
		return commandReportResult{}, err
	}
	return commandReportResult{Status: parsed.Status, ServerTime: parsed.ServerTime, Message: parsed.Message}, nil
}

var _ runtimeTransport = (*httpRuntimeTransport)(nil)
