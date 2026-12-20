package runtime

import (
	"encoding/json"
	"testing"
	"time"

	LicenceProtocol "github.com/inis-io/aide/licence/protocol"
)

type planClockMemoryStore struct {
	raw []byte
}

func (s *planClockMemoryStore) Load() ([]byte, error) { return s.raw, nil }
func (s *planClockMemoryStore) Save(data []byte) error {
	s.raw = append(s.raw[:0], data...)
	return nil
}
func (s *planClockMemoryStore) Clear() error {
	s.raw = nil
	return nil
}

func TestPlanClockSnapshot(t *testing.T) {
	client := &Client{
		state: runtimeState{Status: LicenceProtocol.StatusValid},
		envelope: LicenceProtocol.Envelope{Payload: LicenceProtocol.Payload{
			LicenseId:    "LIC-PLAN-CLOCK",
			Entitlements: map[string]any{"ai": true},
			Plan:         &LicenceProtocol.PayloadPlan{Code: "ultimate", Name: "旗舰版", Kind: LicenceProtocol.PlanKindTrial, ValidUntil: time.Now().Add(-time.Hour).UTC().Format(time.RFC3339)},
			BasePlan:     &LicenceProtocol.PayloadBasePlan{Code: "free", Name: "标准版", Entitlements: map[string]any{"ai": false}},
		}},
	}
	snapshot := client.PlanClock()
	if snapshot.Status != LicenceProtocol.StatusValid || snapshot.PlanStatus != LicenceProtocol.PlanStatusExpired {
		t.Fatalf("授权与套餐状态混用: %+v", snapshot)
	}
	if snapshot.LastPlan == nil || snapshot.LastPlan.Code != "ultimate" || snapshot.BasePlan == nil || snapshot.BasePlan.Code != "free" {
		t.Fatalf("套餐快照缺失: %+v", snapshot)
	}
	if snapshot.Entitlements["ai"] != false {
		t.Fatalf("到期后应使用标准版权益: %#v", snapshot.Entitlements)
	}
	client.envelope.Payload.BasePlan = nil
	if snapshot = client.PlanClock(); snapshot.Entitlements != nil {
		t.Fatalf("旧载荷缺标准版应返回 nil 由宿主兜底: %#v", snapshot.Entitlements)
	}
}

func TestTrustedTimeHighWaterPersists(t *testing.T) {
	store := &planClockMemoryStore{}
	client := &Client{
		store:    store,
		state:    runtimeState{Status: LicenceProtocol.StatusValid, Envelope: json.RawMessage(`{}`)},
		envelope: LicenceProtocol.Envelope{Payload: LicenceProtocol.Payload{LicenseId: "LIC-PLAN-CLOCK"}},
	}
	future := time.Now().Add(24 * time.Hour).UnixMilli()
	client.updateClockOffset(future)
	if client.state.LastTrustedTime != future {
		t.Fatalf("平台可信时间未进入高水位: %d", client.state.LastTrustedTime)
	}
	var saved runtimeState
	if err := json.Unmarshal(store.raw, &saved); err != nil {
		t.Fatalf("高水位未持久化: %v", err)
	}
	if saved.LastTrustedTime != future {
		t.Fatalf("重启恢复数据缺少高水位: %d", saved.LastTrustedTime)
	}
	client.clockOffset = -30 * 24 * 3600 * 1000
	if got := client.TrustedNow(); got < future {
		t.Fatalf("回拨系统时间绕过了高水位: got=%d want>=%d", got, future)
	}
	client.updateClockOffset(future)
	client.clockOffset += 10
	beforeRollback := client.TrustedNow()
	client.updateClockOffset(future - 1000)
	if got := client.TrustedNow(); got < beforeRollback {
		t.Fatalf("连续校时不得让可信时间倒退: before=%d after=%d", beforeRollback, got)
	}
}

func TestPlanClockCapability(t *testing.T) {
	runPlanDual(t, func(t *testing.T, fake *planFake, client *Client) {
		if _, err := client.PlansCatalog(t.Context()); err != nil {
			t.Fatalf("目录请求失败: %v", err)
		}
		if got := fake.capabilityValue(); got != "plan-clock-v1" {
			t.Fatalf("客户端未声明双时钟能力: %q", got)
		}
	})
}

