package runtime

import (
	"time"

	LicenceProtocol "github.com/inis-io/aide/licence/protocol"
)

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
	now := this.TrustedNow()
	snapshot := PlanClockSnapshot{
		Status: status, PlanStatus: LicenceProtocol.JudgePlanStatus(payload.Plan, now),
		LastPlan: payload.Plan, BasePlan: payload.BasePlan,
		Entitlements: LicenceProtocol.EffectivePayloadEntitlements(payload, now),
	}
	if payload.Plan != nil {
		snapshot.ValidFrom = payload.Plan.ValidFrom
		snapshot.ValidUntil = payload.Plan.ValidUntil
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
