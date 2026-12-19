package protocol

const (
	PlanKindTrial        = "trial"
	PlanKindSubscription = "subscription"
	PlanKindBuyout       = "buyout"

	PlanStatusActive   = "ACTIVE"
	PlanStatusExpiring = "EXPIRING"
	PlanStatusGrace    = "GRACE"
	PlanStatusExpired  = "EXPIRED"

	CapabilityPlanClockV1 = "plan-clock-v1"
	MetadataCapabilities  = "x-licence-capabilities"
)

// PayloadBasePlan - 项目免费标准版快照（字段顺序即签名内容，只许追加）
type PayloadBasePlan struct {
	Code         string         `json:"code"`
	Name         string         `json:"name"`
	Entitlements map[string]any `json:"entitlements"`
}

// JudgePlanStatus - 按套餐自身期限判定状态，不读取实例授权期限。
func JudgePlanStatus(plan *PayloadPlan, now int64) string {
	if plan == nil {
		return ""
	}
	if plan.ValidUntil == "" {
		return PlanStatusActive
	}
	until, err := parseRFC3339Milli(plan.ValidUntil)
	if err != nil {
		return PlanStatusExpired
	}
	if now > until+int64(plan.GraceDays)*dayMillis {
		return PlanStatusExpired
	}
	if now > until {
		return PlanStatusGrace
	}
	if until-now <= expiringMillis {
		return PlanStatusExpiring
	}
	return PlanStatusActive
}

// EffectivePayloadEntitlements - 返回套餐时钟下实际生效的权益。
func EffectivePayloadEntitlements(payload Payload, now int64) map[string]any {
	status := JudgePlanStatus(payload.Plan, now)
	if payload.Plan != nil && status != PlanStatusExpired {
		return payload.Entitlements
	}
	if payload.BasePlan != nil {
		return payload.BasePlan.Entitlements
	}
	return nil
}