func TestPlanClockCatalogDual(t *testing.T) {
	runPlanDual(t, func(t *testing.T, fake *planFake, client *Client) {
		fake.setOmitCurrentPlan(true)
		result, err := client.PlansCatalog(t.Context())
		if err != nil {
			t.Fatalf("目录请求失败: %v", err)
		}
		if result.CurrentPlan != nil {
			t.Fatalf("套餐到期后 currentPlan 应为 nil: %+v", result.CurrentPlan)
		}
		if result.LastPlan == nil || result.LastPlan.PlanCode != "ultimate" || result.LastPlan.Kind != "trial" ||
			result.LastPlan.ValidFrom != "2026-01-01T00:00:00Z" || result.LastPlan.ValidUntil != "2026-12-01T00:00:00Z" ||
			result.LastPlan.PlanStatus != "EXPIRED" {
			t.Fatalf("最近套餐字段不完整: %+v", result.LastPlan)
		}
		if result.BasePlan == nil || result.BasePlan.PlanCode != "free" || result.BasePlan.Entitlements["ai.chat"] != false {
			t.Fatalf("标准版字段不完整: %+v", result.BasePlan)
		}
	})
}

func TestPlanClockLegacyEnvelopeAndTerminalStatus(t *testing.T) {
	now := time.Now().UTC()
	client := &Client{
		state: runtimeState{Status: LicenceProtocol.StatusValid},
		envelope: LicenceProtocol.Envelope{Payload: LicenceProtocol.Payload{
			LicenseId: "LIC-OLD", ValidUntil: now.Add(-time.Hour).Format(time.RFC3339),
			Entitlements: map[string]any{"ai": true},
			Plan:         &LicenceProtocol.PayloadPlan{Code: "pro", Name: "专业版", Billing: "yearly"},
			BasePlan:     &LicenceProtocol.PayloadBasePlan{Code: "free", Name: "标准版", Entitlements: map[string]any{"ai": false}},
		}},
	}
	snapshot := client.PlanClock()
	if snapshot.PlanStatus != LicenceProtocol.PlanStatusExpired || snapshot.Entitlements["ai"] != false {
		t.Fatalf("旧模型载荷到期后不得继续付费权益: %+v", snapshot)
	}
	client.envelope.Payload.ValidUntil = now.Add(40 * 24 * time.Hour).Format(time.RFC3339)
	client.envelope.Payload.Plan.ValidUntil = client.envelope.Payload.ValidUntil
	client.state.Status = LicenceProtocol.StatusRevoked
	snapshot = client.PlanClock()
	if snapshot.PlanStatus != LicenceProtocol.PlanStatusExpired || snapshot.Entitlements["ai"] != false {
		t.Fatalf("授权吊销后不得返回付费权益: %+v", snapshot)
	}
}

func TestPlanClockRollbackBeforeExpiryFailsClosedAndRecovers(t *testing.T) {
	now := time.Now()
	client := &Client{
		state: runtimeState{Status: LicenceProtocol.StatusValid, LastTrustedTime: now.UnixMilli()},
		envelope: LicenceProtocol.Envelope{Payload: LicenceProtocol.Payload{
			LicenseId: "LIC-ROLLBACK", ValidUntil: now.Add(40 * 24 * time.Hour).Format(time.RFC3339),
			Entitlements: map[string]any{"ai": true},
			Plan:         &LicenceProtocol.PayloadPlan{Code: "pro", Kind: LicenceProtocol.PlanKindSubscription, ValidUntil: now.Add(40 * 24 * time.Hour).Format(time.RFC3339)},
			BasePlan:     &LicenceProtocol.PayloadBasePlan{Code: "free", Name: "标准版", Entitlements: map[string]any{"ai": false}},
		}},
	}
	client.clockOffset = -48 * time.Hour.Milliseconds()
	snapshot := client.PlanClock()
	if snapshot.PlanStatus != LicenceProtocol.PlanStatusExpired || snapshot.Entitlements["ai"] != false {
		t.Fatalf("到期前离线回拨必须 fail-closed: %+v", snapshot)
	}
	client.updateClockOffset(time.Now().UnixMilli())
	snapshot = client.PlanClock()
	if snapshot.PlanStatus != LicenceProtocol.PlanStatusActive || snapshot.Entitlements["ai"] != true {
		t.Fatalf("平台重新校时后应恢复实际套餐状态: %+v", snapshot)
	}
}
