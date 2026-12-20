package runtime

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	LicenceProtocol "github.com/inis-io/aide/licence/protocol"
)

// activateBody - 激活请求体（契约 §2.1；activate 本身不签名，上送客户端公钥注册）
type activateBody struct {
	LicenseNo       string `json:"licenseNo"`
	InstanceNo      string `json:"instanceNo,omitempty"`
	FingerprintHash string `json:"fingerprintHash"`
	ClientPublicKey string `json:"clientPublicKey"`
	ClientTime      int64  `json:"clientTime,omitempty"`
	DeviceName      string `json:"deviceName,omitempty"`
	// SiteDomain - 站点域名（可选，客户端部署站点标识，供平台实例列表展示）
	SiteDomain string `json:"siteDomain,omitempty"`
}

// ErrNotFound - 许可证或实例信息无效（HTTP 404 / gRPC NotFound 归一的凭证终态）。
// 调用方可用 errors.Is 判定：AutoStart 的 auto.json 恢复遇此错误会丢弃旧凭证转重新申领。
var ErrNotFound = errors.New("许可证或实例信息无效")

// validateBody - 校验请求体（契约 §2.2）
type validateBody struct {
	LicenseNo       string           `json:"licenseNo"`
	FingerprintHash string           `json:"fingerprintHash"`
	Version         string           `json:"version,omitempty"`
	Feature         string           `json:"feature,omitempty"`
	Usage           map[string]int64 `json:"usage,omitempty"`
	ClientTime      int64            `json:"clientTime,omitempty"`
	// SiteDomain - 站点域名（可选，随心跳上报，平台非空才覆盖实例域名）
	SiteDomain string `json:"siteDomain,omitempty"`
}

// provisionBody - 装机自动申领请求体（sdk_auto：projectNo + installSN 定位，无项目级令牌）。
// tenantId 缺省 0 = 普通装机申领，>0 = SaaS 子租户发证（omitempty 不上送零值）。
// activationCode 及之后为末位码分支字段：新增字段只能追加在结构体末尾，既有 JSON 键序不得变化。
// currentLicenseNo/releaseOldSeat/confirmReplace 仅在已激活实例换证入座时上送，
// 携带 currentLicenseNo 的请求必须带 activation-sign-v1 实例签名（Client.ActivateByCode 保证）。
type provisionBody struct {
	ProjectNo        string `json:"projectNo"`
	TenantId         int64  `json:"tenantId,omitempty"`
	InstallSN        string `json:"installSN"`
	FingerprintHash  string `json:"fingerprintHash,omitempty"`
	DeviceName       string `json:"deviceName,omitempty"`
	ClientTime       int64  `json:"clientTime,omitempty"`
	ActivationCode   string `json:"activationCode,omitempty"`
	CurrentLicenseNo string `json:"currentLicenseNo,omitempty"`
	ReleaseOldSeat   bool   `json:"releaseOldSeat,omitempty"`
	ConfirmReplace   bool   `json:"confirmReplace,omitempty"`
}

// provisionResponse - 装机自动申领统一响应（契约 §6；status 为业务状态码）
type provisionResponse struct {
	Status        string            `json:"status"`
	ServerTime    int64             `json:"serverTime"`
	LicenseNo     string            `json:"licenseNo"`
	Salt          string            `json:"salt"`
	BindingPolicy string            `json:"bindingPolicy"`
	SeatLimit     int               `json:"seatLimit"`
	ExpiresAt     int64             `json:"expiresAt"`
	Reissued      bool              `json:"reissued"`
	Keyset        json.RawMessage   `json:"keyset"`
	Message       string            `json:"message"`
	RetryAfterMs  int64             `json:"retryAfterMs,omitempty"`
	Customer      *customerViewJSON `json:"customer,omitempty"`
	Conflict      *conflictViewJSON `json:"conflict,omitempty"`
}

// customerViewJSON - 客户账号视图线格式（平台未绑定客户账号时整体缺省）。
type customerViewJSON struct {
	MaskAccount string `json:"maskAccount"`
	BoundAt     int64  `json:"boundAt"`
}

// conflictViewJSON - 激活码换证冲突对比载荷线格式（status=ACTIVATION_CONFLICT 时下发）。
type conflictViewJSON struct {
	CurrentPlan *conflictPlanJSON `json:"currentPlan,omitempty"`
	TargetPlan  *conflictPlanJSON `json:"targetPlan,omitempty"`
	SeatUsed    int               `json:"seatUsed"`
	SeatLimit   int               `json:"seatLimit"`
}

