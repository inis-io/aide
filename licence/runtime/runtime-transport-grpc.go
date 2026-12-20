package runtime

import (
	"context"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/inis-io/aide/licence/apis"
	apisv1 "github.com/inis-io/aide/licence/proto/apis/v1"
	licencev1 "github.com/inis-io/aide/licence/proto/licence/v1"
	starv1 "github.com/inis-io/aide/licence/proto/star/v1"
	suggestionv1 "github.com/inis-io/aide/licence/proto/suggestion/v1"
	LicenceProtocol "github.com/inis-io/aide/licence/protocol"
	"github.com/spf13/cast"
	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/structpb"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

// grpcRuntimeTransport - gRPC 运行面传输。
type grpcRuntimeTransport struct {
	client          *Client
	conn            *grpc.ClientConn
	license         licencev1.LicenseRuntimeServiceClient
	update          licencev1.UpdateRuntimeServiceClient
	saas            licencev1.SaasRuntimeServiceClient
	platformConfig  licencev1.PlatformConfigRuntimeServiceClient
	event           licencev1.EventRuntimeServiceClient
	pushback        licencev1.ConfigPushbackRuntimeServiceClient
	plan            licencev1.PlanRuntimeServiceClient
	command         licencev1.CommandRuntimeServiceClient
	apis            apisv1.ApisRuntimeServiceClient
	starDirectory   starv1.StarDirectoryServiceClient
	starIndex       starv1.StarIndexServiceClient
	starBilling     starv1.StarBillingServiceClient
	starArbitration starv1.StarArbitrationServiceClient
	starContent     starv1.StarContentServiceClient
	suggestion      suggestionv1.SuggestionRuntimeServiceClient
	closeOnce       sync.Once
	closeErr        error
}

func newGRPCRuntimeTransport(client *Client) (*grpcRuntimeTransport, error) {
	conn, err := NewGRPCConn(client.options.ServerURL, client.options.GRPC, client.options.HTTPTimeout)
	if err != nil {
		return nil, err
	}
	return &grpcRuntimeTransport{
		client: client, conn: conn,
		license:         licencev1.NewLicenseRuntimeServiceClient(conn),
		update:          licencev1.NewUpdateRuntimeServiceClient(conn),
		saas:            licencev1.NewSaasRuntimeServiceClient(conn),
		platformConfig:  licencev1.NewPlatformConfigRuntimeServiceClient(conn),
		event:           licencev1.NewEventRuntimeServiceClient(conn),
		pushback:        licencev1.NewConfigPushbackRuntimeServiceClient(conn),
		plan:            licencev1.NewPlanRuntimeServiceClient(conn),
		command:         licencev1.NewCommandRuntimeServiceClient(conn),
		apis:            apisv1.NewApisRuntimeServiceClient(conn),
		starDirectory:   starv1.NewStarDirectoryServiceClient(conn),
		starIndex:       starv1.NewStarIndexServiceClient(conn),
		starBilling:     starv1.NewStarBillingServiceClient(conn),
		starArbitration: starv1.NewStarArbitrationServiceClient(conn),
		starContent:     starv1.NewStarContentServiceClient(conn),
		suggestion:      suggestionv1.NewSuggestionRuntimeServiceClient(conn),
	}, nil
}

// NewGRPCConn 统一运行面与管理面的安全拨号默认值（管理面 admin 子包经本函数建连）。
func NewGRPCConn(serverURL string, options GRPCOptions, fallbackTimeout time.Duration) (*grpc.ClientConn, error) {
	parsed, err := url.Parse(serverURL)
	if err != nil || parsed.Host == "" {
		return nil, errors.New("ServerURL 不是有效的平台 URI")
	}
	if parsed.Path != "" && parsed.Path != "/" {
		return nil, errors.New("gRPC ServerURL 不支持路径前缀")
	}
	target := parsed.Host
	dialOptions := make([]grpc.DialOption, 0, 4)
	switch strings.ToLower(parsed.Scheme) {
	case "https", "grpcs":
		config := options.TLSConfig
		if config == nil {
			config = &tls.Config{MinVersion: tls.VersionTLS12, ServerName: parsed.Hostname()}
		} else {
			config = config.Clone()
			if config.ServerName == "" {
				config.ServerName = parsed.Hostname()
			}
		}
		dialOptions = append(dialOptions, grpc.WithTransportCredentials(credentials.NewTLS(config)))
	case "http", "grpc":
		if !options.AllowInsecure {
			return nil, errors.New("明文 gRPC 仅在 GRPC.AllowInsecure=true 时允许")
		}
		dialOptions = append(dialOptions, grpc.WithTransportCredentials(insecure.NewCredentials()))
	default:
		return nil, errors.New("gRPC ServerURL 仅支持 http/https/grpc/grpcs")
	}
	if options.Authority != "" {
		dialOptions = append(dialOptions, grpc.WithAuthority(options.Authority))
	}
	maxSize := options.MaxReceiveMessageSize
	if maxSize <= 0 {
		maxSize = 16 << 20
	}
	dialOptions = append(dialOptions, grpc.WithDefaultCallOptions(grpc.MaxCallRecvMsgSize(maxSize)))
	_ = fallbackTimeout // grpc.NewClient 惰性建连，单次 RPC 的 deadline 由调用层控制。
	return grpc.NewClient(target, dialOptions...)
}

func (this *grpcRuntimeTransport) signedContext(ctx context.Context, fullMethod string, request proto.Message) (context.Context, error) {
	this.client.mu.RLock()
	token := this.client.state.ActivationToken
	seedHex := this.client.state.ClientSeed
	this.client.mu.RUnlock()
	if token == "" || seedHex == "" {
		return nil, errors.New("凭证缺失，请先激活")
	}
	seed, err := hex.DecodeString(seedHex)
	if err != nil {
		return nil, err
	}
	timestamp := strconv.FormatInt(this.client.now(), 10)
	nonce := LicenceProtocol.Licence.Nonce()
	content, err := LicenceProtocol.GRPCContent(fullMethod, timestamp, nonce, request)
	if err != nil {
		return nil, err
	}
	signature, err := LicenceProtocol.SignPayload(content, seed)
	if err != nil {
		return nil, err
	}
	return metadata.AppendToOutgoingContext(ctx,
		LicenceProtocol.MetadataToken, token,
		LicenceProtocol.MetadataTimestamp, timestamp,
		LicenceProtocol.MetadataNonce, nonce,
		LicenceProtocol.MetadataSignature, signature,
		LicenceProtocol.MetadataSignVersion, LicenceProtocol.SignVersionV1,
	), nil
}

func (this *grpcRuntimeTransport) callContext(ctx context.Context) (context.Context, context.CancelFunc) {
	timeout := this.client.options.GRPC.DialTimeout
	if timeout <= 0 {
		timeout = this.client.options.HTTPTimeout
	}
	if _, exists := ctx.Deadline(); exists || timeout <= 0 {
		return ctx, func() {}
	}
	return context.WithTimeout(ctx, timeout)
}

func grpcHTTPCode(err error) (int, error) {
	if status.Code(err) == codes.NotFound {
		return http.StatusNotFound, nil
	}
	return 0, err
}

func marshalMap(value map[string]any) (int, []byte, error) {
	raw, err := json.Marshal(value)
	return http.StatusOK, raw, err
}

func provisionMap(response *licencev1.ProvisionResponse) map[string]any {
	result := map[string]any{"status": response.GetStatus(), "serverTime": response.GetServerTime()}
	if response.GetLicenseNo() != "" {
		result["licenseNo"] = response.GetLicenseNo()
	}
	if response.GetSalt() != "" {
		result["salt"] = response.GetSalt()
	}
	if response.GetBindingPolicy() != "" {
		result["bindingPolicy"] = response.GetBindingPolicy()
	}
	if response.GetSeatLimit() > 0 {
		result["seatLimit"] = response.GetSeatLimit()
	}
	if response.GetExpiresAt() > 0 {
		result["expiresAt"] = response.GetExpiresAt()
	}
	if response.GetReissued() {
		result["reissued"] = true
	}
	if response.GetMessage() != "" {
		result["message"] = response.GetMessage()
	}
	if response.GetRetryAfterMs() > 0 {
		result["retryAfterMs"] = response.GetRetryAfterMs()
	}
	if len(response.GetKeysetJson()) > 0 {
		result["keyset"] = json.RawMessage(response.GetKeysetJson())
	}
	if customer := response.GetCustomer(); customer != nil {
		result["customer"] = map[string]any{
			"maskAccount": customer.GetMaskAccount(),
			"boundAt":     customer.GetBoundAt(),
		}
	}
	if conflict := response.GetConflict(); conflict != nil {
		result["conflict"] = map[string]any{
			"currentPlan": conflictPlanMap(conflict.GetCurrentPlan()),
			"targetPlan":  conflictPlanMap(conflict.GetTargetPlan()),
			"seatUsed":    conflict.GetSeatUsed(),
			"seatLimit":   conflict.GetSeatLimit(),
		}
	}
	return result
}

// customerBindMap - 客户账号绑定响应 → 与 HTTP 同形的 JSON。
func customerBindMap(response *licencev1.CustomerBindResponse) map[string]any {
	result := map[string]any{"status": response.GetStatus()}
	if response.GetMessage() != "" {
		result["message"] = response.GetMessage()
	}
	if response.GetRetryAfterMs() > 0 {
		result["retryAfterMs"] = response.GetRetryAfterMs()
	}
	if customer := response.GetCustomer(); customer != nil {
		result["customer"] = map[string]any{
			"maskAccount": customer.GetMaskAccount(),
			"boundAt":     customer.GetBoundAt(),
		}
	}
	return result
}

// customerUnbindMap - 客户账号解绑响应 → 与 HTTP 同形的 JSON。
func customerUnbindMap(response *licencev1.CustomerUnbindResponse) map[string]any {
	result := map[string]any{
		"status": response.GetStatus(), "serverTime": response.GetServerTime(), "message": response.GetMessage(),
	}
	if response.GetRetryAfterMs() > 0 {
		result["retryAfterMs"] = response.GetRetryAfterMs()
	}
	return result
}

// customerUnbindOptionsMap - 解绑验证选项 → 与 HTTP 同形的 JSON。
func customerUnbindOptionsMap(response *licencev1.CustomerUnbindOptionsResponse) map[string]any {
	methods := response.GetMethods()
	if methods == nil {
		methods = []string{}
	}
	result := map[string]any{
		"status": response.GetStatus(), "preferred": response.GetPreferred(), "methods": methods,
		"serverTime": response.GetServerTime(), "message": response.GetMessage(),
	}
	if destination := response.GetDestination(); destination != nil {
		result["destination"] = map[string]any{"email": destination.GetEmail(), "phone": destination.GetPhone()}
	} else {
		result["destination"] = map[string]any{"email": "", "phone": ""}
	}
	return result
}

// customerUnbindChallengeMap - 解绑验证码挑战 → 与 HTTP 同形的 JSON。
func customerUnbindChallengeMap(response *licencev1.CustomerUnbindChallengeResponse) map[string]any {
	result := map[string]any{
		"status": response.GetStatus(), "challengeNo": response.GetChallengeNo(),
		"expiresAt": response.GetExpiresAt(), "destination": response.GetDestination(),
		"serverTime": response.GetServerTime(), "message": response.GetMessage(),
	}
	if response.GetRetryAfterMs() > 0 {
		result["retryAfterMs"] = response.GetRetryAfterMs()
	}
	return result
}

// customerBindPrepareMap - 授权预注册响应 → 与 HTTP 同形的 JSON。
func customerBindPrepareMap(response *licencev1.CustomerBindPrepareResponse) map[string]any {
	result := map[string]any{
		"status": response.GetStatus(), "serverTime": response.GetServerTime(),
		"requestNo": response.GetRequestNo(), "expiresAt": response.GetExpiresAt(), "message": response.GetMessage(),
	}
	if response.GetRetryAfterMs() > 0 {
		result["retryAfterMs"] = response.GetRetryAfterMs()
	}
	if customer := response.GetCustomer(); customer != nil {
		result["customer"] = map[string]any{
			"maskAccount": customer.GetMaskAccount(),
			"boundAt":     customer.GetBoundAt(),
		}
	}
	return result
}

// conflictPlanMap - 换证冲突单证套餐视图 → 与 HTTP 同形的 JSON。
func conflictPlanMap(plan *licencev1.ProvisionConflictPlan) map[string]any {
	if plan == nil {
		return nil
	}
	return map[string]any{
		"licenseNo": plan.GetLicenseNo(), "planCode": plan.GetPlanCode(),
		"planName": plan.GetPlanName(), "billing": plan.GetBilling(),
		"validUntil": plan.GetValidUntil(), "paid": plan.GetPaid(),
	}
}

func runtimeMap(response *licencev1.RuntimeResponse) map[string]any {
	result := map[string]any{"status": response.GetStatus(), "serverTime": response.GetServerTime()}
	if len(response.GetEnvelopeJson()) > 0 {
		result["envelope"] = json.RawMessage(response.GetEnvelopeJson())
	}
	if response.GetActivationNo() != "" {
		result["activationNo"] = response.GetActivationNo()
	}
	if response.GetActivationToken() != "" {
		result["activationToken"] = response.GetActivationToken()
	}
	if response.GetSeatNo() != "" {
		result["seatNo"] = response.GetSeatNo()
	}
	if response.GetExpiresAt() > 0 {
		result["expiresAt"] = response.GetExpiresAt()
	}
	if response.GetMessage() != "" {
		result["message"] = response.GetMessage()
	}
	if len(response.GetKeysetJson()) > 0 {
		result["keyset"] = json.RawMessage(response.GetKeysetJson())
	}
	return result
}

// SubscribeEvents - 事件订阅 gRPC 服务端流实现：
// 带独立 deadline（hold + 10s，下限默认调用超时）打开流，Recv 到 EOF 收集成 slice。
func (this *grpcRuntimeTransport) SubscribeEvents(ctx context.Context, licenseNo string, sinceEventId int64, hold time.Duration) (subscribeResult, error) {
	timeout := this.client.options.HTTPTimeout
	if timeout <= 0 {
		timeout = 15 * time.Second
	}
	if hold <= 0 {
		hold = 15 * time.Second
	}
	// 服务端对 timeout_ms 有 30000ms 硬上限，把 hold 收敛到 30s（deadline=hold+10s 随之收敛）
	if hold > 30*time.Second {
		hold = 30 * time.Second
	}
	deadline := hold + 10*time.Second
	if deadline < timeout {
		deadline = timeout
	}
	streamCtx, cancel := context.WithTimeout(ctx, deadline)
	defer cancel()
	request := &licencev1.EventSubscribeRequest{
		LicenseNo: licenseNo, SinceEventId: sinceEventId, TimeoutMs: int32(hold.Milliseconds()),
	}
	signed, err := this.signedContext(streamCtx, licencev1.EventRuntimeService_Subscribe_FullMethodName, request)
	if err != nil {
		return subscribeResult{}, err
	}
	stream, err := this.event.Subscribe(signed, request)
	if err != nil {
		return subscribeResult{}, this.mapSubscribeError(err)
	}
	// 服务端流正常结束即放行态（非放行态服务端直接报错，不会进流）
	result := subscribeResult{Status: LicenceProtocol.StatusValid}
	for {
		message, recvErr := stream.Recv()
		if recvErr == io.EOF {
			break
		}
		if recvErr != nil {
			return subscribeResult{}, this.mapSubscribeError(recvErr)
		}
		result.Events = append(result.Events, SubscribedEvent{EventId: message.GetEventId(), Envelope: message.GetEnvelopeJson()})
	}
	return result, nil
}

// mapSubscribeError - 订阅流错误映射到业务错误文本（与 HTTP 侧归一，保证公共方法跨协议一致）。
func (this *grpcRuntimeTransport) mapSubscribeError(err error) error {
	grpcStatus, _ := status.FromError(err)
	switch grpcStatus.Code() {
	case codes.NotFound:
		return errors.New("许可证或项目信息无效")
	case codes.FailedPrecondition:
		// 服务端消息已带"许可证非放行态：{status}"，直接透传保持双协议一致
		return errors.New(grpcStatus.Message())
	case codes.Internal:
		return errors.New("服务端故障，请稍后重试")
	default:
		return err
	}
}

// PullCommands - 指令领取 gRPC 实现：一元长轮询，带独立 deadline（hold + 10s，
// 下限默认调用超时），hold 收敛到服务端硬上限 30s（与 SubscribeEvents 同口径）。
func (this *grpcRuntimeTransport) PullCommands(ctx context.Context, licenseNo string, hold time.Duration) (commandPullResult, error) {

	timeout := this.client.options.HTTPTimeout
	if timeout <= 0 {
		timeout = 15 * time.Second
	}
	if hold <= 0 {
		hold = commandDefaultHold
	}
	if hold > commandMaxHold {
		hold = commandMaxHold
	}
	deadline := hold + 10*time.Second
	if deadline < timeout {
		deadline = timeout
	}
	callCtx, cancel := context.WithTimeout(ctx, deadline)
	defer cancel()
	version, siteDomain, integrity := this.client.pullTelemetry()
	request := &licencev1.CommandPullRequest{
		LicenseNo: licenseNo, TimeoutMs: int32(hold.Milliseconds()),
		Version: version, SiteDomain: siteDomain, Integrity: integrity,
	}
	signed, err := this.signedContext(callCtx, licencev1.CommandRuntimeService_Pull_FullMethodName, request)
	if err != nil {
		return commandPullResult{}, err
	}
	response, err := this.command.Pull(signed, request)
	if err != nil {
		return commandPullResult{}, this.mapCommandError(err)
	}
	result := commandPullResult{
		Status: response.GetStatus(), ServerTime: response.GetServerTime(), Message: response.GetMessage(),
	}
	for _, item := range response.GetCommands() {
		result.Commands = append(result.Commands, CommandTask{
			CommandNo: item.GetCommandNo(), Action: item.GetAction(),
			ParamsJSON: item.GetParamsJson(), IssuedAt: item.GetIssuedAt(),
		})
	}
	return result, nil
}

// ReportCommand - 指令回执 gRPC 实现：一元普通请求（默认调用超时）。
// NotFound 归一为 StatusNotFound 结果（由公共方法统一翻译错误文本，与 HTTP 侧一致）。
func (this *grpcRuntimeTransport) ReportCommand(ctx context.Context, licenseNo string, commandNo string, result string, outputJSON string) (commandReportResult, error) {

	request := &licencev1.CommandReportRequest{
		LicenseNo: licenseNo, CommandNo: commandNo, Result: result,
		OutputJson: outputJSON, ClientTime: time.Now().UnixMilli(),
	}
	callCtx, cancel, err := this.invokeContext(ctx, licencev1.CommandRuntimeService_Report_FullMethodName, request, true)
	if err != nil {
		return commandReportResult{}, err
	}
	defer cancel()
	response, err := this.command.Report(callCtx, request)
	if err != nil {
		if status.Code(err) == codes.NotFound {
			return commandReportResult{Status: LicenceProtocol.StatusNotFound}, nil
		}
		return commandReportResult{}, err
	}
	return commandReportResult{
		Status: response.GetStatus(), ServerTime: response.GetServerTime(), Message: response.GetMessage(),
	}, nil
}

// mapCommandError - 指令通道错误映射到业务错误文本（与 HTTP 侧归一，保证公共方法跨协议一致）。
func (this *grpcRuntimeTransport) mapCommandError(err error) error {
	grpcStatus, _ := status.FromError(err)
	switch grpcStatus.Code() {
	case codes.NotFound:
		return ErrNotFound
	case codes.FailedPrecondition:
		// 服务端消息已带"许可证非放行态：{status}"，直接透传保持双协议一致
		return errors.New(grpcStatus.Message())
	case codes.Internal:
		return errors.New("服务端故障，请稍后重试")
	default:
		return err
	}
}

func (this *grpcRuntimeTransport) invokeContext(ctx context.Context, fullMethod string, request proto.Message, withSign bool) (context.Context, context.CancelFunc, error) {
	callCtx, cancel := this.callContext(ctx)
	callCtx = metadata.AppendToOutgoingContext(callCtx, LicenceProtocol.MetadataCapabilities, LicenceProtocol.CapabilityPlanClockV1)
	// 调用级幂等键（apis typed 方法经 context 注入）：与签名 metadata 同批挂载，
	// 不进 gRPC 签名 canonical（04 §2.2；服务端从 metadata x-request-id 读取）
	if requestID := apisRequestID(ctx); requestID != "" {
		callCtx = metadata.AppendToOutgoingContext(callCtx, LicenceProtocol.MetadataRequestID, requestID)
	}
	if !withSign {
		return callCtx, cancel, nil
	}
	signed, err := this.signedContext(callCtx, fullMethod, request)
	if err != nil {
		cancel()
		return nil, func() {}, err
	}
	return signed, cancel, nil
}

func (this *grpcRuntimeTransport) RoundTrip(ctx context.Context, method, requestURI string, body []byte, withSign bool) (int, []byte, error) {
	path := requestURI
	if index := strings.IndexByte(path, '?'); index >= 0 {
		path = path[:index]
	}
	switch method + " " + path {
	case http.MethodPost + " /api/v1/licenses/activate":
		var input activateBody
		if err := json.Unmarshal(body, &input); err != nil {
			return 0, nil, err
		}
		request := &licencev1.ActivateRequest{
			LicenseNo: input.LicenseNo, InstanceNo: input.InstanceNo, FingerprintHash: input.FingerprintHash,
			ClientPublicKey: input.ClientPublicKey, ClientTime: input.ClientTime, DeviceName: input.DeviceName,
			SiteDomain: input.SiteDomain,
		}
		callCtx, cancel, err := this.invokeContext(ctx, licencev1.LicenseRuntimeService_Activate_FullMethodName, request, false)
		if err != nil {
			return 0, nil, err
		}
		defer cancel()
		response, err := this.license.Activate(callCtx, request)
		if err != nil {
			code, mapped := grpcHTTPCode(err)
			return code, nil, mapped
		}
		return marshalMap(runtimeMap(response))

	case http.MethodPost + " /api/v1/licenses/validate":
		var input validateBody
		if err := json.Unmarshal(body, &input); err != nil {
			return 0, nil, err
		}
		request := &licencev1.ValidateRequest{
			LicenseNo: input.LicenseNo, FingerprintHash: input.FingerprintHash, Version: input.Version,
			Feature: input.Feature, Usage: input.Usage, ClientTime: input.ClientTime,
			SiteDomain: input.SiteDomain,
		}
		callCtx, cancel, err := this.invokeContext(ctx, licencev1.LicenseRuntimeService_Validate_FullMethodName, request, withSign)
		if err != nil {
			return 0, nil, err
		}
		defer cancel()
		response, err := this.license.Validate(callCtx, request)
		if err != nil {
			code, mapped := grpcHTTPCode(err)
			return code, nil, mapped
		}
		return marshalMap(runtimeMap(response))

	case http.MethodGet + " /api/v1/licenses/current":
		parsed, err := url.ParseRequestURI(requestURI)
		if err != nil {
			return 0, nil, err
		}
		request := &licencev1.CurrentLicenseRequest{LicenseNo: parsed.Query().Get("licenseNo")}
		callCtx, cancel, err := this.invokeContext(ctx, licencev1.LicenseRuntimeService_Current_FullMethodName, request, withSign)
		if err != nil {
			return 0, nil, err
		}
		defer cancel()
		response, err := this.license.Current(callCtx, request)
		if err != nil {
			code, mapped := grpcHTTPCode(err)
			return code, nil, mapped
		}
		return marshalMap(runtimeMap(response))

	case http.MethodPost + " /api/v1/licenses/provision":
		var input provisionBody
		if err := json.Unmarshal(body, &input); err != nil {
			return 0, nil, err
		}
		request := &licencev1.ProvisionRequest{
			ProjectNo: input.ProjectNo, TenantId: input.TenantId,
			InstallSn: input.InstallSN, FingerprintHash: input.FingerprintHash,
			DeviceName: input.DeviceName, ClientTime: input.ClientTime,
			ActivationCode:   input.ActivationCode,
			CurrentLicenseNo: input.CurrentLicenseNo, ReleaseOldSeat: input.ReleaseOldSeat,
			ConfirmReplace: input.ConfirmReplace,
		}
		// withSign 透传：sdk_auto 匿名申领为 false；激活码换证（ActivateByCode）为 true，
		// 携带 activation-sign-v1 签名 metadata 供平台做冲突评估与旧席位释放。
		callCtx, cancel, err := this.invokeContext(ctx, licencev1.LicenseRuntimeService_ProvisionByPlan_FullMethodName, request, withSign)
		if err != nil {
			return 0, nil, err
		}
		defer cancel()
		response, err := this.license.ProvisionByPlan(callCtx, request)
		if err != nil {
			code, mapped := grpcHTTPCode(err)
			return code, nil, mapped
		}
		return marshalMap(provisionMap(response))

	case http.MethodPost + " /api/v1/licenses/presence":
		var input presenceBody
		if err := json.Unmarshal(body, &input); err != nil {
			return 0, nil, err
		}
		request := &licencev1.PresenceRequest{
			ProjectNo: input.ProjectNo, InstallSn: input.InstallSN,
			FingerprintHash: input.FingerprintHash, Version: input.Version,
			SiteDomain: input.SiteDomain, Integrity: input.Integrity,
		}
		callCtx, cancel, err := this.invokeContext(ctx, licencev1.LicenseRuntimeService_Presence_FullMethodName, request, false)
		if err != nil {
			return 0, nil, err
		}
		defer cancel()
		response, err := this.license.Presence(callCtx, request)
		if err != nil {
			code, mapped := grpcHTTPCode(err)
			return code, nil, mapped
		}
		return marshalMap(map[string]any{
			"status": response.GetStatus(), "serverTime": response.GetServerTime(),
			"instanceNo": response.GetInstanceNo(), "message": response.GetMessage(),
		})

	case http.MethodGet + " /api/v1/licenses/customer-unbind/options":
		request := &licencev1.CustomerUnbindOptionsRequest{}
		callCtx, cancel, err := this.invokeContext(ctx, licencev1.LicenseRuntimeService_CustomerUnbindOptions_FullMethodName, request, withSign)
		if err != nil {
			return 0, nil, err
		}
		defer cancel()
		response, err := this.license.CustomerUnbindOptions(callCtx, request)
		if err != nil {
			code, mapped := grpcHTTPCode(err)
			return code, nil, mapped
		}
		return marshalMap(customerUnbindOptionsMap(response))

	case http.MethodPost + " /api/v1/licenses/customer-unbind/challenge":
		var input customerUnbindChallengeBody
		if err := json.Unmarshal(body, &input); err != nil {
			return 0, nil, err
		}
		request := &licencev1.CustomerUnbindChallengeRequest{Channel: input.Channel}
		callCtx, cancel, err := this.invokeContext(ctx, licencev1.LicenseRuntimeService_CustomerUnbindChallenge_FullMethodName, request, withSign)
		if err != nil {
			return 0, nil, err
		}
		defer cancel()
		response, err := this.license.CustomerUnbindChallenge(callCtx, request)
		if err != nil {
			code, mapped := grpcHTTPCode(err)
			return code, nil, mapped
		}
		return marshalMap(customerUnbindChallengeMap(response))

	case http.MethodPost + " /api/v1/licenses/customer-unbind":
		var input customerUnbindBody
		if err := json.Unmarshal(body, &input); err != nil {
			return 0, nil, err
		}
		request := &licencev1.CustomerUnbindRequest{
			TwoFaCode: input.TwoFACode, Method: input.Method, Code: input.Code,
			ChallengeNo: input.ChallengeNo, Password: input.Password,
		}
		callCtx, cancel, err := this.invokeContext(ctx, licencev1.LicenseRuntimeService_CustomerUnbind_FullMethodName, request, withSign)
		if err != nil {
			return 0, nil, err
		}
		defer cancel()
		response, err := this.license.CustomerUnbind(callCtx, request)
		if err != nil {
			code, mapped := grpcHTTPCode(err)
			return code, nil, mapped
		}
		return marshalMap(customerUnbindMap(response))

	case http.MethodPost + " /api/v1/licenses/customer-bind-prepare":
		var input customerBindPrepareBody
		if err := json.Unmarshal(body, &input); err != nil {
			return 0, nil, err
		}
		request := &licencev1.CustomerBindPrepareRequest{RedirectUri: input.RedirectUri, State: input.State}
		callCtx, cancel, err := this.invokeContext(ctx, licencev1.LicenseRuntimeService_CustomerBindPrepare_FullMethodName, request, withSign)
		if err != nil {
			return 0, nil, err
		}
		defer cancel()
		response, err := this.license.CustomerBindPrepare(callCtx, request)
		if err != nil {
			code, mapped := grpcHTTPCode(err)
			return code, nil, mapped
		}
		return marshalMap(customerBindPrepareMap(response))

	case http.MethodPost + " /api/v1/licenses/customer-bind":
		var input customerBindBody
		if err := json.Unmarshal(body, &input); err != nil {
			return 0, nil, err
		}
		request := &licencev1.CustomerBindRequest{Code: input.Code}
		callCtx, cancel, err := this.invokeContext(ctx, licencev1.LicenseRuntimeService_CustomerBind_FullMethodName, request, withSign)
		if err != nil {
			return 0, nil, err
		}
		defer cancel()
		response, err := this.license.CustomerBind(callCtx, request)
		if err != nil {
			code, mapped := grpcHTTPCode(err)
			return code, nil, mapped
		}
		return marshalMap(customerBindMap(response))

	case http.MethodPost + " /api/v1/platform/configs/consume":
		var input platformConfigConsumeBody
		if err := json.Unmarshal(body, &input); err != nil {
			return 0, nil, err
		}
		items := make([]*licencev1.ConfigConsumptionItem, 0, len(input.Items))
		for _, item := range input.Items {
			items = append(items, &licencev1.ConfigConsumptionItem{Key: item.Key, Count: int32(item.Count)})
		}
		request := &licencev1.ConfigConsumptionReportRequest{LicenseNo: input.LicenseNo, Items: items}
		callCtx, cancel, err := this.invokeContext(ctx, licencev1.PlatformConfigRuntimeService_ReportConfigConsumption_FullMethodName, request, withSign)
		if err != nil {
			return 0, nil, err
		}
		defer cancel()
		response, err := this.platformConfig.ReportConfigConsumption(callCtx, request)
		if err != nil {
			code, mapped := grpcHTTPCode(err)
			return code, nil, mapped
		}
		result := map[string]any{"status": response.GetStatus(), "serverTime": response.GetServerTime()}
		if response.GetMessage() != "" {
			result["message"] = response.GetMessage()
		}
		return marshalMap(result)

	case http.MethodPost + " /api/v1/apis/invoke":
		var input apisInvokeBody
		if err := json.Unmarshal(body, &input); err != nil {
			return 0, nil, err
		}
		request := &apisv1.InvokeRequest{
			Capability: input.Capability, Action: input.Action,
			ProductId: input.ProductId, Quantity: input.Quantity,
		}
		if len(input.Params) > 0 {
			params, err := structpb.NewStruct(input.Params)
			if err != nil {
				return 0, nil, err
			}
			request.Params = params
		}
		callCtx, cancel, err := this.invokeContext(ctx, apisv1.ApisRuntimeService_Invoke_FullMethodName, request, withSign)
		if err != nil {
			return 0, nil, err
		}
		defer cancel()
		response, err := this.apis.Invoke(callCtx, request)
		if err != nil {
			return apisFailureEnvelope(err)
		}
		return apisEnvelope(apisInvokeData(response))

	case http.MethodPost + " /api/v1/apis/ip-locate/query":
		var input apisIPLocateBody
		if err := json.Unmarshal(body, &input); err != nil {
			return 0, nil, err
		}
		request := &apisv1.IPLocateRequest{Ip: input.Ip}
		callCtx, cancel, err := this.invokeContext(ctx, apisv1.ApisRuntimeService_IPLocate_FullMethodName, request, withSign)
		if err != nil {
			return 0, nil, err
		}
		defer cancel()
		response, err := this.apis.IPLocate(callCtx, request)
		if err != nil {
			return apisFailureEnvelope(err)
		}
		return apisEnvelope(apisIPLocateData(response))

	case http.MethodGet + " /api/v1/apis/usage":
		parsed, err := url.ParseRequestURI(requestURI)
		if err != nil {
			return 0, nil, err
		}
		query := parsed.Query()
		request := &apisv1.UsageRequest{
			Page: int32(cast.ToInt(query.Get("page"))), Limit: int32(cast.ToInt(query.Get("limit"))),
			Order: query.Get("order"), Capability: query.Get("capability"),
			ProductId: cast.ToInt64(query.Get("productId")), ChargeMode: query.Get("chargeMode"),
			Result: query.Get("result"), CacheHit: query.Get("cacheHit"), RequestId: query.Get("requestId"),
			CreateAt: apisCreateAtQuery(query),
		}
		callCtx, cancel, err := this.invokeContext(ctx, apisv1.ApisRuntimeService_Usage_FullMethodName, request, withSign)
		if err != nil {
			return 0, nil, err
		}
		defer cancel()
		response, err := this.apis.Usage(callCtx, request)
		if err != nil {
			return apisFailureEnvelope(err)
		}
		return apisEnvelope(apisUsageData(response))

	case http.MethodGet + " /api/v1/apis/account":
		request := &apisv1.AccountRequest{}
		callCtx, cancel, err := this.invokeContext(ctx, apisv1.ApisRuntimeService_Account_FullMethodName, request, withSign)
		if err != nil {
			return 0, nil, err
		}
		defer cancel()
		response, err := this.apis.Account(callCtx, request)
		if err != nil {
			return apisFailureEnvelope(err)
		}
		return apisEnvelope(apisAccountData(response))

	case http.MethodGet + " /api/v1/apis/products":
		request := &apisv1.ProductsRequest{}
		callCtx, cancel, err := this.invokeContext(ctx, apisv1.ApisRuntimeService_Products_FullMethodName, request, withSign)
		if err != nil {
			return 0, nil, err
		}
		defer cancel()
		response, err := this.apis.Products(callCtx, request)
		if err != nil {
			return apisFailureEnvelope(err)
		}
		return apisEnvelope(apisProductsData(response))

	case http.MethodGet + " /api/v1/apis/usage/summary":
		parsed, err := url.ParseRequestURI(requestURI)
		if err != nil {
			return 0, nil, err
		}
		query := parsed.Query()
		request := &apisv1.UsageSummaryRequest{
			Capability: query.Get("capability"), StatDate: query["statDate[]"],
		}
		callCtx, cancel, err := this.invokeContext(ctx, apisv1.ApisRuntimeService_UsageSummary_FullMethodName, request, withSign)
		if err != nil {
			return 0, nil, err
		}
		defer cancel()
		response, err := this.apis.UsageSummary(callCtx, request)
		if err != nil {
			return apisFailureEnvelope(err)
		}
		return apisEnvelope(apisUsageSummaryData(response))

	case http.MethodGet + " /api/v1/apis/bills":
		parsed, err := url.ParseRequestURI(requestURI)
		if err != nil {
			return 0, nil, err
		}
		query := parsed.Query()
		request := &apisv1.BillsRequest{
			Page: int32(cast.ToInt(query.Get("page"))), Limit: int32(cast.ToInt(query.Get("limit"))),
			Order: query.Get("order"), BillType: query.Get("billType"),
			Status: query.Get("status"), No: query.Get("no"),
			CreateAt: apisCreateAtQuery(query),
		}
		callCtx, cancel, err := this.invokeContext(ctx, apisv1.ApisRuntimeService_Bills_FullMethodName, request, withSign)
		if err != nil {
			return 0, nil, err
		}
		defer cancel()
		response, err := this.apis.Bills(callCtx, request)
		if err != nil {
			return apisFailureEnvelope(err)
		}
		return apisEnvelope(apisBillsData(response))

	case http.MethodGet + " /api/v1/apis/bills/take":
		parsed, err := url.ParseRequestURI(requestURI)
		if err != nil {
			return 0, nil, err
		}
		request := &apisv1.BillTakeRequest{Id: cast.ToInt64(parsed.Query().Get("id"))}
		callCtx, cancel, err := this.invokeContext(ctx, apisv1.ApisRuntimeService_BillTake_FullMethodName, request, withSign)
		if err != nil {
			return 0, nil, err
		}
		defer cancel()
		response, err := this.apis.BillTake(callCtx, request)
		if err != nil {
			return apisFailureEnvelope(err)
		}
		return apisEnvelope(apisBillTakeData(response))

	case http.MethodPost + " /api/v1/apis/mail-send/send":
		var input apisMailSendBody
		if err := json.Unmarshal(body, &input); err != nil {
			return 0, nil, err
		}
		request := &apisv1.MailSendRequest{
			To: input.To, Subject: input.Subject, Content: input.Content, Html: input.Html,
		}
		callCtx, cancel, err := this.invokeContext(ctx, apisv1.ApisRuntimeService_MailSend_FullMethodName, request, withSign)
		if err != nil {
			return 0, nil, err
		}
		defer cancel()
		response, err := this.apis.MailSend(callCtx, request)
		if err != nil {
			return apisFailureEnvelope(err)
		}
		return apisEnvelope(apisMailSendData(response))

	case http.MethodPost + " /api/v1/apis/cn-holiday/check":
		var input apisHolidayCheckBody
		if err := json.Unmarshal(body, &input); err != nil {
			return 0, nil, err
		}
		request := &apisv1.HolidayCheckRequest{Date: input.Date}
		callCtx, cancel, err := this.invokeContext(ctx, apisv1.ApisRuntimeService_HolidayCheck_FullMethodName, request, withSign)
		if err != nil {
			return 0, nil, err
		}
		defer cancel()
		response, err := this.apis.HolidayCheck(callCtx, request)
		if err != nil {
			return apisFailureEnvelope(err)
		}
		return apisEnvelope(apisHolidayCheckData(response))

	case http.MethodPost + " /api/v1/apis/cn-holiday/year":
		var input apisHolidayYearBody
		if err := json.Unmarshal(body, &input); err != nil {
			return 0, nil, err
		}
		request := &apisv1.HolidayYearRequest{Year: int32(input.Year)}
		callCtx, cancel, err := this.invokeContext(ctx, apisv1.ApisRuntimeService_HolidayYear_FullMethodName, request, withSign)
		if err != nil {
			return 0, nil, err
		}
		defer cancel()
		response, err := this.apis.HolidayYear(callCtx, request)
		if err != nil {
			return apisFailureEnvelope(err)
		}
		return apisEnvelope(apisHolidayYearData(response))

	case http.MethodPost + " /api/v1/apis/cn-region/lookup":
		var input apisRegionLookupBody
		if err := json.Unmarshal(body, &input); err != nil {
			return 0, nil, err
		}
		request := &apisv1.RegionLookupRequest{Code: input.Code}
		callCtx, cancel, err := this.invokeContext(ctx, apisv1.ApisRuntimeService_RegionLookup_FullMethodName, request, withSign)
		if err != nil {
			return 0, nil, err
		}
		defer cancel()
		response, err := this.apis.RegionLookup(callCtx, request)
		if err != nil {
			return apisFailureEnvelope(err)
		}
		return apisEnvelope(apisRegionLookupData(response))

	case http.MethodPost + " /api/v1/apis/cn-region/children":
		var input apisRegionChildrenBody
		if err := json.Unmarshal(body, &input); err != nil {
			return 0, nil, err
		}
		request := &apisv1.RegionChildrenRequest{ParentCode: input.ParentCode}
		callCtx, cancel, err := this.invokeContext(ctx, apisv1.ApisRuntimeService_RegionChildren_FullMethodName, request, withSign)
		if err != nil {
			return 0, nil, err
		}
		defer cancel()
		response, err := this.apis.RegionChildren(callCtx, request)
		if err != nil {
			return apisFailureEnvelope(err)
		}
		return apisEnvelope(apisRegionChildrenData(response))

	case http.MethodPost + " /api/v1/apis/cn-region/search":
		var input apisRegionSearchBody
		if err := json.Unmarshal(body, &input); err != nil {
			return 0, nil, err
		}
		request := &apisv1.RegionSearchRequest{
			Keyword: input.Keyword, Level: int32(input.Level), Limit: int32(input.Limit),
		}
		callCtx, cancel, err := this.invokeContext(ctx, apisv1.ApisRuntimeService_RegionSearch_FullMethodName, request, withSign)
		if err != nil {
			return 0, nil, err
		}
		defer cancel()
		response, err := this.apis.RegionSearch(callCtx, request)
		if err != nil {
			return apisFailureEnvelope(err)
		}
		return apisEnvelope(apisRegionSearchData(response))

	case http.MethodPost + " /api/v1/apis/cn-workday/check":
		var input apisWorkdayCheckBody
		if err := json.Unmarshal(body, &input); err != nil {
			return 0, nil, err
		}
		request := &apisv1.WorkdayCheckRequest{Date: input.Date}
		callCtx, cancel, err := this.invokeContext(ctx, apisv1.ApisRuntimeService_WorkdayCheck_FullMethodName, request, withSign)
		if err != nil {
			return 0, nil, err
		}
		defer cancel()
		response, err := this.apis.WorkdayCheck(callCtx, request)
		if err != nil {
			return apisFailureEnvelope(err)
		}
		return apisEnvelope(apisWorkdayCheckData(response))

	case http.MethodPost + " /api/v1/apis/cn-workday/next":
		var input apisWorkdayNextBody
		if err := json.Unmarshal(body, &input); err != nil {
			return 0, nil, err
		}
		request := &apisv1.WorkdayNextRequest{Date: input.Date, IncludeSelf: input.IncludeSelf}
		callCtx, cancel, err := this.invokeContext(ctx, apisv1.ApisRuntimeService_WorkdayNext_FullMethodName, request, withSign)
		if err != nil {
			return 0, nil, err
		}
		defer cancel()
		response, err := this.apis.WorkdayNext(callCtx, request)
		if err != nil {
			return apisFailureEnvelope(err)
		}
		return apisEnvelope(apisWorkdayNextData(response))

	case http.MethodPost + " /api/v1/apis/cn-workday/add":
		var input apisWorkdayAddBody
		if err := json.Unmarshal(body, &input); err != nil {
			return 0, nil, err
		}
		request := &apisv1.WorkdayAddRequest{Date: input.Date, Days: int32(input.Days)}
		callCtx, cancel, err := this.invokeContext(ctx, apisv1.ApisRuntimeService_WorkdayAdd_FullMethodName, request, withSign)
		if err != nil {
			return 0, nil, err
		}
		defer cancel()
		response, err := this.apis.WorkdayAdd(callCtx, request)
		if err != nil {
			return apisFailureEnvelope(err)
		}
		return apisEnvelope(apisWorkdayAddData(response))

	case http.MethodPost + " /api/v1/apis/cn-workday/diff":
		var input apisWorkdayDiffBody
		if err := json.Unmarshal(body, &input); err != nil {
			return 0, nil, err
		}
		request := &apisv1.WorkdayDiffRequest{StartDate: input.StartDate, EndDate: input.EndDate}
		callCtx, cancel, err := this.invokeContext(ctx, apisv1.ApisRuntimeService_WorkdayDiff_FullMethodName, request, withSign)
		if err != nil {
			return 0, nil, err
		}
		defer cancel()
		response, err := this.apis.WorkdayDiff(callCtx, request)
		if err != nil {
			return apisFailureEnvelope(err)
		}
		return apisEnvelope(apisWorkdayDiffData(response))

	case http.MethodPost + " /api/v1/apis/uscc-validate/validate":
		var input apisUSCCCodeBody
		if err := json.Unmarshal(body, &input); err != nil {
			return 0, nil, err
		}
		request := &apisv1.USCCValidateRequest{Code: input.Code}
		callCtx, cancel, err := this.invokeContext(ctx, apisv1.ApisRuntimeService_USCCValidate_FullMethodName, request, withSign)
		if err != nil {
			return 0, nil, err
		}
		defer cancel()
		response, err := this.apis.USCCValidate(callCtx, request)
		if err != nil {
			return apisFailureEnvelope(err)
		}
		return apisEnvelope(apisUSCCValidateData(response))

	case http.MethodPost + " /api/v1/apis/uscc-validate/parse":
		var input apisUSCCCodeBody
		if err := json.Unmarshal(body, &input); err != nil {
			return 0, nil, err
		}
		request := &apisv1.USCCParseRequest{Code: input.Code}
		callCtx, cancel, err := this.invokeContext(ctx, apisv1.ApisRuntimeService_USCCParse_FullMethodName, request, withSign)
		if err != nil {
			return 0, nil, err
		}
		defer cancel()
		response, err := this.apis.USCCParse(callCtx, request)
		if err != nil {
			return apisFailureEnvelope(err)
		}
		return apisEnvelope(apisUSCCParseData(response))

	case http.MethodPost + " /api/v1/apis/id-card/validate":
		var input apisIDCardBody
		if err := json.Unmarshal(body, &input); err != nil {
			return 0, nil, err
		}
		request := &apisv1.IDCardValidateRequest{IdCard: input.IDCard}
		callCtx, cancel, err := this.invokeContext(ctx, apisv1.ApisRuntimeService_IDCardValidate_FullMethodName, request, withSign)
		if err != nil {
			return 0, nil, err
		}
		defer cancel()
		response, err := this.apis.IDCardValidate(callCtx, request)
		if err != nil {
			return apisFailureEnvelope(err)
		}
		return apisEnvelope(apisIDCardValidateData(response))

	case http.MethodPost + " /api/v1/apis/id-card/parse":
		var input apisIDCardBody
		if err := json.Unmarshal(body, &input); err != nil {
			return 0, nil, err
		}
		request := &apisv1.IDCardParseRequest{IdCard: input.IDCard}
		callCtx, cancel, err := this.invokeContext(ctx, apisv1.ApisRuntimeService_IDCardParse_FullMethodName, request, withSign)
		if err != nil {
			return 0, nil, err
		}
		defer cancel()
		response, err := this.apis.IDCardParse(callCtx, request)
		if err != nil {
			return apisFailureEnvelope(err)
		}
		return apisEnvelope(apisIDCardParseData(response))

	case http.MethodPost + " /api/v1/apis/cn-postcode/lookup":
		var input apisPostcodeLookupBody
		if err := json.Unmarshal(body, &input); err != nil {
			return 0, nil, err
		}
		request := &apisv1.PostcodeLookupRequest{Postcode: input.Postcode}
		callCtx, cancel, err := this.invokeContext(ctx, apisv1.ApisRuntimeService_PostcodeLookup_FullMethodName, request, withSign)
		if err != nil {
			return 0, nil, err
		}
		defer cancel()
		response, err := this.apis.PostcodeLookup(callCtx, request)
		if err != nil {
			return apisFailureEnvelope(err)
		}
		return apisEnvelope(apisPostcodeLookupData(response))

	case http.MethodPost + " /api/v1/apis/cn-postcode/adcode":
		var input apisPostcodeAdcodeBody
		if err := json.Unmarshal(body, &input); err != nil {
			return 0, nil, err
		}
		request := &apisv1.PostcodeAdcodeRequest{Adcode: input.Adcode}
		callCtx, cancel, err := this.invokeContext(ctx, apisv1.ApisRuntimeService_PostcodeAdcode_FullMethodName, request, withSign)
		if err != nil {
			return 0, nil, err
		}
		defer cancel()
		response, err := this.apis.PostcodeAdcode(callCtx, request)
		if err != nil {
			return apisFailureEnvelope(err)
		}
		return apisEnvelope(apisPostcodeAdcodeData(response))

	case http.MethodPost + " /api/v1/apis/cn-postcode/search":
		var input apisPostcodeSearchBody
		if err := json.Unmarshal(body, &input); err != nil {
			return 0, nil, err
		}
		request := &apisv1.PostcodeSearchRequest{Keyword: input.Keyword, Limit: int32(input.Limit)}
		callCtx, cancel, err := this.invokeContext(ctx, apisv1.ApisRuntimeService_PostcodeSearch_FullMethodName, request, withSign)
		if err != nil {
			return 0, nil, err
		}
		defer cancel()
		response, err := this.apis.PostcodeSearch(callCtx, request)
		if err != nil {
			return apisFailureEnvelope(err)
		}
		return apisEnvelope(apisPostcodeSearchData(response))

	case http.MethodPost + " /api/v1/apis/cn-lunar/convert":
		var input apisLunarConvertBody
		if err := json.Unmarshal(body, &input); err != nil {
			return 0, nil, err
		}
		request := &apisv1.LunarConvertRequest{
			Date: input.Date, LunarYear: int32(input.LunarYear), LunarMonth: int32(input.LunarMonth),
			LunarDay: int32(input.LunarDay), IsLeapMonth: input.IsLeapMonth,
		}
		callCtx, cancel, err := this.invokeContext(ctx, apisv1.ApisRuntimeService_LunarConvert_FullMethodName, request, withSign)
		if err != nil {
			return 0, nil, err
		}
		defer cancel()
		response, err := this.apis.LunarConvert(callCtx, request)
		if err != nil {
			return apisFailureEnvelope(err)
		}
		return apisEnvelope(apisLunarConvertData(response))

	case http.MethodPost + " /api/v1/apis/cn-lunar/day":
		var input apisLunarDayBody
		if err := json.Unmarshal(body, &input); err != nil {
			return 0, nil, err
		}
		request := &apisv1.LunarDayRequest{Date: input.Date}
		callCtx, cancel, err := this.invokeContext(ctx, apisv1.ApisRuntimeService_LunarDay_FullMethodName, request, withSign)
		if err != nil {
			return 0, nil, err
		}
		defer cancel()
		response, err := this.apis.LunarDay(callCtx, request)
		if err != nil {
			return apisFailureEnvelope(err)
		}
		return apisEnvelope(apisLunarDayData(response))

	case http.MethodPost + " /api/v1/apis/cn-lunar/terms":
		var input apisLunarTermsBody
		if err := json.Unmarshal(body, &input); err != nil {
			return 0, nil, err
		}
		request := &apisv1.LunarTermsRequest{Year: int32(input.Year)}
		callCtx, cancel, err := this.invokeContext(ctx, apisv1.ApisRuntimeService_LunarTerms_FullMethodName, request, withSign)
		if err != nil {
			return 0, nil, err
		}
		defer cancel()
		response, err := this.apis.LunarTerms(callCtx, request)
		if err != nil {
			return apisFailureEnvelope(err)
		}
		return apisEnvelope(apisLunarTermsData(response))

	case http.MethodPost + " /api/v1/apis/country-info/lookup":
		var input apisCountryLookupBody
		if err := json.Unmarshal(body, &input); err != nil {
			return 0, nil, err
		}
		request := &apisv1.CountryLookupRequest{Code: input.Code}
		callCtx, cancel, err := this.invokeContext(ctx, apisv1.ApisRuntimeService_CountryLookup_FullMethodName, request, withSign)
		if err != nil {
			return 0, nil, err
		}
		defer cancel()
		response, err := this.apis.CountryLookup(callCtx, request)
		if err != nil {
			return apisFailureEnvelope(err)
		}
		return apisEnvelope(apisCountryLookupData(response))

	case http.MethodPost + " /api/v1/apis/country-info/search":
		var input apisCountrySearchBody
		if err := json.Unmarshal(body, &input); err != nil {
			return 0, nil, err
		}
		request := &apisv1.CountrySearchRequest{Keyword: input.Keyword, Limit: int32(input.Limit)}
		callCtx, cancel, err := this.invokeContext(ctx, apisv1.ApisRuntimeService_CountrySearch_FullMethodName, request, withSign)
		if err != nil {
			return 0, nil, err
		}
		defer cancel()
		response, err := this.apis.CountrySearch(callCtx, request)
		if err != nil {
			return apisFailureEnvelope(err)
		}
		return apisEnvelope(apisCountrySearchData(response))

	case http.MethodPost + " /api/v1/apis/country-info/list":
		var input apisCountryListBody
		if err := json.Unmarshal(body, &input); err != nil {
			return 0, nil, err
		}
		request := &apisv1.CountryListRequest{Continent: input.Continent}
		callCtx, cancel, err := this.invokeContext(ctx, apisv1.ApisRuntimeService_CountryList_FullMethodName, request, withSign)
		if err != nil {
			return 0, nil, err
		}
		defer cancel()
		response, err := this.apis.CountryList(callCtx, request)
		if err != nil {
			return apisFailureEnvelope(err)
		}
		return apisEnvelope(apisCountryListDataResponse(response))

	case http.MethodPost + " /api/v1/apis/phone-locate/lookup":
		var input apisPhoneLookupBody
		if err := json.Unmarshal(body, &input); err != nil {
			return 0, nil, err
		}
		request := &apisv1.PhoneLookupRequest{Phone: input.Phone}
		callCtx, cancel, err := this.invokeContext(ctx, apisv1.ApisRuntimeService_PhoneLookup_FullMethodName, request, withSign)
		if err != nil {
			return 0, nil, err
		}
		defer cancel()
		response, err := this.apis.PhoneLookup(callCtx, request)
		if err != nil {
			return apisFailureEnvelope(err)
		}
		return apisEnvelope(apisPhoneLookupData(response))

	case http.MethodPost + " /api/v1/apis/site-check/check":
		var input apisSiteCheckBody
		if err := json.Unmarshal(body, &input); err != nil {
			return 0, nil, err
		}
		request := &apisv1.SiteCheckRequest{Url: input.URL}
		callCtx, cancel, err := this.invokeContext(ctx, apisv1.ApisRuntimeService_SiteCheck_FullMethodName, request, withSign)
		if err != nil {
			return 0, nil, err
		}
		defer cancel()
		response, err := this.apis.SiteCheck(callCtx, request)
		if err != nil {
			return apisFailureEnvelope(err)
		}
		return apisEnvelope(apisSiteCheckData(response))

	case http.MethodPost + " /api/v1/apis/ua-parse/parse":
		var input apisUAParseBody
		if err := json.Unmarshal(body, &input); err != nil {
			return 0, nil, err
		}
		request := &apisv1.UAParseRequest{Ua: input.UA}
		callCtx, cancel, err := this.invokeContext(ctx, apisv1.ApisRuntimeService_UAParse_FullMethodName, request, withSign)
		if err != nil {
			return 0, nil, err
		}
		defer cancel()
		response, err := this.apis.UAParse(callCtx, request)
		if err != nil {
			return apisFailureEnvelope(err)
		}
		return apisEnvelope(apisUAParseData(response))

	case http.MethodPost + " /api/v1/apis/oauth-login/providers":
		request := &apisv1.OAuthProvidersRequest{}
		callCtx, cancel, err := this.invokeContext(ctx, apisv1.ApisRuntimeService_OAuthProviders_FullMethodName, request, withSign)
		if err != nil {
			return 0, nil, err
		}
		defer cancel()
		response, err := this.apis.OAuthProviders(callCtx, request)
		if err != nil {
			return apisFailureEnvelope(err)
		}
		return apisEnvelope(apisOAuthProvidersData(response))

	case http.MethodPost + " /api/v1/apis/oauth-login/authorize":
		var input apisOAuthAuthorizeBody
		if err := json.Unmarshal(body, &input); err != nil {
			return 0, nil, err
		}
		request := &apisv1.OAuthAuthorizeRequest{
			Provider: input.Provider, RedirectUri: input.RedirectUri, State: input.State,
		}
		callCtx, cancel, err := this.invokeContext(ctx, apisv1.ApisRuntimeService_OAuthAuthorize_FullMethodName, request, withSign)
		if err != nil {
			return 0, nil, err
		}
		defer cancel()
		response, err := this.apis.OAuthAuthorize(callCtx, request)
		if err != nil {
			return apisFailureEnvelope(err)
		}
		return apisEnvelope(apisOAuthAuthorizeData(response))

	case http.MethodPost + " /api/v1/apis/oauth-login/exchange":
		var input apisOAuthExchangeBody
		if err := json.Unmarshal(body, &input); err != nil {
			return 0, nil, err
		}
		request := &apisv1.OAuthExchangeRequest{Ticket: input.Ticket}
		callCtx, cancel, err := this.invokeContext(ctx, apisv1.ApisRuntimeService_OAuthExchange_FullMethodName, request, withSign)
		if err != nil {
			return 0, nil, err
		}
		defer cancel()
		response, err := this.apis.OAuthExchange(callCtx, request)
		if err != nil {
			return apisFailureEnvelope(err)
		}
		return apisEnvelope(apisOAuthExchangeData(response))

	case http.MethodGet + " /api/v1/apis/signin/status":
		request := &apisv1.SignInStatusRequest{}
		callCtx, cancel, err := this.invokeContext(ctx, apisv1.ApisRuntimeService_SignInStatus_FullMethodName, request, withSign)
		if err != nil {
			return 0, nil, err
		}
		defer cancel()
		response, err := this.apis.SignInStatus(callCtx, request)
		if err != nil {
			return apisFailureEnvelope(err)
		}
		return apisEnvelope(apisSignInStatusData(response))

	case http.MethodPost + " /api/v1/apis/signin/check-in":
		request := &apisv1.SignInCheckInRequest{}
		callCtx, cancel, err := this.invokeContext(ctx, apisv1.ApisRuntimeService_SignInCheckIn_FullMethodName, request, withSign)
		if err != nil {
			return 0, nil, err
		}
		defer cancel()
		response, err := this.apis.SignInCheckIn(callCtx, request)
		if err != nil {
			return apisFailureEnvelope(err)
		}
		return apisEnvelope(apisSignInCheckInData(response))

	case http.MethodGet + " /api/v1/apis/referral/overview":
		request := &apisv1.ReferralOverviewRequest{}
		callCtx, cancel, err := this.invokeContext(ctx, apisv1.ApisRuntimeService_ReferralOverview_FullMethodName, request, withSign)
		if err != nil {
			return 0, nil, err
		}
		defer cancel()
		response, err := this.apis.ReferralOverview(callCtx, request)
		if err != nil {
			return apisFailureEnvelope(err)
		}
		return apisEnvelope(apisReferralOverviewData(response))

	case http.MethodGet + " /api/v1/apis/referral/poster":
		request := &apisv1.ReferralPosterRequest{}
		callCtx, cancel, err := this.invokeContext(ctx, apisv1.ApisRuntimeService_ReferralPoster_FullMethodName, request, withSign)
		if err != nil {
			return 0, nil, err
		}
		defer cancel()
		response, err := this.apis.ReferralPoster(callCtx, request)
		if err != nil {
			return apisFailureEnvelope(err)
		}
		return apisEnvelope(apisReferralPosterData(response))

	case http.MethodPost + " /api/v1/apis/referral/ensure-code":
		request := &apisv1.ReferralEnsureCodeRequest{}
		callCtx, cancel, err := this.invokeContext(ctx, apisv1.ApisRuntimeService_ReferralEnsureCode_FullMethodName, request, withSign)
		if err != nil {
			return 0, nil, err
		}
		defer cancel()
		response, err := this.apis.ReferralEnsureCode(callCtx, request)
		if err != nil {
			return apisFailureEnvelope(err)
		}
		return apisEnvelope(apisReferralEnsureCodeData(response))
	}
	return this.roundTripExtended(ctx, method, path, requestURI, body, withSign)
}

func (this *grpcRuntimeTransport) Close() error {
	this.closeOnce.Do(func() { this.closeErr = this.conn.Close() })
	return this.closeErr
}

var _ runtimeTransport = (*grpcRuntimeTransport)(nil)

// ============================= gRPC 扩展传输（配置/租户/菜单/回推） =============================

type tenantSyncBody struct {
	LicenseNo string `json:"licenseNo"`
	SinceTime int64  `json:"sinceTime"`
}

type tenantSearchBody struct {
	LicenseNo string `json:"licenseNo"`
	Prefix    string `json:"prefix"`
}

type tenantValidateBody struct {
	LicenseNo  string           `json:"licenseNo"`
	TenantCode string           `json:"tenantCode"`
	Version    string           `json:"version"`
	Feature    string           `json:"feature"`
	Usage      map[string]int64 `json:"usage"`
}

type updateReportBody struct {
	LicenseNo     string `json:"licenseNo"`
	RecordNo      string `json:"recordNo"`
	FromVersion   string `json:"fromVersion"`
	TargetVersion string `json:"targetVersion"`
	ArtifactNo    string `json:"artifactNo"`
	Status        string `json:"status"`
	Message       string `json:"message"`
	ClientTime    int64  `json:"clientTime"`
}

type updateLogsBody struct {
	LicenseNo string   `json:"licenseNo"`
	RecordNo  string   `json:"recordNo"`
	Lines     []string `json:"lines"`
}

func (this *grpcRuntimeTransport) roundTripExtended(ctx context.Context, method, path, requestURI string, body []byte, withSign bool) (int, []byte, error) {
	switch method + " " + path {
	case http.MethodPost + " /api/v1/platform/configs/sync":
		var input platformConfigSyncBody
		if err := json.Unmarshal(body, &input); err != nil {
			return 0, nil, err
		}
		request := &licencev1.PlatformConfigSyncRequest{
			LicenseNo: input.LicenseNo, ProjectId: int32(input.ProjectId), SinceVersion: int32(input.SinceVersion),
		}
		callCtx, cancel, err := this.invokeContext(ctx, licencev1.PlatformConfigRuntimeService_Sync_FullMethodName, request, withSign)
		if err != nil {
			return 0, nil, err
		}
		defer cancel()
		response, err := this.platformConfig.Sync(callCtx, request)
		if err != nil {
			code, mapped := grpcHTTPCode(err)
			return code, nil, mapped
		}
		result := map[string]any{"status": response.GetStatus(), "serverTime": response.GetServerTime()}
		if len(response.GetEnvelopeJson()) > 0 {
			result["envelope"] = json.RawMessage(response.GetEnvelopeJson())
		}
		if response.GetMessage() != "" {
			result["message"] = response.GetMessage()
		}
		return marshalMap(result)

	case http.MethodPost + " /api/v1/updates/check":
		var input checkUpdateBody
		if err := json.Unmarshal(body, &input); err != nil {
			return 0, nil, err
		}
		request := &licencev1.UpdateCheckRequest{
			LicenseNo: input.LicenseNo, FingerprintHash: input.FingerprintHash, OsArch: input.OsArch,
			Version: input.Version, ClientTime: input.ClientTime,
		}
		callCtx, cancel, err := this.invokeContext(ctx, licencev1.UpdateRuntimeService_Check_FullMethodName, request, withSign)
		if err != nil {
			return 0, nil, err
		}
		defer cancel()
		response, err := this.update.Check(callCtx, request)
		if err != nil {
			code, mapped := grpcHTTPCode(err)
			return code, nil, mapped
		}
		result := map[string]any{
			"status": response.GetStatus(), "serverTime": response.GetServerTime(), "update": response.GetUpdate(),
		}
		if len(response.GetManifestJson()) > 0 {
			result["manifest"] = json.RawMessage(response.GetManifestJson())
		}
		if len(response.GetCurrentManifestJson()) > 0 {
			result["currentManifest"] = json.RawMessage(response.GetCurrentManifestJson())
		}
		if len(response.GetKeysetJson()) > 0 {
			result["keyset"] = json.RawMessage(response.GetKeysetJson())
		}
		if response.GetMessage() != "" {
			result["message"] = response.GetMessage()
		}
		return marshalMap(result)

	case http.MethodPost + " /api/v1/updates/report":
		var input updateReportBody
		if err := json.Unmarshal(body, &input); err != nil {
			return 0, nil, err
		}
		request := &licencev1.UpdateReportRequest{
			LicenseNo: input.LicenseNo, RecordNo: input.RecordNo, FromVersion: input.FromVersion,
			TargetVersion: input.TargetVersion, ArtifactNo: input.ArtifactNo, Status: input.Status,
			Message: input.Message, ClientTime: input.ClientTime,
		}
		callCtx, cancel, err := this.invokeContext(ctx, licencev1.UpdateRuntimeService_Report_FullMethodName, request, withSign)
		if err != nil {
			return 0, nil, err
		}
		defer cancel()
		response, err := this.update.Report(callCtx, request)
		if err != nil {
			code, mapped := grpcHTTPCode(err)
			return code, nil, mapped
		}
		return marshalMap(updateReportMap(response))

	case http.MethodPost + " /api/v1/updates/logs":
		var input updateLogsBody
		if err := json.Unmarshal(body, &input); err != nil {
			return 0, nil, err
		}
		request := &licencev1.UpdateLogsRequest{LicenseNo: input.LicenseNo, RecordNo: input.RecordNo, Lines: input.Lines}
		callCtx, cancel, err := this.invokeContext(ctx, licencev1.UpdateRuntimeService_AppendLogs_FullMethodName, request, withSign)
		if err != nil {
			return 0, nil, err
		}
		defer cancel()
		response, err := this.update.AppendLogs(callCtx, request)
		if err != nil {
			code, mapped := grpcHTTPCode(err)
			return code, nil, mapped
		}
		return marshalMap(updateReportMap(response))

	case http.MethodPost + " /api/v1/saas/tenants/sync":
		var input tenantSyncBody
		if err := json.Unmarshal(body, &input); err != nil {
			return 0, nil, err
		}
		request := &licencev1.TenantSyncRequest{LicenseNo: input.LicenseNo, SinceTime: input.SinceTime}
		callCtx, cancel, err := this.invokeContext(ctx, licencev1.SaasRuntimeService_Sync_FullMethodName, request, withSign)
		if err != nil {
			return 0, nil, err
		}
		defer cancel()
		response, err := this.saas.Sync(callCtx, request)
		if err != nil {
			code, mapped := grpcHTTPCode(err)
			return code, nil, mapped
		}
		result := map[string]any{
			"status": response.GetStatus(), "serverTime": response.GetServerTime(), "syncTime": response.GetSyncTime(),
		}
		manifests := map[string]any{"platform": nil, "tenant": nil}
		if response.GetPlatformManifest() != nil {
			manifests["platform"] = map[string]any{
				"version": response.GetPlatformManifest().GetVersion(), "menus": json.RawMessage(response.GetPlatformManifest().GetMenusJson()),
			}
		}
		if response.GetTenantManifest() != nil {
			manifests["tenant"] = map[string]any{
				"version": response.GetTenantManifest().GetVersion(), "menus": json.RawMessage(response.GetTenantManifest().GetMenusJson()),
			}
		}
		result["manifests"] = manifests
		items := make([]map[string]any, 0, len(response.GetTenants()))
		for _, item := range response.GetTenants() {
			row := map[string]any{"tenantCode": item.GetTenantCode(), "status": item.GetStatus()}
			if len(item.GetEnvelopeJson()) > 0 {
				row["envelope"] = json.RawMessage(item.GetEnvelopeJson())
			}
			items = append(items, row)
		}
		result["tenants"] = items
		if response.GetMessage() != "" {
			result["message"] = response.GetMessage()
		}
		return marshalMap(result)

	case http.MethodPost + " /api/v1/saas/tenants/search":
		var input tenantSearchBody
		if err := json.Unmarshal(body, &input); err != nil {
			return 0, nil, err
		}
		request := &licencev1.TenantSearchRequest{LicenseNo: input.LicenseNo, Prefix: input.Prefix}
		callCtx, cancel, err := this.invokeContext(ctx, licencev1.SaasRuntimeService_Search_FullMethodName, request, withSign)
		if err != nil {
			return 0, nil, err
		}
		defer cancel()
		response, err := this.saas.Search(callCtx, request)
		if err != nil {
			code, mapped := grpcHTTPCode(err)
			return code, nil, mapped
		}
		items := make([]map[string]any, 0, len(response.GetTenants()))
		for _, item := range response.GetTenants() {
			items = append(items, map[string]any{"tenantCode": item.GetTenantCode(), "tenantName": item.GetTenantName()})
		}
		result := map[string]any{"status": response.GetStatus(), "serverTime": response.GetServerTime(), "tenants": items}
		if response.GetMessage() != "" {
			result["message"] = response.GetMessage()
		}
		return marshalMap(result)

	case http.MethodPost + " /api/v1/saas/tenants/validate":
		var input tenantValidateBody
		if err := json.Unmarshal(body, &input); err != nil {
			return 0, nil, err
		}
		request := &licencev1.TenantValidateRequest{
			LicenseNo: input.LicenseNo, TenantCode: input.TenantCode, Version: input.Version,
			Feature: input.Feature, Usage: input.Usage,
		}
		callCtx, cancel, err := this.invokeContext(ctx, licencev1.SaasRuntimeService_Validate_FullMethodName, request, withSign)
		if err != nil {
			return 0, nil, err
		}
		defer cancel()
		response, err := this.saas.Validate(callCtx, request)
		if err != nil {
			code, mapped := grpcHTTPCode(err)
			return code, nil, mapped
		}
		return marshalMap(tenantResponseMap(response))

	case http.MethodGet + " /api/v1/saas/tenants/current":
		parsed, err := url.ParseRequestURI(requestURI)
		if err != nil {
			return 0, nil, err
		}
		request := &licencev1.TenantCurrentRequest{
			LicenseNo: parsed.Query().Get("licenseNo"), TenantCode: parsed.Query().Get("tenantCode"),
		}
		callCtx, cancel, err := this.invokeContext(ctx, licencev1.SaasRuntimeService_Current_FullMethodName, request, withSign)
		if err != nil {
			return 0, nil, err
		}
		defer cancel()
		response, err := this.saas.Current(callCtx, request)
		if err != nil {
			code, mapped := grpcHTTPCode(err)
			return code, nil, mapped
		}
		return marshalMap(tenantResponseMap(response))
	case http.MethodPost + " /api/v1/pushback/configs":
		var input pushbackBody
		if err := json.Unmarshal(body, &input); err != nil {
			return 0, nil, err
		}
		request := &licencev1.ConfigPushbackPushRequest{
			TenantId: input.TenantID, Items: input.Items, ClientPushId: input.ClientPushID,
		}
		callCtx, cancel, err := this.invokeContext(ctx, licencev1.ConfigPushbackRuntimeService_Push_FullMethodName, request, withSign)
		if err != nil {
			return 0, nil, err
		}
		defer cancel()
		response, err := this.pushback.Push(callCtx, request)
		if err != nil {
			if code, mapped := grpcHTTPCode(err); mapped == nil {
				return code, nil, mapped // NotFound → 404 模糊语义
			}
			// 校验失败/签名闸门错误映射为对应 HTTP 状态码 + message，与 HTTP 侧错误分层一致
			if grpcStatus, ok := status.FromError(err); ok {
				switch grpcStatus.Code() {
				case codes.InvalidArgument:
					raw, marshalErr := json.Marshal(map[string]any{"message": grpcStatus.Message()})
					if marshalErr != nil {
						return 0, nil, marshalErr
					}
					return http.StatusBadRequest, raw, nil
				case codes.Unauthenticated:
					return http.StatusUnauthorized, nil, nil
				}
			}
			return 0, nil, err
		}
		return marshalMap(map[string]any{
			"batch_id": response.GetBatchId(), "created": response.GetCreated(), "updated": response.GetUpdated(),
			"deleted": response.GetDeleted(), "unchanged": response.GetUnchanged(), "pushed_at": response.GetPushedAt(),
		})
	case http.MethodPost + " /api/v1/pushback/config-definitions":
		var input pushbackDefinitionsBody
		if err := json.Unmarshal(body, &input); err != nil {
			return 0, nil, err
		}
		groups := make([]*licencev1.ConfigDefinitionGroup, 0, len(input.Groups))
		for _, group := range input.Groups {
			groups = append(groups, &licencev1.ConfigDefinitionGroup{
				Name: group.Name, Label: group.Label, LabelEn: group.LabelEn,
				Icon: group.Icon, Sort: int32(group.Sort), Parent: group.Parent,
			})
		}
		configs := make([]*licencev1.ConfigDefinitionItem, 0, len(input.Configs))
		for _, item := range input.Configs {
			configs = append(configs, &licencev1.ConfigDefinitionItem{
				Key: item.Key, Label: item.Label, Type: item.Type, GroupPath: item.GroupPath,
				Options: rawJSONText(item.Options), Rules: rawJSONText(item.Rules),
				Placeholder: item.Placeholder, Remark: item.Remark, DefaultValue: item.DefaultValue,
				Sensitive: item.Sensitive, Sort: int32(item.Sort),
			})
		}
		request := &licencev1.ConfigPushbackDefinitionsRequest{
			Groups: groups, Configs: configs, ClientPushId: input.ClientPushID,
		}
		callCtx, cancel, err := this.invokeContext(ctx, licencev1.ConfigPushbackRuntimeService_PushDefinitions_FullMethodName, request, withSign)
		if err != nil {
			return 0, nil, err
		}
		defer cancel()
		response, err := this.pushback.PushDefinitions(callCtx, request)
		if err != nil {
			if code, mapped := grpcHTTPCode(err); mapped == nil {
				return code, nil, mapped // NotFound → 404 模糊语义
			}
			// 开关闸门/校验失败/签名错误映射为对应 HTTP 状态码 + message，与 HTTP 侧错误分层一致；
			// gRPC status 只能携带汇总 message，逐条 errors 明细以 HTTP 响应为准
			if grpcStatus, ok := status.FromError(err); ok {
				switch grpcStatus.Code() {
				case codes.InvalidArgument:
					raw, marshalErr := json.Marshal(map[string]any{"message": grpcStatus.Message()})
					if marshalErr != nil {
						return 0, nil, marshalErr
					}
					return http.StatusBadRequest, raw, nil
				case codes.PermissionDenied:
					raw, marshalErr := json.Marshal(map[string]any{"message": grpcStatus.Message()})
					if marshalErr != nil {
						return 0, nil, marshalErr
					}
					return http.StatusForbidden, raw, nil
				case codes.Unauthenticated:
					return http.StatusUnauthorized, nil, nil
				}
			}
			return 0, nil, err
		}
		return marshalMap(map[string]any{
			"batch_id":  response.GetBatchId(),
			"groups":    definitionDiffStatsMap(response.GetGroups()),
			"configs":   definitionDiffStatsMap(response.GetConfigs()),
			"pushed_at": response.GetPushedAt(),
		})
	}
	return this.roundTripStar(ctx, method, path, requestURI, body, withSign)
}

func updateReportMap(response *licencev1.UpdateReportResponse) map[string]any {
	result := map[string]any{"status": response.GetStatus(), "serverTime": response.GetServerTime()}
	if response.GetRecordNo() != "" {
		result["recordNo"] = response.GetRecordNo()
	}
	if response.GetMessage() != "" {
		result["message"] = response.GetMessage()
	}
	return result
}

func tenantResponseMap(response *licencev1.TenantResponse) map[string]any {
	result := map[string]any{"status": response.GetStatus(), "serverTime": response.GetServerTime()}
	if len(response.GetEnvelopeJson()) > 0 {
		result["envelope"] = json.RawMessage(response.GetEnvelopeJson())
	}
	if response.GetMessage() != "" {
		result["message"] = response.GetMessage()
	}
	return result
}

// definitionDiffStatsMap - proto diff 计数 → map（gRPC 分支回填与 HTTP 同构的响应体）
func definitionDiffStatsMap(stats *licencev1.ConfigPushbackDiffStats) map[string]any {

	if stats == nil {
		return map[string]any{"created": 0, "updated": 0, "deleted": 0, "unchanged": 0}
	}
	return map[string]any{
		"created": stats.GetCreated(), "updated": stats.GetUpdated(),
		"deleted": stats.GetDeleted(), "unchanged": stats.GetUnchanged(),
	}
}

func errorsNewUnsupported(method, requestURI string) error {
	return &unsupportedRuntimeRouteError{method: method, requestURI: requestURI}
}

type unsupportedRuntimeRouteError struct {
	method     string
	requestURI string
}

func (this *unsupportedRuntimeRouteError) Error() string {
	return "gRPC 运行面未映射请求：" + this.method + " " + this.requestURI
}

// ============================= gRPC 扩展传输（API 商城运行面） =============================

// apisInvokeBody - 通用调用请求体（镜像 apis 包 invokeBody 与 HTTP 侧 JSON：requestId 与凭证族
// 不进消息体，分别走 metadata x-request-id 与 x-license-*）。
type apisInvokeBody struct {
	Capability string         `json:"capability"`
	Action     string         `json:"action"`
	Params     map[string]any `json:"params"`
	ProductId  int64          `json:"productId"`
	Quantity   int64          `json:"quantity"`
}

// apisIPLocateBody - IP 定位 typed 请求体（能力/动作/计量数由服务端固定，客户端只上送 ip）
type apisIPLocateBody struct {
	Ip string `json:"ip"`
}

// apisMailSendBody - 邮件代发 typed 请求体（能力/动作/计量数由服务端固定：计量数 = 归一后收件人数，
// 客户端只上送收件人/主题/正文/正文类型；正文原样透传，客户端与传输层都不做模板替换）。
type apisMailSendBody struct {
	To      []string `json:"to"`
	Subject string   `json:"subject"`
	Content string   `json:"content"`
	Html    bool     `json:"html"`
}

// apisHolidayCheckBody - 法定节假日单日判定 typed 请求体（能力/动作/计量数由服务端固定，
// 客户端只上送查询日期）。
type apisHolidayCheckBody struct {
	Date string `json:"date"`
}

// apisHolidayYearBody - 法定节假日整年安排 typed 请求体（能力/动作/计量数由服务端固定，
// 客户端只上送查询年份）。
type apisHolidayYearBody struct {
	Year int `json:"year"`
}

// apisRegionLookupBody - 行政区划按代码查询 typed 请求体（能力/动作/计量数由服务端固定，
// 客户端只上送区划代码）。
type apisRegionLookupBody struct {
	Code string `json:"code"`
}

// apisRegionChildrenBody - 行政区划下级列表 typed 请求体（能力/动作/计量数由服务端固定，
// 客户端只上送上级区划代码，空串 = 全国省级列表）。
type apisRegionChildrenBody struct {
	ParentCode string `json:"parentCode"`
}

// apisRegionSearchBody - 行政区划关键词搜索 typed 请求体（能力/动作/计量数由服务端固定，
// 客户端只上送关键词/层级筛选/返回条数）。
type apisRegionSearchBody struct {
	Keyword string `json:"keyword"`
	Level   int    `json:"level"`
	Limit   int    `json:"limit"`
}

// apisCreateAtQuery - Usage 的 createAt 数组参数解析（平台约定 key[]=v 重复键，
// 与 apis 包 usageQuery / admin 子包 toQuery 的序列化口径一致）。
// 非法文本由 cast 归一为 0（服务端对 0/单侧值按不限处理），此处只做转换不做校验。
func apisCreateAtQuery(query url.Values) []int64 {

	values := query["createAt[]"]
	if len(values) == 0 {
		return nil
	}
	result := make([]int64, 0, len(values))
	for _, value := range values {
		result = append(result, cast.ToInt64(value))
	}
	return result
}

// apisEnvelope - API 商城成功信封：{code:0, msg:"ok", data:…}，与 HTTP 侧
// app/api/control/apis-runtime.go 的 runtimeJSON/usageJSON 信封同形（04 §2.3）。
func apisEnvelope(data map[string]any) (int, []byte, error) {
	return marshalMap(map[string]any{"code": 0, "msg": "ok", "data": data})
}

// apisFailureEnvelope - gRPC 业务错误 → 与 HTTP 失败信封同形的 JSON 字节 + HTTP 等价状态码。
//
// 业务码以 errdetails.ErrorInfo.Reason 为准（服务端逐字等于 ServiceError.Code，04 §2.4）；
// detail 取 ErrorInfo.Metadata（服务端已把结构化明细扁平化为字符串，键名与 HTTP detail 一致）。
// 服务端未挂 ErrorInfo 时按 gRPC status code 反推业务码（映射表反转），Unknown/Internal 等
// 一律 INTERNAL_ERROR——使 apis 包的单一解析点在双协议下看到完全同一形态。
//
// 例外（错误分层跨协议一致，不伪装业务码）：Canceled / DeadlineExceeded / Unavailable 属
// 客户端取消与传输层故障——HTTP 侧同场景返回的是传输错误而非信封，故此处原样透传：
//   - Canceled / DeadlineExceeded 归一为 context.Canceled / context.DeadlineExceeded 语义
//     （grpc 的 *status.Error 不实现 Is(context.Canceled)，需显式还原，调用方才能区分
//     「我取消了/超时了」与「服务端拒绝」）；
//   - Unavailable 直接透传（拨号失败/连接中断，等价 HTTP 侧的连接错误）。
func apisFailureEnvelope(err error) (int, []byte, error) {

	grpcStatus := status.Convert(err)
	switch grpcStatus.Code() {
	case codes.Canceled:
		return 0, nil, fmt.Errorf("apis: 调用已取消：%w", context.Canceled)
	case codes.DeadlineExceeded:
		return 0, nil, fmt.Errorf("apis: 调用已超时：%w", context.DeadlineExceeded)
	case codes.Unavailable:
		return 0, nil, err
	}
	code := apisCodeByGRPCStatus(grpcStatus.Code())
	detail := map[string]any{}
	for _, item := range grpcStatus.Details() {
		info, ok := item.(*errdetails.ErrorInfo)
		if !ok {
			continue
		}
		if info.GetReason() != "" {
			code = info.GetReason()
		}
		for key, value := range info.GetMetadata() {
			detail[key] = value
		}
		break
	}
	body := map[string]any{"code": code, "msg": grpcStatus.Message()}
	if len(detail) > 0 {
		body["detail"] = detail
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return 0, nil, err
	}
	return apis.HTTPStatusByCode(code), raw, nil
}

// apisCodeByGRPCStatus - gRPC status code → 业务码（04 §2.4 映射表反转，仅用于服务端未挂
// ErrorInfo.Reason 的降级场景；正常平台响应恒挂 ErrorInfo，不走此路径）。同族多码取代表：
// PermissionDenied→FORBIDDEN（NO_ENTITLEMENT 同族）、FailedPrecondition→INVALID_STATE
// （ACCOUNT_FROZEN/CONFLICT 同族）、ResourceExhausted→QUOTA_EXCEEDED（余额/速率/限额同族）。
// 同族 status 折叠时 HTTPStatus 一并折叠为族代表值（由族代表业务码查 04 §2.4 表得到：
// ResourceExhausted 家族的真实 402/403/429 一律合成 403，FailedPrecondition 家族合成 409，
// Internal 家族的真实 502 合成 500）——仅此降级路径可见，正常路径 HTTPStatus 取 Reason 对应值。
// 注：Canceled/DeadlineExceeded/Unavailable 不在此表内——它们在 apisFailureEnvelope 已原样透传。
func apisCodeByGRPCStatus(code codes.Code) string {

	switch code {
	case codes.InvalidArgument:
		return apis.ErrorCodeInvalidArgument
	case codes.Unauthenticated:
		return apis.ErrorCodeUnauthorized
	case codes.PermissionDenied:
		return apis.ErrorCodeForbidden
	case codes.FailedPrecondition:
		return apis.ErrorCodeInvalidState
	case codes.ResourceExhausted:
		return apis.ErrorCodeQuotaExceeded
	case codes.NotFound:
		return apis.ErrorCodeNotFound
	default:
		return apis.ErrorCodeInternal
	}
}

// apisInvokeData - InvokeResponse → 信封 data（{result, receipt}；result 为能力出参对象，
// nil 保持 null，与 HTTP 侧 result 同源）。
func apisInvokeData(response *apisv1.InvokeResponse) map[string]any {

	data := map[string]any{"result": nil}
	if response.GetResult() != nil {
		data["result"] = response.GetResult().AsMap()
	}
	data["receipt"] = apisReceiptMap(response.GetReceipt())
	return data
}

// apisIPLocateData - IPLocateResponse → 信封 data（{result, receipt}，字段与 HTTP data.result 逐一对应）。
func apisIPLocateData(response *apisv1.IPLocateResponse) map[string]any {

	data := map[string]any{"result": nil, "receipt": apisReceiptMap(response.GetReceipt())}
	if result := response.GetResult(); result != nil {
		data["result"] = map[string]any{
			"ip": result.GetIp(), "nation": result.GetNation(), "province": result.GetProvince(),
			"city": result.GetCity(), "adcode": result.GetAdcode(), "rectangle": result.GetRectangle(),
			"isp": result.GetIsp(), "source": result.GetSource(),
			"cacheHit": result.GetCacheHit(), "stale": result.GetStale(),
		}
	}
	return data
}

// apisMailSendData - MailSendResponse → 信封 data（{result, receipt}，字段与 HTTP data.result
// 逐一对应：sent / recipients / subject；recipients 为空时保持 nil，与 HTTP 侧 nil slice 同形）。
func apisMailSendData(response *apisv1.MailSendResponse) map[string]any {

	data := map[string]any{"result": nil, "receipt": apisReceiptMap(response.GetReceipt())}
	if result := response.GetResult(); result != nil {
		data["result"] = map[string]any{
			"sent": result.GetSent(), "recipients": result.GetRecipients(), "subject": result.GetSubject(),
		}
	}
	return data
}

// apisHolidayCheckData - HolidayCheckResponse → 信封 data（{result, receipt}，字段与 HTTP data.result 逐一对应）。
func apisHolidayCheckData(response *apisv1.HolidayCheckResponse) map[string]any {

	data := map[string]any{"result": nil, "receipt": apisReceiptMap(response.GetReceipt())}
	if result := response.GetResult(); result != nil {
		data["result"] = map[string]any{
			"date": result.GetDate(), "year": result.GetYear(), "weekday": result.GetWeekday(),
			"isHoliday": result.GetIsHoliday(), "isWorkday": result.GetIsWorkday(),
			"name": result.GetName(), "cacheHit": result.GetCacheHit(),
		}
	}
	return data
}

// apisHolidayYearData - HolidayYearResponse → 信封 data（{result, receipt}，字段与 HTTP data.result
// 逐一对应：year / holidays / workdays / cacheHit；区间列表逐字段映射 name/startDate/endDate/days，
// 空列表保持空数组 []，与 HTTP 侧 Provider 出参（非 nil 空切片）序列化结果同形）。
func apisHolidayYearData(response *apisv1.HolidayYearResponse) map[string]any {

	data := map[string]any{"result": nil, "receipt": apisReceiptMap(response.GetReceipt())}
	if result := response.GetResult(); result != nil {
		data["result"] = map[string]any{
			"year":     result.GetYear(),
			"holidays": apisHolidayPeriodsData(result.GetHolidays()),
			"workdays": apisHolidayPeriodsData(result.GetWorkdays()),
			"cacheHit": result.GetCacheHit(),
		}
	}
	return data
}

// apisHolidayPeriodsData - repeated HolidayPeriod → JSON 数组（空列表返回空数组而非 null）。
func apisHolidayPeriodsData(periods []*apisv1.HolidayPeriod) []map[string]any {
	items := make([]map[string]any, 0, len(periods))
	for _, period := range periods {
		items = append(items, map[string]any{
			"name": period.GetName(), "startDate": period.GetStartDate(),
			"endDate": period.GetEndDate(), "days": period.GetDays(),
		})
	}
	return items
}

// apisRegionLookupData - RegionLookupResponse → 信封 data（{result, receipt}，字段与 HTTP data.result
// 逐一对应：result.region + result.path；path 空列表保持空数组 []，与 HTTP 侧 Provider 出参同形）。
func apisRegionLookupData(response *apisv1.RegionLookupResponse) map[string]any {

	data := map[string]any{"result": nil, "receipt": apisReceiptMap(response.GetReceipt())}
	if result := response.GetResult(); result != nil {
		data["result"] = map[string]any{
			"region": apisRegionViewData(result.GetRegion()),
			"path":   apisRegionViewsData(result.GetPath()),
		}
	}
	return data
}

// apisRegionChildrenData - RegionChildrenResponse → 信封 data（{result, receipt}，字段与 HTTP
// data.result 逐一对应：parent（查询全国时为 null）/ level / regions（空列表保持空数组 []））。
func apisRegionChildrenData(response *apisv1.RegionChildrenResponse) map[string]any {

	data := map[string]any{"result": nil, "receipt": apisReceiptMap(response.GetReceipt())}
	if result := response.GetResult(); result != nil {
		var parent any
		if result.GetParent() != nil {
			parent = apisRegionViewData(result.GetParent())
		}
		data["result"] = map[string]any{
			"parent":  parent,
			"level":   result.GetLevel(),
			"regions": apisRegionViewsData(result.GetRegions()),
		}
	}
	return data
}

// apisRegionSearchData - RegionSearchResponse → 信封 data（{result, receipt}，字段与 HTTP data.result
// 逐一对应：keyword / level / truncated / regions（空列表保持空数组 []））。
func apisRegionSearchData(response *apisv1.RegionSearchResponse) map[string]any {

	data := map[string]any{"result": nil, "receipt": apisReceiptMap(response.GetReceipt())}
	if result := response.GetResult(); result != nil {
		data["result"] = map[string]any{
			"keyword": result.GetKeyword(), "level": result.GetLevel(),
			"truncated": result.GetTruncated(), "regions": apisRegionViewsData(result.GetRegions()),
		}
	}
	return data
}

// apisRegionViewData - RegionView → JSON 对象（字段与 HTTP 侧 Provider RegionView 逐字对齐；
// nil 归一为空节点，保持与 HTTP 侧非空结构同形）。
func apisRegionViewData(view *apisv1.RegionView) map[string]any {
	if view == nil {
		return map[string]any{}
	}
	return map[string]any{
		"code": view.GetCode(), "name": view.GetName(), "level": view.GetLevel(),
		"levelName": view.GetLevelName(), "parentCode": view.GetParentCode(),
		"urbanRuralCode": view.GetUrbanRuralCode(), "urbanRuralName": view.GetUrbanRuralName(),
	}
}

// apisRegionViewsData - repeated RegionView → JSON 数组（空列表返回空数组而非 null）。
func apisRegionViewsData(views []*apisv1.RegionView) []map[string]any {
	items := make([]map[string]any, 0, len(views))
	for _, view := range views {
		items = append(items, apisRegionViewData(view))
	}
	return items
}

// apisUsageData - UsageResponse → 信封 data（{records, count, page}，04 §2.3 只读分页信封）。
// records 为空时保持 nil（JSON null，与 HTTP 侧空结果 nil slice 同形）。
func apisUsageData(response *apisv1.UsageResponse) map[string]any {

	data := map[string]any{"count": response.GetCount(), "page": response.GetPage()}
	if records := response.GetRecords(); len(records) > 0 {
		items := make([]map[string]any, 0, len(records))
		for _, record := range records {
			items = append(items, map[string]any{
				"id": record.GetId(), "requestId": record.GetRequestId(), "userId": record.GetUserId(),
				"capability": record.GetCapability(), "productId": record.GetProductId(),
				"activationNo": record.GetActivationNo(), "subId": record.GetSubId(),
				"quantity": record.GetQuantity(), "chargeMode": record.GetChargeMode(),
				"cacheHit": record.GetCacheHit(), "amount": record.GetAmount(), "result": record.GetResult(),
				"upstreamMs": record.GetUpstreamMs(), "createAt": record.GetCreateAt(),
				"asset": record.GetAsset(), "pointsAmount": record.GetPointsAmount(),
				"listAmount": record.GetListAmount(),
			})
		}
		data["records"] = items
	} else {
		data["records"] = nil
	}
	return data
}

// apisAccountData - AccountResponse → 信封 data（{balance, frozen, pointsBalance, pointsFrozen, status, avatar}，
// 只读查询无 receipt；字段与 HTTP 侧信封 data 本体逐一对应）。
func apisAccountData(response *apisv1.AccountResponse) map[string]any {

	return map[string]any{
		"balance": response.GetBalance(), "frozen": response.GetFrozen(),
		"pointsBalance": response.GetPointsBalance(), "pointsFrozen": response.GetPointsFrozen(),
		"status": response.GetStatus(), "avatar": response.GetAvatar(),
	}
}

// apisProductsData - ProductsResponse → 信封 data（{products:[…]}，只读查询无 receipt；
// 字段与 HTTP 侧信封 data 本体逐一对应，空列表返回空数组而非 null）。
func apisProductsData(response *apisv1.ProductsResponse) map[string]any {

	products := make([]map[string]any, 0, len(response.GetProducts()))
	for _, item := range response.GetProducts() {
		products = append(products, map[string]any{
			"productId": item.GetProductId(), "productNo": item.GetProductNo(),
			"capability": item.GetCapability(), "name": item.GetName(), "status": item.GetStatus(),
			"meterUnit": item.GetMeterUnit(), "meteredPrice": item.GetMeteredPrice(),
			"pointsDeduct": item.GetPointsDeduct(), "pointsPrice": item.GetPointsPrice(),
			"freeDailyQuota": item.GetFreeDailyQuota(), "freeMonthlyQuota": item.GetFreeMonthlyQuota(),
			"trialQuota": item.GetTrialQuota(), "cacheDiscount": int(item.GetCacheDiscount()),
		})
	}
	return map[string]any{"products": products}
}

// apisUsageSummaryData - UsageSummaryResponse → 信封 data 本体（{range, totals, days, capabilities,
// chargeModes, todayRealtime}，只读查询无 receipt；字段与 HTTP 侧信封 data 本体逐一对应，
// 空列表返回空数组而非 null）。
func apisUsageSummaryData(response *apisv1.UsageSummaryResponse) map[string]any {

	totals := response.GetTotals()
	summaryTotals := map[string]any{}
	if totals != nil {
		summaryTotals = map[string]any{
			"quantity": totals.GetQuantity(), "amount": totals.GetAmount(),
			"successCount": totals.GetSuccessCount(), "rejectCount": totals.GetRejectCount(),
			"errorCount":       totals.GetErrorCount(),
			"cacheHitQuantity": totals.GetCacheHitQuantity(), "cacheMissQuantity": totals.GetCacheMissQuantity(),
			"listAmount": totals.GetListAmount(), "savedAmount": totals.GetSavedAmount(),
			"pointsAmount": totals.GetPointsAmount(),
		}
	}
	days := make([]map[string]any, 0, len(response.GetDays()))
	for _, day := range response.GetDays() {
		// 当日能力分布保持 nil 语义（HTTP 侧零值日为 JSON null，解码后同为 nil，跨协议逐字段一致）
		var dayCaps []map[string]any
		if day.GetCapabilities() != nil {
			dayCaps = apisUsageSummaryGroupsData(day.GetCapabilities())
		}
		days = append(days, map[string]any{
			"statDate": day.GetStatDate(), "quantity": day.GetQuantity(), "amount": day.GetAmount(),
			"successCount": day.GetSuccessCount(), "rejectCount": day.GetRejectCount(),
			"errorCount": day.GetErrorCount(), "cacheHitQuantity": day.GetCacheHitQuantity(),
			"listAmount": day.GetListAmount(), "savedAmount": day.GetSavedAmount(),
			"pointsAmount": day.GetPointsAmount(), "capabilities": dayCaps,
		})
	}
	return map[string]any{
		"range":         response.GetRange(),
		"totals":        summaryTotals,
		"days":          days,
		"capabilities":  apisUsageSummaryGroupsData(response.GetCapabilities()),
		"chargeModes":   apisUsageSummaryGroupsData(response.GetChargeModes()),
		"todayRealtime": apisUsageSummaryGroupsData(response.GetTodayRealtime()),
	}
}

// apisUsageSummaryGroupsData - repeated UsageSummaryGroup → JSON 数组（空列表返回空数组而非 null）。
func apisUsageSummaryGroupsData(groups []*apisv1.UsageSummaryGroup) []map[string]any {

	items := make([]map[string]any, 0, len(groups))
	for _, group := range groups {
		items = append(items, map[string]any{
			"key": group.GetKey(), "quantity": group.GetQuantity(), "amount": group.GetAmount(),
			"pointsAmount": group.GetPointsAmount(),
		})
	}
	return items
}

// apisBillData - Bill → 信封 records 元素 / take 的 data 本体（字段与 HTTP 侧 ApisBill JSON 逐一对应）。
func apisBillData(bill *apisv1.Bill) map[string]any {
	if bill == nil {
		return map[string]any{}
	}
	return map[string]any{
		"id": bill.GetId(), "billNo": bill.GetBillNo(), "userId": bill.GetUserId(),
		"billType": bill.GetBillType(), "periodStart": bill.GetPeriodStart(), "periodEnd": bill.GetPeriodEnd(),
		"subId": bill.GetSubId(), "orderNo": bill.GetOrderNo(),
		"totalQuantity": bill.GetTotalQuantity(), "totalAmount": bill.GetTotalAmount(),
		"detail": bill.GetDetail(), "status": bill.GetStatus(), "createAt": bill.GetCreateAt(),
	}
}

// apisBillsData - BillsResponse → 信封 data（{records, count, page}，04 §2.3 只读分页信封；
// records 为空时保持空数组而非 null——账单分页空结果与「有数据」语义区分明确）。
func apisBillsData(response *apisv1.BillsResponse) map[string]any {

	records := make([]map[string]any, 0, len(response.GetRecords()))
	for _, bill := range response.GetRecords() {
		records = append(records, apisBillData(bill))
	}
	return map[string]any{"records": records, "count": response.GetCount(), "page": response.GetPage()}
}

// apisBillTakeData - BillTakeResponse → 信封 data 本体（账单行字段与 HTTP 侧逐一对应）。
func apisBillTakeData(response *apisv1.BillTakeResponse) map[string]any {
	return apisBillData(response.GetBill())
}

// apisSignInStatusData - SignInStatusResponse → 信封 data（{enabled, todaySigned, streak, cycleTotal,
// cycleDay, streakBonusAt, streakBonusPoints, todayPoints, nextPoints, totalDays, totalPoints, weekDays}）。账号维自助端点
// 不计量、无 receipt，字段与 HTTP 侧信封 data 本体逐一对应（int32 直接放，JSON 同为数字）。
func apisSignInStatusData(response *apisv1.SignInStatusResponse) map[string]any {

	weekDays := make([]map[string]any, 0, len(response.GetWeekDays()))
	for _, day := range response.GetWeekDays() {
		weekDays = append(weekDays, map[string]any{
			"day": int(day.GetDay()), "date": day.GetDate(),
			"signed": day.GetSigned(), "points": day.GetPoints(),
		})
	}

	return map[string]any{
		"enabled": response.GetEnabled(), "todaySigned": response.GetTodaySigned(),
		"streak": int(response.GetStreak()), "cycleTotal": int(response.GetCycleTotal()),
		"cycleDay": int(response.GetCycleDay()), "streakBonusAt": int(response.GetStreakBonusAt()),
		"streakBonusPoints": response.GetStreakBonusPoints(),
		"todayPoints":       response.GetTodayPoints(), "nextPoints": response.GetNextPoints(),
		"totalDays": response.GetTotalDays(), "totalPoints": response.GetTotalPoints(),
		"weekDays": weekDays,
	}
}

// apisSignInCheckInData - SignInCheckInResponse → 信封 data（{signed, reason, points, streak,
// pointsBalance}）。账号维自助写不计量、无 receipt（08 指南例外段），字段与 HTTP 侧
// 信封 data 本体逐一对应。
func apisSignInCheckInData(response *apisv1.SignInCheckInResponse) map[string]any {

	return map[string]any{
		"signed": response.GetSigned(), "reason": response.GetReason(),
		"points": response.GetPoints(), "streak": int(response.GetStreak()),
		"pointsBalance": response.GetPointsBalance(),
	}
}

// apisReferralOverviewData - ReferralOverviewResponse → 信封 data（{inviteCode, directCount,
// totalCount, commission:{amount, points}}）。账号维自助端点不计量、无 receipt。
// 注意：proto 是 commission_amount / commission_points 两个扁平字段，而 HTTP 侧把返利
// 收在 commission 子对象里（与 apis.referral.Overview 的 json tag 逐字对齐），故此处
// 组合成嵌套对象，保证双协议下 data 形态完全一致。
func apisReferralOverviewData(response *apisv1.ReferralOverviewResponse) map[string]any {

	data := map[string]any{
		"inviteCode":  response.GetInviteCode(),
		"directCount": response.GetDirectCount(), "totalCount": response.GetTotalCount(),
		"commission": map[string]any{
			"amount": response.GetCommissionAmount(), "points": response.GetCommissionPoints(),
		},
	}
	if marketing := response.GetMarketing(); marketing != nil {
		data["marketing"] = apisMarketingSummaryData(marketing)
	}
	return data
}

// apisMarketingSummaryData - proto MarketingSummary → 信封 data.marketing（字段名与 HTTP JSON 逐字对齐）。
func apisMarketingSummaryData(summary *apisv1.MarketingSummary) map[string]any {

	data := map[string]any{
		"planName": summary.GetPlanName(), "endAt": summary.GetEndAt(),
	}
	if first := summary.GetFirstInvite(); first != nil {
		data["firstInvite"] = map[string]any{
			"inviterRewardType": first.GetInviterRewardType(), "inviterValue": first.GetInviterValue(),
			"buyerGiftType": first.GetBuyerGiftType(), "buyerGiftValue": first.GetBuyerGiftValue(),
			"stackReferral": first.GetStackReferral(),
		}
	}
	if referral := summary.GetReferral(); referral != nil {
		item := map[string]any{"rewardType": referral.GetRewardType()}
		if scene := referral.GetPurchase(); scene != nil {
			item["purchase"] = apisMarketingReferralSceneData(scene)
		}
		if scene := referral.GetRenew(); scene != nil {
			item["renew"] = apisMarketingReferralSceneData(scene)
		}
		if scene := referral.GetUpgrade(); scene != nil {
			item["upgrade"] = apisMarketingReferralSceneData(scene)
		}
		data["referral"] = item
	}
	if buyer := summary.GetBuyer(); buyer != nil {
		data["buyer"] = apisMarketingBuyerData(buyer)
	}
	if gift := summary.GetGift(); gift != nil {
		tiers := make([]map[string]any, 0, len(gift.GetTiers()))
		for _, tier := range gift.GetTiers() {
			tiers = append(tiers, map[string]any{"threshold": tier.GetThreshold(), "points": tier.GetPoints()})
		}
		data["gift"] = map[string]any{"tiers": tiers}
	}
	return data
}

// apisMarketingBuyerData - proto MarketingBuyer → HTTP 同形 buyer 对象（自购回馈）。
func apisMarketingBuyerData(buyer *apisv1.MarketingBuyer) map[string]any {

	item := map[string]any{"rewardType": buyer.GetRewardType()}
	if scene := buyer.GetPurchase(); scene != nil {
		item["purchase"] = apisMarketingBuyerSceneData(scene)
	}
	if scene := buyer.GetRenew(); scene != nil {
		item["renew"] = apisMarketingBuyerSceneData(scene)
	}
	if scene := buyer.GetUpgrade(); scene != nil {
		item["upgrade"] = apisMarketingBuyerSceneData(scene)
	}
	return item
}

// apisReferralPosterData - ReferralPosterResponse → 信封 data（{inviteCode, project, benefits?}）。
// 账号维自助端点不计量、无 receipt；project 恒输出，benefits 无方案时省略（与 HTTP omitempty 对齐）。
func apisReferralPosterData(response *apisv1.ReferralPosterResponse) map[string]any {

	data := map[string]any{"inviteCode": response.GetInviteCode()}
	project := response.GetProject()
	if project == nil {
		project = &apisv1.ReferralProject{}
	}
	data["project"] = map[string]any{
		"projectId": project.GetProjectId(), "projectNo": project.GetProjectNo(),
		"projectName": project.GetProjectName(),
	}
	if benefits := response.GetBenefits(); benefits != nil {
		item := map[string]any{"endAt": benefits.GetEndAt()}
		if gift := benefits.GetFirstPurchaseGift(); gift != nil {
			item["firstPurchaseGift"] = map[string]any{"asset": gift.GetAsset(), "value": gift.GetValue()}
		}
		if buyer := benefits.GetBuyerRebate(); buyer != nil {
			item["buyerRebate"] = apisMarketingBuyerData(buyer)
		}
		if tiers := benefits.GetGiftTiers(); len(tiers) > 0 {
			list := make([]map[string]any, 0, len(tiers))
			for _, tier := range tiers {
				list = append(list, map[string]any{"threshold": tier.GetThreshold(), "points": tier.GetPoints()})
			}
			item["giftTiers"] = list
		}
		data["benefits"] = item
	}
	return data
}

// apisMarketingReferralSceneData - proto MarketingReferralScene → HTTP 同形 scene 对象。
func apisMarketingReferralSceneData(scene *apisv1.MarketingReferralScene) map[string]any {

	levels := make([]map[string]any, 0, len(scene.GetLevels()))
	for _, level := range scene.GetLevels() {
		levels = append(levels, map[string]any{"level": int(level.GetLevel()), "rate": level.GetRate()})
	}
	return map[string]any{"maxLevel": int(scene.GetMaxLevel()), "levels": levels}
}

// apisMarketingBuyerSceneData - proto MarketingBuyerScene → HTTP 同形 scene 对象。
func apisMarketingBuyerSceneData(scene *apisv1.MarketingBuyerScene) map[string]any {

	return map[string]any{"mode": scene.GetMode(), "rate": scene.GetRate(), "value": scene.GetValue()}
}

// apisReferralEnsureCodeData - ReferralEnsureCodeResponse → 信封 data（{code, created}）。
// 账号维自助写不计量、无 receipt（08 指南例外段），字段与 HTTP 侧信封 data 本体逐一对应。
func apisReferralEnsureCodeData(response *apisv1.ReferralEnsureCodeResponse) map[string]any {

	return map[string]any{
		"code": response.GetCode(), "created": response.GetCreated(),
	}
}

// apisReceiptMap - 计量回执 → 信封 data.receipt（8 字段恒全量输出，与 HTTP 侧 Receipt 结构

// apisReceiptMap - 计量回执 → 信封 data.receipt（8 字段恒全量输出，与 HTTP 侧 Receipt 结构
// 无 omitempty 的序列化形态一致：回执是计费的客户侧凭证，字段缺失即对账歧义）。
func apisReceiptMap(receipt *apisv1.Receipt) map[string]any {

	if receipt == nil {
		return nil
	}
	return map[string]any{
		"requestId": receipt.GetRequestId(), "chargeMode": receipt.GetChargeMode(),
		"cacheHit": receipt.GetCacheHit(), "quantity": receipt.GetQuantity(),
		"amount": receipt.GetAmount(), "quotaRemaining": receipt.GetQuotaRemaining(),
		"balanceAfter": receipt.GetBalanceAfter(), "serverTime": receipt.GetServerTime(),
		"asset": receipt.GetAsset(), "pointsAmount": receipt.GetPointsAmount(),
	}
}

// ============================= gRPC 扩展传输（星链中枢运行面） =============================

// 星链 18 条 RPC 的传输绑定（proto/star/v1/protocol-matrix.yaml 第 2/3 列一一对应）：
// 业务语义在 runtime/star_*.go 只写一份（HTTP 同形 JSON 体），本段只做 proto ↔ 信封翻译；
// 失败经 starFailureEnvelope 合成与 HTTP 失败信封同形的 {code,msg,detail}（业务码取
// errdetails.ErrorInfo.Reason，与 licen-hub grpc/star/v1 的 serviceError 同口径）。

// starListPeersBody - 目录增量拉取请求体
type starListPeersBody struct {
	Since int64 `json:"since"`
}

// starPurchaseBody - 点数购入请求体
type starPurchaseBody struct {
	PurchaseNo string `json:"purchaseNo"`
	Points     int64  `json:"points"`
	AmountFen  int64  `json:"amountFen"`
	RateFen    int64  `json:"rateFen"`
}

// starGrantOutBody - 点数发放核销请求体
type starGrantOutBody struct {
	GrantNo    string `json:"grantNo"`
	Points     int64  `json:"points"`
	TargetNote string `json:"targetNote"`
}

// starOrderCreateBody - 投流单创建请求体
type starOrderCreateBody struct {
	PromoteNo          string `json:"promoteNo"`
	NoteOriginInstance string `json:"noteOriginInstance"`
	RemoteNoteId       string `json:"remoteNoteId"`
	FromInstanceId     string `json:"fromInstanceId"`
	Points             int64  `json:"points"`
	AmountFen          int64  `json:"amountFen"`
	TargetViews        int64  `json:"targetViews"`
}

// starOrderSettleBody - 投流结算请求体
type starOrderSettleBody struct {
	PromoteNo   string `json:"promoteNo"`
	DoneViews   int64  `json:"doneViews"`
	TargetViews int64  `json:"targetViews"`
	Reason      string `json:"reason"`
}

// starOrderCancelBody - 投流取消/退款请求体
type starOrderCancelBody struct {
	PromoteNo   string `json:"promoteNo"`
	RefundRatio int    `json:"refundRatio"`
	Reason      string `json:"reason"`
}

// starReportStatsBody - 投流阅读上报请求体
type starReportStatsBody struct {
	PromoteNo      string `json:"promoteNo"`
	FromInstanceId string `json:"fromInstanceId"`
	PeriodHour     int64  `json:"periodHour"`
	Views          int64  `json:"views"`
	UniqueViewers  int64  `json:"uniqueViewers"`
	Status         string `json:"status"`
}

// starReportOutcomeBody - 仲裁结果上报请求体
type starReportOutcomeBody struct {
	ReportNo         string `json:"reportNo"`
	FromInstanceId   string `json:"fromInstanceId"`
	TargetInstanceId string `json:"targetInstanceId"`
	RemoteNoteId     string `json:"remoteNoteId"`
	Reason           string `json:"reason"`
	Outcome          string `json:"outcome"`
	OutcomeAt        int64  `json:"outcomeAt"`
	ContentType      string `json:"contentType"`
}

// starEnvelope - 星链成功信封：{code:0, msg:"ok", data:…}（与 licen-hub star 运行面
// runtimeJSON 同形）；业务层只解析 data，Ack 内容不进信封（ack.code 非 0 的场景服务端
// 一律走 gRPC error，不会出现在成功响应里）。
func starEnvelope(data map[string]any) (int, []byte, error) {
	return marshalMap(map[string]any{"code": 0, "msg": "ok", "data": data})
}

// starFailureEnvelope - gRPC 业务错误 → 与 HTTP 失败信封同形的 JSON + HTTP 等价状态码。
// 口径与 apisFailureEnvelope 完全一致（业务码以 errdetails.ErrorInfo.Reason 为准，
// 未挂 ErrorInfo 时按 apisCodeByGRPCStatus 反推）；仅错误文本前缀为 star。
// Canceled / DeadlineExceeded / Unavailable 同样原样透传（客户端取消与传输故障不伪装业务码）。
func starFailureEnvelope(err error) (int, []byte, error) {

	grpcStatus := status.Convert(err)
	switch grpcStatus.Code() {
	case codes.Canceled:
		return 0, nil, fmt.Errorf("star: 调用已取消：%w", context.Canceled)
	case codes.DeadlineExceeded:
		return 0, nil, fmt.Errorf("star: 调用已超时：%w", context.DeadlineExceeded)
	case codes.Unavailable:
		return 0, nil, err
	}
	code := apisCodeByGRPCStatus(grpcStatus.Code())
	detail := map[string]any{}
	for _, item := range grpcStatus.Details() {
		info, ok := item.(*errdetails.ErrorInfo)
		if !ok {
			continue
		}
		if info.GetReason() != "" {
			code = info.GetReason()
		}
		for key, value := range info.GetMetadata() {
			detail[key] = value
		}
		break
	}
	body := map[string]any{"code": code, "msg": grpcStatus.Message()}
	if len(detail) > 0 {
		body["detail"] = detail
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return 0, nil, err
	}
	return apis.HTTPStatusByCode(code), raw, nil
}

// starPeerMap - 目录同伴 proto → 信封条目（camelCase 键与 HTTP 侧 PeerItem 逐字一致）
func starPeerMap(item *starv1.StarPeer) map[string]any {
	return map[string]any{
		"instanceId": item.GetInstanceId(), "name": item.GetName(), "endpoint": item.GetEndpoint(),
		"pubkey": item.GetPubkey(), "starStatus": item.GetStarStatus(), "trustScore": item.GetTrustScore(),
		"appVersion": item.GetAppVersion(), "lastBeatAt": item.GetLastBeatAt(),
	}
}

// starGlobalHotMap - 全网榜条目 proto → 信封条目（meta 为 JSON 原文透传）
func starGlobalHotMap(item *starv1.StarGlobalHotItem) map[string]any {
	row := map[string]any{
		"instanceId": item.GetInstanceId(), "remoteNoteId": item.GetRemoteNoteId(),
		"scoreNet": item.GetScoreNet(), "originUrl": item.GetOriginUrl(), "publishedAt": item.GetPublishedAt(),
	}
	if len(item.GetMeta()) > 0 {
		row["meta"] = json.RawMessage(item.GetMeta())
	}
	if len(item.GetEmbedding()) > 0 {
		row["embedding"] = item.GetEmbedding()
	}
	return row
}

// starSettleBillMap - 分账快照 proto → 信封 data（与 HTTP 侧 SettleBill 的 SDK 消费字段取交集）
func starSettleBillMap(bill *starv1.StarSettleBill) map[string]any {
	lines := make([]map[string]any, 0, len(bill.GetTargetLines()))
	for _, line := range bill.GetTargetLines() {
		lines = append(lines, map[string]any{
			"instanceId": line.GetInstanceId(), "fen": line.GetFen(), "views": line.GetViews(),
		})
	}
	return map[string]any{
		"settleNo": bill.GetSettleNo(), "amountFen": bill.GetAmountFen(), "refundFen": bill.GetRefundFen(),
		"sourceFen": bill.GetSourceFen(), "targetFen": bill.GetTargetFen(), "platformFen": bill.GetPlatformFen(),
		"targetLines": lines, "settledAt": bill.GetSettledAt(),
	}
}

// roundTripStar - 星链中枢运行面 gRPC 分支（RoundTrip → roundTripExtended → 本函数）。
func (this *grpcRuntimeTransport) roundTripStar(ctx context.Context, method, path, requestURI string, body []byte, withSign bool) (int, []byte, error) {
	switch method + " " + path {
	case http.MethodPost + " " + "/api/v1/star/directory/join":
		var input StarJoinInput
		if err := json.Unmarshal(body, &input); err != nil {
			return 0, nil, err
		}
		request := &starv1.StarJoinRequest{
			InstanceId: input.InstanceId, Name: input.Name, Endpoint: input.Endpoint,
			Pubkey: input.Pubkey, AppVersion: input.AppVersion,
		}
		callCtx, cancel, err := this.invokeContext(ctx, starv1.StarDirectoryService_Join_FullMethodName, request, withSign)
		if err != nil {
			return 0, nil, err
		}
		defer cancel()
		response, err := this.starDirectory.Join(callCtx, request)
		if err != nil {
			return starFailureEnvelope(err)
		}
		return starEnvelope(map[string]any{
			"starStatus": response.GetStarStatus(), "trustScore": response.GetTrustScore(), "since": response.GetSince(),
		})

	case http.MethodPost + " " + "/api/v1/star/directory/peers":
		var input starListPeersBody
		if err := json.Unmarshal(body, &input); err != nil {
			return 0, nil, err
		}
		request := &starv1.StarListPeersRequest{Since: input.Since}
		callCtx, cancel, err := this.invokeContext(ctx, starv1.StarDirectoryService_ListPeers_FullMethodName, request, withSign)
		if err != nil {
			return 0, nil, err
		}
		defer cancel()
		response, err := this.starDirectory.ListPeers(callCtx, request)
		if err != nil {
			return starFailureEnvelope(err)
		}
		peers := make([]map[string]any, 0, len(response.GetPeers()))
		for _, item := range response.GetPeers() {
			peers = append(peers, starPeerMap(item))
		}
		return starEnvelope(map[string]any{"peers": peers, "since": response.GetSince()})

	case http.MethodPost + " " + "/api/v1/star/index/push":
		var input starPushHotIndexBody
		if err := json.Unmarshal(body, &input); err != nil {
			return 0, nil, err
		}
		items := make([]*starv1.StarHotIndexItem, 0, len(input.Items))
		for _, item := range input.Items {
			items = append(items, &starv1.StarHotIndexItem{
				RemoteNoteId: item.RemoteNoteId, Percentile: int32(item.Percentile),
				Category: item.Category, Language: item.Language,
				Meta: item.Meta, Embedding: item.Embedding, PublishedAt: item.PublishedAt,
			})
		}
		request := &starv1.StarPushHotIndexRequest{InstanceId: input.InstanceId, Items: items}
		callCtx, cancel, err := this.invokeContext(ctx, starv1.StarIndexService_PushHotIndex_FullMethodName, request, withSign)
		if err != nil {
			return 0, nil, err
		}
		defer cancel()
		response, err := this.starIndex.PushHotIndex(callCtx, request)
		if err != nil {
			return starFailureEnvelope(err)
		}
		return starEnvelope(map[string]any{"accepted": response.GetAccepted()})

	case http.MethodPost + " " + "/api/v1/star/index/pull":
		var input StarPullGlobalHotInput
		if err := json.Unmarshal(body, &input); err != nil {
			return 0, nil, err
		}
		request := &starv1.StarPullGlobalHotRequest{
			TopK: int32(input.TopK), Category: input.Category, Language: input.Language,
		}
		callCtx, cancel, err := this.invokeContext(ctx, starv1.StarIndexService_PullGlobalHot_FullMethodName, request, withSign)
		if err != nil {
			return 0, nil, err
		}
		defer cancel()
		response, err := this.starIndex.PullGlobalHot(callCtx, request)
		if err != nil {
			return starFailureEnvelope(err)
		}
		items := make([]map[string]any, 0, len(response.GetItems()))
		for _, item := range response.GetItems() {
			items = append(items, starGlobalHotMap(item))
		}
		return starEnvelope(map[string]any{"items": items})

	case http.MethodPost + " " + "/api/v1/star/contents/push":
		var input starPushContentsBody
		if err := json.Unmarshal(body, &input); err != nil {
			return 0, nil, err
		}
		items := make([]*starv1.StarContentItem, 0, len(input.Items))
		for _, item := range input.Items {
			items = append(items, starContentItemProto(item))
		}
		request := &starv1.StarPushContentsRequest{InstanceId: input.InstanceId, ContentType: input.ContentType, Items: items}
		callCtx, cancel, err := this.invokeContext(ctx, starv1.StarContentService_PushContents_FullMethodName, request, withSign)
		if err != nil {
			return 0, nil, err
		}
		defer cancel()
		response, err := this.starContent.PushContents(callCtx, request)
		if err != nil {
			return starFailureEnvelope(err)
		}
		return starEnvelope(map[string]any{"accepted": response.GetAccepted()})

	case http.MethodPost + " " + "/api/v1/star/contents/pull":
		var input StarPullGlobalContentsInput
		if err := json.Unmarshal(body, &input); err != nil {
			return 0, nil, err
		}
		request := &starv1.StarPullGlobalContentsRequest{
			TopK: int32(input.TopK), Types: input.Types, Category: input.Category,
			Language: input.Language, NoteRatio: int32(input.NoteRatio),
		}
		callCtx, cancel, err := this.invokeContext(ctx, starv1.StarContentService_PullGlobalContents_FullMethodName, request, withSign)
		if err != nil {
			return 0, nil, err
		}
		defer cancel()
		response, err := this.starContent.PullGlobalContents(callCtx, request)
		if err != nil {
			return starFailureEnvelope(err)
		}
		items := make([]map[string]any, 0, len(response.GetItems()))
		for _, item := range response.GetItems() {
			items = append(items, starContentItemMap(item))
		}
		return starEnvelope(map[string]any{"items": items, "nextPullAt": response.GetNextPullAt()})

	case http.MethodPost + " " + "/api/v1/star/contents/route-snapshot":
		var input StarPullRouteSnapshotInput
		if err := json.Unmarshal(body, &input); err != nil {
			return 0, nil, err
		}
		request := &starv1.PullRouteSnapshotRequest{
			PageToken: input.PageToken, PageSize: int32(input.PageSize), KnownDigest: input.KnownDigest,
		}
		callCtx, cancel, err := this.invokeContext(ctx, starv1.StarContentService_PullRouteSnapshot_FullMethodName, request, withSign)
		if err != nil {
			return 0, nil, err
		}
		defer cancel()
		response, err := this.starContent.PullRouteSnapshot(callCtx, request)
		if err != nil {
			return starFailureEnvelope(err)
		}
		return starEnvelope(starRouteSnapshotMap(response))

	case http.MethodPost + " " + "/api/v1/star/contents/fetch":
		var input StarFetchContentInput
		if err := json.Unmarshal(body, &input); err != nil {
			return 0, nil, err
		}
		request := &starv1.StarFetchContentRequest{OriginInstanceId: input.OriginInstanceId, ContentType: input.ContentType, RemoteContentId: input.RemoteContentId}
		callCtx, cancel, err := this.invokeContext(ctx, starv1.StarContentService_FetchContent_FullMethodName, request, withSign)
		if err != nil {
			return 0, nil, err
		}
		defer cancel()
		response, err := this.starContent.FetchContent(callCtx, request)
		if err != nil {
			return starFailureEnvelope(err)
		}
		return starEnvelope(map[string]any{"item": starContentItemMap(response.GetItem())})

	case http.MethodPost + " " + "/api/v1/star/contents/report-stats":
		var input starReportContentStatsBody
		if err := json.Unmarshal(body, &input); err != nil {
			return 0, nil, err
		}
		items := make([]*starv1.StarContentStat, 0, len(input.Items))
		for _, item := range input.Items {
			items = append(items, &starv1.StarContentStat{
				OriginInstanceId: item.OriginInstanceId, ContentType: item.ContentType, RemoteContentId: item.RemoteContentId,
				PeriodHour: item.PeriodHour, ActiveUsers: item.ActiveUsers, Impressions: item.Impressions, Clicks: item.Clicks,
				DetailViews: item.DetailViews, Hides: item.Hides, Reports: item.Reports,
			})
		}
		request := &starv1.StarReportContentStatsRequest{ReporterInstanceId: input.ReporterInstanceId, Items: items}
		callCtx, cancel, err := this.invokeContext(ctx, starv1.StarContentService_ReportContentStats_FullMethodName, request, withSign)
		if err != nil {
			return 0, nil, err
		}
		defer cancel()
		response, err := this.starContent.ReportContentStats(callCtx, request)
		if err != nil {
			return starFailureEnvelope(err)
		}
		return starEnvelope(map[string]any{"accepted": response.GetAccepted()})

	case http.MethodPost + " " + "/api/v1/star/contents/report-submit":
		var input StarSubmitContentReportInput
		if err := json.Unmarshal(body, &input); err != nil {
			return 0, nil, err
		}
		request := &starv1.StarSubmitContentReportRequest{
			OriginInstanceId: input.OriginInstanceId, ContentType: input.ContentType, RemoteContentId: input.RemoteContentId,
			Reason: input.Reason, Detail: input.Detail, Evidence: input.Evidence, RequestId: input.RequestId,
		}
		callCtx, cancel, err := this.invokeContext(ctx, starv1.StarContentService_SubmitContentReport_FullMethodName, request, withSign)
		if err != nil {
			return 0, nil, err
		}
		defer cancel()
		response, err := this.starContent.SubmitContentReport(callCtx, request)
		if err != nil {
			return starFailureEnvelope(err)
		}
		return starEnvelope(map[string]any{"reportNo": response.GetReportNo()})

	case http.MethodPost + " " + "/api/v1/star/contents/report-pull":
		request := &starv1.StarPullContentReportsRequest{}
		callCtx, cancel, err := this.invokeContext(ctx, starv1.StarContentService_PullContentReports_FullMethodName, request, withSign)
		if err != nil {
			return 0, nil, err
		}
		defer cancel()
		response, err := this.starContent.PullContentReports(callCtx, request)
		if err != nil {
			return starFailureEnvelope(err)
		}
		items := make([]map[string]any, 0, len(response.GetItems()))
		for _, item := range response.GetItems() {
			items = append(items, starContentReportMap(item))
		}
		return starEnvelope(map[string]any{"items": items})

	case http.MethodPost + " " + "/api/v1/star/billing/purchase":
		var input starPurchaseBody
		if err := json.Unmarshal(body, &input); err != nil {
			return 0, nil, err
		}
		request := &starv1.StarCreditPurchaseRequest{
			PurchaseNo: input.PurchaseNo, Points: input.Points, AmountFen: input.AmountFen, RateFen: input.RateFen,
		}
		callCtx, cancel, err := this.invokeContext(ctx, starv1.StarBillingService_CreditPurchase_FullMethodName, request, withSign)
		if err != nil {
			return 0, nil, err
		}
		defer cancel()
		if _, err = this.starBilling.CreditPurchase(callCtx, request); err != nil {
			return starFailureEnvelope(err)
		}
		return starEnvelope(map[string]any{"purchaseNo": input.PurchaseNo})

	case http.MethodPost + " " + "/api/v1/star/billing/grant-out":
		var input starGrantOutBody
		if err := json.Unmarshal(body, &input); err != nil {
			return 0, nil, err
		}
		request := &starv1.StarCreditGrantOutRequest{
			GrantNo: input.GrantNo, Points: input.Points, TargetNote: input.TargetNote,
		}
		callCtx, cancel, err := this.invokeContext(ctx, starv1.StarBillingService_CreditGrantOut_FullMethodName, request, withSign)
		if err != nil {
			return 0, nil, err
		}
		defer cancel()
		response, err := this.starBilling.CreditGrantOut(callCtx, request)
		if err != nil {
			return starFailureEnvelope(err)
		}
		return starEnvelope(map[string]any{"balanceAfter": response.GetBalanceAfter()})

	case http.MethodPost + " " + "/api/v1/star/billing/order-create":
		var input starOrderCreateBody
		if err := json.Unmarshal(body, &input); err != nil {
			return 0, nil, err
		}
		request := &starv1.StarPromoteOrderCreateRequest{
			PromoteNo: input.PromoteNo, NoteOriginInstance: input.NoteOriginInstance,
			RemoteNoteId: input.RemoteNoteId, FromInstanceId: input.FromInstanceId,
			Points: input.Points, AmountFen: input.AmountFen, TargetViews: input.TargetViews,
		}
		callCtx, cancel, err := this.invokeContext(ctx, starv1.StarBillingService_PromoteOrderCreate_FullMethodName, request, withSign)
		if err != nil {
			return 0, nil, err
		}
		defer cancel()
		if _, err = this.starBilling.PromoteOrderCreate(callCtx, request); err != nil {
			return starFailureEnvelope(err)
		}
		return starEnvelope(map[string]any{"promoteNo": input.PromoteNo})

	case http.MethodPost + " " + "/api/v1/star/billing/order-settle":
		var input starOrderSettleBody
		if err := json.Unmarshal(body, &input); err != nil {
			return 0, nil, err
		}
		request := &starv1.StarPromoteOrderSettleRequest{
			PromoteNo: input.PromoteNo, DoneViews: input.DoneViews,
			TargetViews: input.TargetViews, Reason: input.Reason,
		}
		callCtx, cancel, err := this.invokeContext(ctx, starv1.StarBillingService_PromoteOrderSettle_FullMethodName, request, withSign)
		if err != nil {
			return 0, nil, err
		}
		defer cancel()
		response, err := this.starBilling.PromoteOrderSettle(callCtx, request)
		if err != nil {
			return starFailureEnvelope(err)
		}
		return starEnvelope(starSettleBillMap(response.GetBill()))

	case http.MethodPost + " " + "/api/v1/star/billing/order-cancel":
		var input starOrderCancelBody
		if err := json.Unmarshal(body, &input); err != nil {
			return 0, nil, err
		}
		request := &starv1.StarPromoteOrderCancelRequest{
			PromoteNo: input.PromoteNo, RefundRatio: int32(input.RefundRatio), Reason: input.Reason,
		}
		callCtx, cancel, err := this.invokeContext(ctx, starv1.StarBillingService_PromoteOrderCancel_FullMethodName, request, withSign)
		if err != nil {
			return 0, nil, err
		}
		defer cancel()
		response, err := this.starBilling.PromoteOrderCancel(callCtx, request)
		if err != nil {
			return starFailureEnvelope(err)
		}
		return starEnvelope(map[string]any{"refundFen": response.GetRefundFen()})

	case http.MethodPost + " " + "/api/v1/star/billing/report-stats":
		var input starReportStatsBody
		if err := json.Unmarshal(body, &input); err != nil {
			return 0, nil, err
		}
		request := &starv1.StarReportPromoteStatsRequest{
			PromoteNo: input.PromoteNo, FromInstanceId: input.FromInstanceId, PeriodHour: input.PeriodHour,
			Views: input.Views, UniqueViewers: input.UniqueViewers, Status: input.Status,
		}
		callCtx, cancel, err := this.invokeContext(ctx, starv1.StarBillingService_ReportPromoteStats_FullMethodName, request, withSign)
		if err != nil {
			return 0, nil, err
		}
		defer cancel()
		if _, err = this.starBilling.ReportPromoteStats(callCtx, request); err != nil {
			return starFailureEnvelope(err)
		}
		return starEnvelope(map[string]any{})

	case http.MethodPost + " " + "/api/v1/star/arbitration/report-outcome":
		var input starReportOutcomeBody
		if err := json.Unmarshal(body, &input); err != nil {
			return 0, nil, err
		}
		request := &starv1.StarReportOutcomeRequest{
			ReportNo: input.ReportNo, FromInstanceId: input.FromInstanceId,
			TargetInstanceId: input.TargetInstanceId, RemoteNoteId: input.RemoteNoteId,
			ContentType: input.ContentType, Reason: input.Reason, Outcome: input.Outcome, OutcomeAt: input.OutcomeAt,
		}
		callCtx, cancel, err := this.invokeContext(ctx, starv1.StarArbitrationService_ReportOutcome_FullMethodName, request, withSign)
		if err != nil {
			return 0, nil, err
		}
		defer cancel()
		if _, err = this.starArbitration.ReportOutcome(callCtx, request); err != nil {
			return starFailureEnvelope(err)
		}
		return starEnvelope(map[string]any{"reportNo": input.ReportNo})
	}
	return this.roundTripSuggestion(ctx, method, path, requestURI, body, withSign)
}

// ============================= gRPC 扩展传输（建议反馈运行面） =============================

// 套餐运行面 5 条 RPC 的传输绑定（proto/licence/v1/protocol-matrix.yaml 套餐段第 2/3 列一一对应）：
// 业务语义在 runtime/plan.go 只写一份（HTTP 同形 JSON 体），本段只做 proto ↔ 信封翻译；
// 失败经 planFailureEnvelope 合成与 HTTP 失败信封同形的 {code,msg,detail}（业务码取
// errdetails.ErrorInfo.Reason，与 licen-hub 服务端 serviceError 同口径）。
// 金额双协议一律 double 元；entitlements 为 JSON 原文 bytes 透传，不经 protobuf 重序列化。

// planOrderCreateBody - 套餐下单请求体（requestId 与凭证族的关系：体字段 + metadata 双通道同值）
type planOrderCreateBody struct {
	PlanCode   string `json:"planCode"`
	Billing    string `json:"billing"`
	RequestId  string `json:"requestId"`
	UseBalance bool   `json:"useBalance"`
	UsePoints  bool   `json:"usePoints"`
}

// planOrderNoBody - 查单/取消请求体
type planOrderNoBody struct {
	OrderNo string `json:"orderNo"`
}

// planEnvelope - 套餐运行面成功信封：{code:0, msg:"ok", data:…}（与 licen-hub 套餐运行面
// runtimeJSON 同形）；业务层只解析 data。
func planEnvelope(data map[string]any) (int, []byte, error) {
	return marshalMap(map[string]any{"code": 0, "msg": "ok", "data": data})
}

// planFailureEnvelope - gRPC 业务错误 → 与 HTTP 失败信封同形的 JSON + HTTP 等价状态码。
// 口径与 apisFailureEnvelope/starFailureEnvelope 完全一致（业务码以 errdetails.ErrorInfo.Reason
// 为准，未挂 ErrorInfo 时按 apisCodeByGRPCStatus 反推）；仅错误文本前缀为 plan。
// Canceled / DeadlineExceeded / Unavailable 同样原样透传（客户端取消与传输故障不伪装业务码）。
func planFailureEnvelope(err error) (int, []byte, error) {

	grpcStatus := status.Convert(err)
	switch grpcStatus.Code() {
	case codes.Canceled:
		return 0, nil, fmt.Errorf("plan: 调用已取消：%w", context.Canceled)
	case codes.DeadlineExceeded:
		return 0, nil, fmt.Errorf("plan: 调用已超时：%w", context.DeadlineExceeded)
	case codes.Unavailable:
		return 0, nil, err
	}
	code := apisCodeByGRPCStatus(grpcStatus.Code())
	detail := map[string]any{}
	for _, item := range grpcStatus.Details() {
		info, ok := item.(*errdetails.ErrorInfo)
		if !ok {
			continue
		}
		if info.GetReason() != "" {
			code = info.GetReason()
		}
		for key, value := range info.GetMetadata() {
			detail[key] = value
		}
		break
	}
	body := map[string]any{"code": code, "msg": grpcStatus.Message()}
	if len(detail) > 0 {
		body["detail"] = detail
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return 0, nil, err
	}
	return apis.HTTPStatusByCode(code), raw, nil
}

// planCatalogOptionMap - 计费选项 proto → 信封条目（camelCase 键与 HTTP 侧目录项逐字一致）
func planCatalogOptionMap(option *licencev1.PlanCatalogOption) map[string]any {
	return map[string]any{
		"billing": option.GetBilling(), "price": option.GetPrice(), "comparePrice": option.GetComparePrice(),
		"salePrice":   option.GetSalePrice(),
		"discountTag": option.GetDiscountTag(), "founderLeft": option.GetFounderLeft(),
		"creditAmount": option.GetCreditAmount(), "discountExpireAt": option.GetDiscountExpireAt(),
	}
}

// planCatalogItemMap - 目录项 proto → 信封条目（entitlements 为 JSON 原文透传，缺省补空对象）
func planCatalogItemMap(item *licencev1.PlanCatalogItem) map[string]any {

	options := make([]map[string]any, 0, len(item.GetOptions()))
	for _, option := range item.GetOptions() {
		options = append(options, planCatalogOptionMap(option))
	}
	var entitlements any = map[string]any{}
	if len(item.GetEntitlementsJson()) > 0 {
		entitlements = json.RawMessage(item.GetEntitlementsJson())
	}
	return map[string]any{
		"planCode": item.GetPlanCode(), "planName": item.GetPlanName(),
		"saleStatus": item.GetSaleStatus(), "grade": item.GetGrade(),
		"badge": item.GetBadge(), "summary": item.GetSummary(),
		"pointsDeductEnabled": item.GetPointsDeductEnabled(), "pointsDeductRate": item.GetPointsDeductRate(),
		"entitlements": entitlements, "options": options,
	}
}

// planCurrentSnapshotMap - 套餐快照 proto → HTTP 同形字段。
func planCurrentSnapshotMap(item *licencev1.PlanCurrentSnapshot) map[string]any {
	return map[string]any{
		"planCode": item.GetPlanCode(), "planName": item.GetPlanName(), "billing": item.GetBilling(),
		"validUntil": item.GetValidUntil(), "kind": item.GetKind(), "validFrom": item.GetValidFrom(),
		"planStatus": item.GetPlanStatus(), "graceDays": item.GetGraceDays(),
	}
}

// planOrderItemMap - 订单 proto → 信封条目（10 字段恒全量输出，与 HTTP 侧订单对象同形）
func planOrderItemMap(item *licencev1.PlanOrderItem) map[string]any {

	if item == nil {
		return nil
	}
	return map[string]any{
		"orderNo": item.GetOrderNo(), "orderType": item.GetOrderType(),
		"planCode": item.GetPlanCode(), "planName": item.GetPlanName(), "billing": item.GetBilling(),
		"amount": item.GetAmount(), "status": item.GetStatus(), "payUrl": item.GetPayUrl(),
		"paidAt": item.GetPaidAt(), "createAt": item.GetCreateAt(),
		"balanceAmount": item.GetBalanceAmount(), "cashAmount": item.GetCashAmount(),
		"pointsAmount": item.GetPointsAmount(), "pointsUsed": item.GetPointsUsed(),
	}
}

// roundTripPlan - 项目套餐运行面 gRPC 分支（RoundTrip → roundTripExtended → roundTripStar → 本函数）。
func (this *grpcRuntimeTransport) roundTripPlan(ctx context.Context, method, path, requestURI string, body []byte, withSign bool) (int, []byte, error) {
	switch method + " " + path {
	case http.MethodGet + " /api/v1/plans/catalog":
		request := &licencev1.PlanCatalogRequest{}
		callCtx, cancel, err := this.invokeContext(ctx, licencev1.PlanRuntimeService_PlanCatalog_FullMethodName, request, withSign)
		if err != nil {
			return 0, nil, err
		}
		defer cancel()
		response, err := this.plan.PlanCatalog(callCtx, request)
		if err != nil {
			return planFailureEnvelope(err)
		}
		plans := make([]map[string]any, 0, len(response.GetPlans()))
		for _, item := range response.GetPlans() {
			plans = append(plans, planCatalogItemMap(item))
		}
		data := map[string]any{"plans": plans, "currentPlan": nil}
		if current := response.GetCurrentPlan(); current != nil {
			data["currentPlan"] = planCurrentSnapshotMap(current)
		}
		if last := response.GetLastPlan(); last != nil {
			data["lastPlan"] = planCurrentSnapshotMap(last)
		}
		if base := response.GetBasePlan(); base != nil {
			entitlements := json.RawMessage(base.GetEntitlementsJson())
			if len(entitlements) == 0 {
				entitlements = json.RawMessage(`{}`)
			}
			data["basePlan"] = map[string]any{"planCode": base.GetPlanCode(), "planName": base.GetPlanName(), "entitlements": entitlements}
		}
		return planEnvelope(data)

	case http.MethodPost + " /api/v1/plan-orders/create":
		var input planOrderCreateBody
		if err := json.Unmarshal(body, &input); err != nil {
			return 0, nil, err
		}
		request := &licencev1.PlanOrderCreateRequest{
			PlanCode: input.PlanCode, Billing: input.Billing, RequestId: input.RequestId,
			UseBalance: input.UseBalance, UsePoints: input.UsePoints,
		}
		callCtx, cancel, err := this.invokeContext(ctx, licencev1.PlanRuntimeService_PlanOrderCreate_FullMethodName, request, withSign)
		if err != nil {
			return 0, nil, err
		}
		defer cancel()
		response, err := this.plan.PlanOrderCreate(callCtx, request)
		if err != nil {
			return planFailureEnvelope(err)
		}
		return planEnvelope(map[string]any{
			"orderNo": response.GetOrderNo(), "amount": response.GetAmount(),
			"payUrl": response.GetPayUrl(), "expiredAt": response.GetExpiredAt(),
			"balanceAmount": response.GetBalanceAmount(), "cashAmount": response.GetCashAmount(),
			"paid":         response.GetPaid(),
			"pointsAmount": response.GetPointsAmount(), "pointsUsed": response.GetPointsUsed(),
		})

	case http.MethodPost + " /api/v1/plan-orders/query":
		var input planOrderNoBody
		if err := json.Unmarshal(body, &input); err != nil {
			return 0, nil, err
		}
		request := &licencev1.PlanOrderQueryRequest{OrderNo: input.OrderNo}
		callCtx, cancel, err := this.invokeContext(ctx, licencev1.PlanRuntimeService_PlanOrderQuery_FullMethodName, request, withSign)
		if err != nil {
			return 0, nil, err
		}
		defer cancel()
		response, err := this.plan.PlanOrderQuery(callCtx, request)
		if err != nil {
			return planFailureEnvelope(err)
		}
		return planEnvelope(planOrderItemMap(response.GetOrder()))

	case http.MethodPost + " /api/v1/plan-orders/cancel":
		var input planOrderNoBody
		if err := json.Unmarshal(body, &input); err != nil {
			return 0, nil, err
		}
		request := &licencev1.PlanOrderCancelRequest{OrderNo: input.OrderNo}
		callCtx, cancel, err := this.invokeContext(ctx, licencev1.PlanRuntimeService_PlanOrderCancel_FullMethodName, request, withSign)
		if err != nil {
			return 0, nil, err
		}
		defer cancel()
		response, err := this.plan.PlanOrderCancel(callCtx, request)
		if err != nil {
			return planFailureEnvelope(err)
		}
		return planEnvelope(planOrderItemMap(response.GetOrder()))

	case http.MethodGet + " /api/v1/plan-orders/rows":
		parsed, err := url.ParseRequestURI(requestURI)
		if err != nil {
			return 0, nil, err
		}
		request := &licencev1.PlanOrderRowsRequest{Page: int32(cast.ToInt(parsed.Query().Get("page")))}
		callCtx, cancel, err := this.invokeContext(ctx, licencev1.PlanRuntimeService_PlanOrderRows_FullMethodName, request, withSign)
		if err != nil {
			return 0, nil, err
		}
		defer cancel()
		response, err := this.plan.PlanOrderRows(callCtx, request)
		if err != nil {
			return planFailureEnvelope(err)
		}
		records := make([]map[string]any, 0, len(response.GetRecords()))
		for _, item := range response.GetRecords() {
			records = append(records, planOrderItemMap(item))
		}
		return planEnvelope(map[string]any{
			"records": records, "count": response.GetCount(), "page": response.GetPage(),
		})
	}
	return this.roundTripTheme(ctx, method, path, requestURI, body, withSign)
}

// themeOrderCreateBody - 主题下单请求体（requestId 与凭证族的关系：体字段 + metadata 双通道同值）
type themeOrderCreateBody struct {
	Code      string `json:"code"`
	RequestId string `json:"requestId"`
	UsePoints bool   `json:"usePoints"`
}

// themeOrderNoBody - 主题查单/取消请求体
type themeOrderNoBody struct {
	OrderNo string `json:"orderNo"`
}

// themeOrderItemMap - 主题订单 proto → 信封条目（8 字段恒全量输出，与 HTTP 侧订单对象同形）
func themeOrderItemMap(item *licencev1.ThemeOrderItem) map[string]any {
	if item == nil {
		return nil
	}
	return map[string]any{
		"orderNo": item.GetOrderNo(), "themeCode": item.GetThemeCode(), "themeName": item.GetThemeName(),
		"amount": item.GetAmount(), "status": item.GetStatus(), "payUrl": item.GetPayUrl(),
		"paidAt": item.GetPaidAt(), "createAt": item.GetCreateAt(),
		"pointsAmount": item.GetPointsAmount(), "pointsUsed": item.GetPointsUsed(),
		"cashAmount": item.GetCashAmount(),
	}
}

// roundTripTheme - 主题商城运行面 gRPC 分支（RoundTrip → roundTripExtended → roundTripStar → roundTripPlan → 本函数）。
func (this *grpcRuntimeTransport) roundTripTheme(ctx context.Context, method, path, requestURI string, body []byte, withSign bool) (int, []byte, error) {
	theme := licencev1.NewThemeRuntimeServiceClient(this.conn)
	switch method + " " + path {
	case http.MethodGet + " /api/v1/themes/catalog":
		parsed, err := url.ParseRequestURI(requestURI)
		if err != nil {
			return 0, nil, err
		}
		query := parsed.Query()
		request := &licencev1.ThemeCatalogRequest{
			Page: int32(cast.ToInt(query.Get("page"))), Limit: int32(cast.ToInt(query.Get("limit"))),
			Category: query.Get("category"), Keyword: query.Get("keyword"),
		}
		callCtx, cancel, err := this.invokeContext(ctx, licencev1.ThemeRuntimeService_Catalog_FullMethodName, request, withSign)
		if err != nil {
			return 0, nil, err
		}
		defer cancel()
		response, err := theme.Catalog(callCtx, request)
		if err != nil {
			return planFailureEnvelope(err)
		}
		items := make([]map[string]any, 0, len(response.GetItems()))
		for _, item := range response.GetItems() {
			items = append(items, map[string]any{
				"themeNo": item.GetThemeNo(), "code": item.GetCode(), "name": item.GetName(),
				"summary": item.GetSummary(), "covers": item.GetCovers(), "category": item.GetCategory(),
				"isFree": item.GetIsFree(), "price": item.GetPrice(), "latestVersion": item.GetLatestVersion(),
				"trialEnabled": item.GetTrialEnabled(), "owned": item.GetOwned(),
				"pointsDeductEnabled": item.GetPointsDeductEnabled(), "pointsDeductRate": item.GetPointsDeductRate(),
			})
		}
		return planEnvelope(map[string]any{"data": items, "count": response.GetCount(), "page": response.GetPage()})

	case http.MethodGet + " /api/v1/themes/take":
		parsed, err := url.ParseRequestURI(requestURI)
		if err != nil {
			return 0, nil, err
		}
		request := &licencev1.ThemeTakeRequest{Code: parsed.Query().Get("code")}
		callCtx, cancel, err := this.invokeContext(ctx, licencev1.ThemeRuntimeService_Take_FullMethodName, request, withSign)
		if err != nil {
			return 0, nil, err
		}
		defer cancel()
		response, err := theme.Take(callCtx, request)
		if err != nil {
			return planFailureEnvelope(err)
		}
		versions := make([]map[string]any, 0, len(response.GetVersions()))
		for _, version := range response.GetVersions() {
			versions = append(versions, map[string]any{
				"version": version.GetVersion(), "changelog": version.GetChangelog(),
				"releasedAt": version.GetReleasedAt(), "hostRange": version.GetHostRange(),
			})
		}
		return planEnvelope(map[string]any{
			"themeNo": response.GetThemeNo(), "code": response.GetCode(), "name": response.GetName(),
			"summary": response.GetSummary(), "content": response.GetContent(), "covers": response.GetCovers(),
			"previewUrl": response.GetPreviewUrl(), "category": response.GetCategory(),
			"licenseNote": response.GetLicenseNote(), "isFree": response.GetIsFree(),
			"price":               response.GetPrice(),
			"pointsDeductEnabled": response.GetPointsDeductEnabled(), "pointsDeductRate": response.GetPointsDeductRate(),
			"versions": versions,
		})

	case http.MethodPost + " /api/v1/themes/sync":
		var input struct {
			HostVersion string           `json:"hostVersion"`
			Installed   []ThemeInstalled `json:"installed"`
		}
		if err := json.Unmarshal(body, &input); err != nil {
			return 0, nil, err
		}
		installed := make([]*licencev1.ThemeInstalled, 0, len(input.Installed))
		for _, item := range input.Installed {
			installed = append(installed, &licencev1.ThemeInstalled{
				Code: item.Code, Version: item.Version, Active: item.Active,
			})
		}
		request := &licencev1.ThemeSyncRequest{HostVersion: input.HostVersion, Installed: installed}
		callCtx, cancel, err := this.invokeContext(ctx, licencev1.ThemeRuntimeService_Sync_FullMethodName, request, withSign)
		if err != nil {
			return 0, nil, err
		}
		defer cancel()
		response, err := theme.Sync(callCtx, request)
		if err != nil {
			return planFailureEnvelope(err)
		}
		items := make([]map[string]any, 0, len(response.GetThemes()))
		for _, item := range response.GetThemes() {
			entry := map[string]any{
				"code": item.GetCode(), "state": item.GetState(), "installedState": item.GetInstalledState(),
			}
			if grant := item.GetGrant(); grant != nil {
				entry["grant"] = map[string]any{
					"mode": grant.GetMode(), "source": grant.GetSource(), "expiresAt": grant.GetExpiresAt(),
				}
			}
			if len(item.GetTicketJson()) > 0 {
				entry["ticket"] = json.RawMessage(item.GetTicketJson())
			}
			if len(item.GetUpdateTicketJson()) > 0 {
				entry["update"] = json.RawMessage(item.GetUpdateTicketJson())
			}
			items = append(items, entry)
		}
		result := map[string]any{"themes": items}
		if len(response.GetKeysetJson()) > 0 {
			result["keyset"] = json.RawMessage(response.GetKeysetJson())
		}
		return planEnvelope(result)

	case http.MethodPost + " /api/v1/themes/acquire":
		var input struct {
			Code string `json:"code"`
			Mode string `json:"mode"`
		}
		if err := json.Unmarshal(body, &input); err != nil {
			return 0, nil, err
		}
		request := &licencev1.ThemeAcquireRequest{Code: input.Code, Mode: input.Mode}
		callCtx, cancel, err := this.invokeContext(ctx, licencev1.ThemeRuntimeService_Acquire_FullMethodName, request, withSign)
		if err != nil {
			return 0, nil, err
		}
		defer cancel()
		response, err := theme.Acquire(callCtx, request)
		if err != nil {
			return planFailureEnvelope(err)
		}
		result := map[string]any{}
		if len(response.GetTicketJson()) > 0 {
			result["ticket"] = json.RawMessage(response.GetTicketJson())
		}
		return planEnvelope(result)

	case http.MethodPost + " /api/v1/themes/report":
		var input ThemeReportInput
		if err := json.Unmarshal(body, &input); err != nil {
			return 0, nil, err
		}
		request := &licencev1.ThemeReportRequest{
			Code: input.Code, Version: input.Version, FromVersion: input.FromVersion,
			TargetVersion: input.TargetVersion, Active: input.Active, Status: input.Status,
			Message: input.Message, Logs: input.Logs,
		}
		callCtx, cancel, err := this.invokeContext(ctx, licencev1.ThemeRuntimeService_Report_FullMethodName, request, withSign)
		if err != nil {
			return 0, nil, err
		}
		defer cancel()
		response, err := theme.Report(callCtx, request)
		if err != nil {
			return planFailureEnvelope(err)
		}
		return planEnvelope(map[string]any{"ok": response.GetOk()})

	case http.MethodPost + " /api/v1/themes/logs":
		var input struct {
			Code    string   `json:"code"`
			Version string   `json:"version"`
			Logs    []string `json:"logs"`
		}
		if err := json.Unmarshal(body, &input); err != nil {
			return 0, nil, err
		}
		request := &licencev1.ThemeAppendLogsRequest{Code: input.Code, Version: input.Version, Logs: input.Logs}
		callCtx, cancel, err := this.invokeContext(ctx, licencev1.ThemeRuntimeService_AppendLogs_FullMethodName, request, withSign)
		if err != nil {
			return 0, nil, err
		}
		defer cancel()
		response, err := theme.AppendLogs(callCtx, request)
		if err != nil {
			return planFailureEnvelope(err)
		}
		return planEnvelope(map[string]any{"ok": response.GetOk()})

	case http.MethodPost + " /api/v1/theme-orders/create":
		var input themeOrderCreateBody
		if err := json.Unmarshal(body, &input); err != nil {
			return 0, nil, err
		}
		request := &licencev1.ThemeOrderCreateRequest{Code: input.Code, RequestId: input.RequestId, UsePoints: input.UsePoints}
		callCtx, cancel, err := this.invokeContext(ctx, licencev1.ThemeRuntimeService_OrderCreate_FullMethodName, request, withSign)
		if err != nil {
			return 0, nil, err
		}
		defer cancel()
		response, err := theme.OrderCreate(callCtx, request)
		if err != nil {
			return planFailureEnvelope(err)
		}
		return planEnvelope(map[string]any{
			"orderNo": response.GetOrderNo(), "amount": response.GetAmount(),
			"payUrl": response.GetPayUrl(), "expiredAt": response.GetExpiredAt(),
			"status":       response.GetStatus(),
			"pointsAmount": response.GetPointsAmount(), "pointsUsed": response.GetPointsUsed(),
			"cashAmount": response.GetCashAmount(),
		})

	case http.MethodPost + " /api/v1/theme-orders/query":
		var input themeOrderNoBody
		if err := json.Unmarshal(body, &input); err != nil {
			return 0, nil, err
		}
		request := &licencev1.ThemeOrderQueryRequest{OrderNo: input.OrderNo}
		callCtx, cancel, err := this.invokeContext(ctx, licencev1.ThemeRuntimeService_OrderQuery_FullMethodName, request, withSign)
		if err != nil {
			return 0, nil, err
		}
		defer cancel()
		response, err := theme.OrderQuery(callCtx, request)
		if err != nil {
			return planFailureEnvelope(err)
		}
		return planEnvelope(themeOrderItemMap(response.GetOrder()))

	case http.MethodPost + " /api/v1/theme-orders/cancel":
		var input themeOrderNoBody
		if err := json.Unmarshal(body, &input); err != nil {
			return 0, nil, err
		}
		request := &licencev1.ThemeOrderCancelRequest{OrderNo: input.OrderNo}
		callCtx, cancel, err := this.invokeContext(ctx, licencev1.ThemeRuntimeService_OrderCancel_FullMethodName, request, withSign)
		if err != nil {
			return 0, nil, err
		}
		defer cancel()
		response, err := theme.OrderCancel(callCtx, request)
		if err != nil {
			return planFailureEnvelope(err)
		}
		return planEnvelope(themeOrderItemMap(response.GetOrder()))

	case http.MethodGet + " /api/v1/theme-orders/rows":
		parsed, err := url.ParseRequestURI(requestURI)
		if err != nil {
			return 0, nil, err
		}
		request := &licencev1.ThemeOrderRowsRequest{Page: int32(cast.ToInt(parsed.Query().Get("page")))}
		callCtx, cancel, err := this.invokeContext(ctx, licencev1.ThemeRuntimeService_OrderRows_FullMethodName, request, withSign)
		if err != nil {
			return 0, nil, err
		}
		defer cancel()
		response, err := theme.OrderRows(callCtx, request)
		if err != nil {
			return planFailureEnvelope(err)
		}
		records := make([]map[string]any, 0, len(response.GetRecords()))
		for _, item := range response.GetRecords() {
			records = append(records, themeOrderItemMap(item))
		}
		return planEnvelope(map[string]any{
			"records": records, "count": response.GetCount(), "page": response.GetPage(),
		})
	}
	return 0, nil, errorsNewUnsupported(method, requestURI)
}
