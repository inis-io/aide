package protocol

import (
	"testing"
	"time"
)

func TestJudgePlanStatus(t *testing.T) {
	now := time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC).UnixMilli()
	plan := &PayloadPlan{Kind: PlanKindTrial, ValidUntil: time.UnixMilli(now + 40*dayMillis).UTC().Format(time.RFC3339)}
	if got := JudgePlanStatus(plan, now); got != PlanStatusActive {
		t.Fatalf("超过提醒窗口应为 ACTIVE，实际 %s", got)
	}
	plan.ValidUntil = time.UnixMilli(now + 15*dayMillis).UTC().Format(time.RFC3339)
	if got := JudgePlanStatus(plan, now); got != PlanStatusExpiring {
		t.Fatalf("提醒窗口内应为 EXPIRING，实际 %s", got)
	}
	plan.ValidUntil = time.UnixMilli(now - dayMillis).UTC().Format(time.RFC3339)
	plan.GraceDays = 7
	if got := JudgePlanStatus(plan, now); got != PlanStatusGrace {
		t.Fatalf("宽限期内应为 GRACE，实际 %s", got)
	}
	if got := JudgePlanStatus(plan, now+8*dayMillis); got != PlanStatusExpired {
		t.Fatalf("宽限期后应为 EXPIRED，实际 %s", got)
	}
	plan.ValidUntil = "not-a-time"
	if got := JudgePlanStatus(plan, now); got != PlanStatusExpired {
		t.Fatalf("非法期限应安全回落 EXPIRED，实际 %s", got)
	}
	if got := JudgePlanStatus(nil, now); got != "" {
		t.Fatalf("无付费套餐应返回空状态，实际 %s", got)
	}
	plan = &PayloadPlan{Kind: PlanKindBuyout}
	if got := JudgePlanStatus(plan, now); got != PlanStatusActive {
		t.Fatalf("买断不限期应为 ACTIVE，实际 %s", got)
	}
}

func TestEffectivePayloadEntitlements(t *testing.T) {
	now := time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC).UnixMilli()
	payload := Payload{
		Entitlements: map[string]any{"ai": true, "max_users": 5000},
		BasePlan:     &PayloadBasePlan{Code: "free", Name: "标准版", Entitlements: map[string]any{"ai": false, "max_users": 200}},
		Plan:         &PayloadPlan{Kind: PlanKindTrial, ValidUntil: time.UnixMilli(now + dayMillis).UTC().Format(time.RFC3339)},
	}
	if got := EffectivePayloadEntitlements(payload, now); got["ai"] != true || got["max_users"] != 5000 {
		t.Fatalf("体验中应使用付费权益: %#v", got)
	}
	planEnd := time.UnixMilli(now - dayMillis).UTC().Format(time.RFC3339)
	payload.Plan.ValidUntil = planEnd
	if got := EffectivePayloadEntitlements(payload, now); got["ai"] != false || got["max_users"] != 200 {
		t.Fatalf("体验到期应使用标准版权益: %#v", got)
	}
	payload.Plan = nil
	if got := EffectivePayloadEntitlements(payload, now); got["ai"] != false || got["max_users"] != 200 {
		t.Fatalf("无付费套餐应使用标准版权益: %#v", got)
	}
	payload.BasePlan = nil
	if got := EffectivePayloadEntitlements(payload, now); got != nil {
		t.Fatalf("旧载荷缺 BasePlan 应返回 nil 由宿主兜底: %#v", got)
	}
}