// conflictPlanJSON - 换证冲突对比中的单证套餐视图线格式。
type conflictPlanJSON struct {
	LicenseNo  string `json:"licenseNo"`
	PlanCode   string `json:"planCode"`
	PlanName   string `json:"planName"`
	Billing    string `json:"billing"`
	ValidUntil string `json:"validUntil"`
	Paid       bool   `json:"paid"`
}

// runtimeResponse - 运行面统一响应（keyset 与 envelope 均为原始 JSON，验签后原子替换缓存）
type runtimeResponse struct {
	Status          string          `json:"status"`
	ServerTime      int64           `json:"serverTime"`
	Envelope        json.RawMessage `json:"envelope"`
	Keyset          json.RawMessage `json:"keyset"`
	ActivationNo    string          `json:"activationNo"`
	ActivationToken string          `json:"activationToken"`
	SeatNo          string          `json:"seatNo"`
	ExpiresAt       int64           `json:"expiresAt"`
	Message         string          `json:"message"`
}

// activateLocked - 执行激活（首激活/重新激活）：注册客户端公钥 + 建立指纹绑定 +
// 换取激活令牌与短期签名信封。调用前必须持有 opMu。
func (this *Client) activateLocked(ctx context.Context) error {

	// 确保客户端密钥对存在（没有则现场生成，私钥不出本机）
	this.mu.Lock()
	if this.state.ClientSeed == "" {
		seed, _, err := LicenceProtocol.GenerateKeyPair()
		if err != nil {
			this.mu.Unlock()
			return err
		}
		this.state.ClientSeed = hex.EncodeToString(seed)
	}
	seedHex := this.state.ClientSeed
	this.mu.Unlock()

	seed, err := hex.DecodeString(seedHex)
	if err != nil {
		return err
	}
	publicKey := hex.EncodeToString(LicenceProtocol.Ed25519PublicKey(seed))

	body, err := json.Marshal(activateBody{
		LicenseNo: this.options.LicenseNo, InstanceNo: this.options.InstanceNo,
		FingerprintHash: this.fingerprint, ClientPublicKey: publicKey,
		ClientTime: time.Now().UnixMilli(), DeviceName: this.options.DeviceName,
		SiteDomain: this.options.SiteDomain,
	})
	if err != nil {
		return err
	}

	code, raw, err := this.doRequest(ctx, http.MethodPost, "/api/v1/licenses/activate", body, false)
	if err != nil {
		return err
	}
	if code == http.StatusNotFound {
		this.setStatus(LicenceProtocol.StatusNotFound)
		return ErrNotFound
	}

	var response runtimeResponse
	if err = json.Unmarshal(raw, &response); err != nil {
		return err
	}
	this.updateClockOffset(response.ServerTime)

	// EXPIRED（自然过期）同样视为激活成功：产品语义是「套餐过期授权依旧激活、权益降级免费版」，
	// 平台对自然过期证照发信封与 token（licen-hub activate 已放开），客户端原样落盘；
	// 对接旧平台时其 EXPIRED 响应不带信封，applyEnvelope 会因缺信封报错，行为自动拒绝、向后兼容。
	if response.Status != LicenceProtocol.StatusValid && response.Status != LicenceProtocol.StatusExpiring &&
		response.Status != LicenceProtocol.StatusGrace && response.Status != LicenceProtocol.StatusExpired {
		this.setStatus(response.Status)
		this.persist()
		return errors.New("激活被拒绝：" + response.Status)
	}

	// 验签信封后持久化（token 仅此一次返回，丢失只能重新激活）
	if err = this.applyEnvelope(response.Envelope, response.Keyset); err != nil {
		return err
	}
	this.mu.Lock()
	this.state.ActivationToken = response.ActivationToken
	this.state.ActivationNo = response.ActivationNo
	this.state.SeatNo = response.SeatNo
	this.state.ExpiresAt = response.ExpiresAt
	this.mu.Unlock()
	this.setStatus(response.Status)
	this.persist()
	return nil
}

