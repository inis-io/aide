package runtime

import (
	"math"
	"time"

	LicenceProtocol "github.com/inis-io/aide/licence/protocol"
)

const clockRollbackTolerance = int64(5 * 60 * 1000)

// PlanClockSnapshot - 授权与套餐双时钟的本地只读快照。
type PlanClockSnapshot struct {
	Status       string                           `json:"status"`
	PlanStatus   string                           `json:"planStatus"`
	LastPlan     *LicenceProtocol.PayloadPlan     `json:"lastPlan,omitempty"`
	BasePlan     *LicenceProtocol.PayloadBasePlan `json:"basePlan,omitempty"`
	ValidFrom    string                           `json:"validFrom,omitempty"`
	ValidUntil   string                           `json:"validUntil,omitempty"`
	Entitlements map[string]any                   `json:"entitlements"`
}

// PlanClock - 按可信时间返回授权、最近套餐、标准版与实际生效权益。
func (this *Client) PlanClock() PlanClockSnapshot {
	this.mu.RLock()
	status := this.state.Status
	payload := this.envelope.Payload
	this.mu.RUnlock()
	plan := payload.Plan
	if plan != nil && plan.Kind == "" && plan.ValidUntil == "" && payload.ValidUntil != "" {
		// 新 SDK 接旧平台时，旧套餐快照没有独立期限，继续使用旧模型的顶层期限。
		legacy := *plan
		legacy.ValidUntil = payload.ValidUntil
		plan = &legacy
	}
	now := this.TrustedNow()
	if (status != "" && !LicenceProtocol.PassThrough(status)) || this.clockRollbackDetected() {
		// 授权终态或明显时间回拨时 fail-closed：标准版可运行，付费权益不得续命。
		now = math.MaxInt64
	}
	payload.Plan = plan
	snapshot := PlanClockSnapshot{
		Status: status, PlanStatus: LicenceProtocol.JudgePlanStatus(plan, now),
		LastPlan: plan, BasePlan: payload.BasePlan,
		Entitlements: LicenceProtocol.EffectivePayloadEntitlements(payload, now),
	}
	if plan != nil {
		snapshot.ValidFrom = plan.ValidFrom
		snapshot.ValidUntil = plan.ValidUntil
	}
	return snapshot
}

// TrustedNow - 当前校正时间与可信高水位的较大值，防止回拨延长套餐。
func (this *Client) TrustedNow() int64 {
	this.mu.RLock()
	defer this.mu.RUnlock()
	now := time.Now().UnixMilli() + this.clockOffset
	if this.state.LastTrustedTime > now {
		return this.state.LastTrustedTime
	}
	return now
}

// clockRollbackDetected - 校正后的本机时间明显落后于已确认高水位，需等待平台重新校时。
func (this *Client) clockRollbackDetected() bool {
	this.mu.RLock()
	defer this.mu.RUnlock()
	return this.state.LastTrustedTime > 0 &&
		this.state.LastTrustedTime-(time.Now().UnixMilli()+this.clockOffset) > clockRollbackTolerance
}
