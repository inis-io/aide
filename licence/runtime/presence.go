package runtime

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"time"
)

// ============================= 部署存在感心跳 =============================
//
// 与许可证状态解耦的匿名心跳（projectNo + installSN + 指纹定位）：只要实例部署运行着就周期上报，
// 未激活、授权过期降级免费版、无套餐也会上报；平台自动建/更新实例档案并更新 last_seen_at，
// 管理面「连接状态」据此保持在线（观察免费版持续使用 / 未激活部署）。
// 与指令通道 Pull 共用传输层（HTTP/gRPC 双协议），不上送激活凭证、不做请求签名。

const (
	// presenceInterval - 部署存在感心跳周期（管理面在线窗口 3 分钟，30s 留足容错）
	presenceInterval = 30 * time.Second
	// presenceTimeout - 单次存在感上报超时
	presenceTimeout = 10 * time.Second
)

// presenceBody - 部署存在感上报请求体（双协议信封共用，字段与 proto PresenceRequest 逐字对齐）。
type presenceBody struct {
	ProjectNo       string `json:"projectNo"`
	InstallSN       string `json:"installSN"`
	FingerprintHash string `json:"fingerprintHash,omitempty"`
	Version         string `json:"version,omitempty"`
	SiteDomain      string `json:"siteDomain,omitempty"`
	Integrity       string `json:"integrity,omitempty"`
}

// pullTelemetry - 指令领取/存在感心跳随路遥测：运行版本、站点域名、二进制完整性状态。
func (this *Client) pullTelemetry() (version, siteDomain, integrity string) {
	state, _, _ := this.BinaryIntegrity()
	return strings.TrimSpace(this.options.Version), this.SiteDomain(), state.String()
}

// presenceLoop - 部署存在感心跳循环（Start 启动，随 Stop 退出；与激活/授权状态无关持续上报）。
func (this *Client) presenceLoop(ctx context.Context, installSN string) {

	this.reportPresenceOnce(ctx, installSN)
	timer := time.NewTicker(presenceInterval)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
			this.reportPresenceOnce(ctx, installSN)
		}
	}
}

// reportPresenceOnce - 单次存在感上报（best-effort：网络/平台故障静默忽略，下一轮重试）。
func (this *Client) reportPresenceOnce(ctx context.Context, installSN string) {

	if this.transport == nil || this.options.ProjectNo == "" || installSN == "" {
		return
	}
	version, siteDomain, integrity := this.pullTelemetry()
	raw, err := json.Marshal(presenceBody{
		ProjectNo: this.options.ProjectNo, InstallSN: installSN,
		FingerprintHash: this.fingerprint,
		Version:         version, SiteDomain: siteDomain, Integrity: integrity,
	})
	if err != nil {
		return
	}
	callCtx, cancel := context.WithTimeout(ctx, presenceTimeout)
	defer cancel()
	_, _, _ = this.transport.RoundTrip(callCtx, http.MethodPost, "/api/v1/licenses/presence", raw, false)
}