// validateLocked - 执行运行面校验 + 滑动刷新（请求签名）。调用前必须持有 opMu。
func (this *Client) validateLocked(ctx context.Context) error {

	this.mu.RLock()
	usage := make(map[string]int64, len(this.pendingUsage))
	for key, value := range this.pendingUsage {
		usage[key] = value
	}
	this.mu.RUnlock()

	body, err := json.Marshal(validateBody{
		LicenseNo: this.options.LicenseNo, FingerprintHash: this.fingerprint,
		Version: this.options.Version, Usage: usage,
		ClientTime: time.Now().UnixMilli(), SiteDomain: this.options.SiteDomain,
	})
	if err != nil {
		return err
	}

	code, raw, err := this.doRequest(ctx, http.MethodPost, "/api/v1/licenses/validate", body, true)
	if err != nil {
		// 网络异常：沿用本地缓存降级运行（契约 §5）
		this.offline()
		return err
	}
	if code == http.StatusNotFound {
		this.setStatus(LicenceProtocol.StatusNotFound)
		return ErrNotFound
	}

	var response runtimeResponse
	if err = json.Unmarshal(raw, &response); err != nil {
		return err
	}
	this.updateClockOffset(response.ServerTime)

	// 服务端已接收本次请求（含用量上报），清空待上报表
	this.mu.Lock()
	clear(this.pendingUsage)
	this.mu.Unlock()

	// 服务端故障按网络异常处理（契约 §5）
	if response.Status == LicenceProtocol.StatusError {
		this.offline()
		return errors.New("服务端故障：" + response.Message)
	}

	// EXPIRED 二分（平台约定：自然过期不带 Message，凭证失效必带引导 Message）：
	//   - 自然过期：授权依旧激活、权益降级免费版——保留凭证原地等待续费/换购，
	//     续费后许可证恢复有效，下轮 validate 滑动刷新静默恢复，不触发重新激活；
	//   - 凭证失效（token 作废/席位凭证失配）：保留旧凭证并立即尝试重新激活，
	//     新激活成功会覆盖 token，失败则由服务端继续判定旧凭证是否有效，不在本地永久清空。
	if response.Status == LicenceProtocol.StatusExpired {
		this.setStatus(LicenceProtocol.StatusExpired)
		this.persist()
		if strings.TrimSpace(response.Message) == "" {
			return nil
		}
		return this.activateLocked(ctx)
	}

	// 席位释放是非自动恢复终态：保留 token/私钥/席位号，清除派生放行与信封缓存。
	if response.Status == LicenceProtocol.StatusSeatReleased {
		return this.seatReleased()
	}

	// 放行状态：先完成 keyset 与可选业务信封验证，再提交滑动窗口与可信快照。
	if LicenceProtocol.PassThrough(response.Status) {
		if len(response.Envelope) > 0 {
			if err = this.applyEnvelope(response.Envelope, response.Keyset); err != nil {
				return err
			}
		} else {
			candidate, candidateErr := this.verifyKeysetCandidate(response.Keyset)
			if candidateErr != nil {
				return candidateErr
			}
			this.commitKeyset(candidate)
		}
		this.mu.Lock()
		this.state.ExpiresAt = response.ExpiresAt
		this.mu.Unlock()
	}

	this.setStatus(response.Status)
	this.persist()
	return nil
}

// currentLocked - 拉取当前生效信封（契约 §2.3，不做滑动刷新）。调用前必须持有 opMu。
func (this *Client) currentLocked(ctx context.Context) (LicenceProtocol.Envelope, error) {

	uri := "/api/v1/licenses/current?licenseNo=" + this.options.LicenseNo
	code, raw, err := this.doRequest(ctx, http.MethodGet, uri, nil, true)
	if err != nil {
		this.offline()
		return LicenceProtocol.Envelope{}, err
	}
	if code == http.StatusNotFound {
		this.setStatus(LicenceProtocol.StatusNotFound)
		return LicenceProtocol.Envelope{}, ErrNotFound
	}

	var response runtimeResponse
	if err = json.Unmarshal(raw, &response); err != nil {
		return LicenceProtocol.Envelope{}, err
	}
	this.updateClockOffset(response.ServerTime)
	if response.Status == LicenceProtocol.StatusSeatReleased {
		return LicenceProtocol.Envelope{}, this.seatReleased()
	}

	if response.Status != LicenceProtocol.StatusValid && response.Status != LicenceProtocol.StatusExpiring && response.Status != LicenceProtocol.StatusGrace {
		this.setStatus(response.Status)
		this.persist()
		return LicenceProtocol.Envelope{}, errors.New("当前授权不可用：" + response.Status)
	}
	if err = this.applyEnvelope(response.Envelope, response.Keyset); err != nil {
		return LicenceProtocol.Envelope{}, err
	}
	this.setStatus(response.Status)
	this.persist()

	this.mu.RLock()
	defer this.mu.RUnlock()
	return this.envelope, nil
}

// seatReleased - SEAT_RELEASED 统一处置（validate/current 共用，保证两条路径清理范围一致）：
// 清除派生放行与信封缓存（信封原文、平台配置快照与同步水位、租户信封缓存），
// 置状态并落盘。红线：保留 ActivationToken/ClientSeed/SeatNo/ActivationNo——
// 席位释放是非自动恢复终态，SDK 不自动重激活，恢复只走显式 Reactivate/Reset。
func (this *Client) seatReleased() error {

	this.mu.Lock()
	this.state.Envelope = nil
	this.state.PlatformConfigs = make(map[string]PlatformConfigItem)
	this.state.PlatformConfigSyncVersion = 0
	this.envelope = LicenceProtocol.Envelope{}
	clear(this.tenantCache)
	this.mu.Unlock()
	this.setStatus(LicenceProtocol.StatusSeatReleased)
	this.persist()
	return errors.New("许可证机器席位已被释放，请确认容量后显式调用 Reactivate 或 Reset")
}

// doRequest - 统一请求出口：拼接 ServerURL + requestURI，按需附带请求签名三要素
// （契约 §2.4：X-License-Timestamp / X-License-Nonce / X-License-Sign）
func (this *Client) doRequest(ctx context.Context, method string, requestURI string, body []byte, withSign bool) (int, []byte, error) {
	if this.transport == nil {
		return 0, nil, errors.New("运行面传输层未初始化")
	}
	code, raw, err := this.transport.RoundTrip(ctx, method, requestURI, body, withSign)
	this.mu.Lock()
	if err != nil {
		this.retryDelay = time.Minute
	} else {
		this.retryDelay = 0
	}
	this.mu.Unlock()
	return code, raw, err
}

// signHeaders - 生成请求签名头部（契约 §2.4）
// 签名内容 = method\nrequestURI\ntimestamp\nnonce\nsha256hex(body)；
// 时间戳使用校时后的服务端时间（±5 分钟时间窗），nonce 随机生成。
func (this *Client) signHeaders(method string, requestURI string, body []byte) (map[string]string, error) {

	this.mu.RLock()
	token := this.state.ActivationToken
	seedHex := this.state.ClientSeed
	this.mu.RUnlock()

	if token == "" || seedHex == "" {
		return nil, errors.New("凭证缺失，请先激活")
	}
	seed, err := hex.DecodeString(seedHex)
	if err != nil {
		return nil, err
	}

	timestamp := strconv.FormatInt(this.now(), 10)
	nonce := LicenceProtocol.Licence.Nonce()
	content := LicenceProtocol.HTTPContent(method, requestURI, timestamp, nonce, body)
	signature, err := LicenceProtocol.SignPayload(content, seed)
	if err != nil {
		return nil, err
	}
	return map[string]string{
		"X-License-Token":     token,
		"X-License-Timestamp": timestamp,
		"X-License-Nonce":     nonce,
		"X-License-Sign":      signature,
	}, nil
}

// applyEnvelope - 先验候选 keyset，再用候选公钥验业务信封，全部通过后原子提交。
func (this *Client) applyEnvelope(raw json.RawMessage, keysetRaw json.RawMessage) error {

	if len(raw) == 0 {
		return errors.New("响应缺少信封")
	}
	candidate, err := this.verifyKeysetCandidate(keysetRaw)
	if err != nil {
		return err
	}
	envelope, rawPayload, err := LicenceProtocol.ParseEnvelope(raw)
	if err != nil {
		return err
	}
	publicKey, exist := LookupPublicKey(this.candidatePublicKeys(candidate, false), envelope.Payload.KeyVersion)
	if !exist {
		return errors.New("未内置 keyVersion=" + envelope.Payload.KeyVersion + " 的验签公钥")
	}
	if envelope.Version != LicenceProtocol.EnvelopeVersion || envelope.Algorithm != LicenceProtocol.Algorithm ||
		!LicenceProtocol.Licence.VerifyRaw(rawPayload, envelope.Signature, publicKey) {
		return errors.New("信封验签失败")
	}
	this.commitEnvelopeAndKeyset(candidate, envelope, raw)
	return nil
}

// updateClockOffset - 用响应 serverTime 校正服务端时间偏移（供签名时间戳与本地判定）
func (this *Client) updateClockOffset(serverTime int64) {

	if serverTime <= 0 {
		return
	}
	this.mu.Lock()
	now := time.Now().UnixMilli()
	correctedNow := now + this.clockOffset
	rollback := this.state.LastTrustedTime-correctedNow > clockRollbackTolerance
	// 旧时间戳不得拉低既有校时偏移；明显回拨时仅接受接近高水位的平台重新校时来解除。
	if serverTime > this.state.LastTrustedTime || (rollback && serverTime >= this.state.LastTrustedTime-5000) {
		this.clockOffset = serverTime - now
	}
	trusted := serverTime
	if now > trusted {
		trusted = now
	}
	changed := trusted > this.state.LastTrustedTime
	if changed {
		this.state.LastTrustedTime = trusted
	}
	persist := changed && !this.stopped.Load() && !this.closing.Load() && this.store != nil && len(this.state.Envelope) > 0
	this.mu.Unlock()
	// 所有使用 serverTime 的响应都要让高水位可恢复，而非只依赖 activate/validate/current 的后续保存。
	if persist {
		this.persist()
	}
}
