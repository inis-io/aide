package runtime

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	LicenceProtocol "github.com/inis-io/aide/licence/protocol"
)

type planClockLifecycleIdentity struct {
	licenseNo string
	instance  string
	plan      *LicenceProtocol.PayloadPlan
	basePlan  *LicenceProtocol.PayloadBasePlan
}

type planClockLifecyclePlatform struct {
	*keysetTestPlatform
	server     *httptest.Server
	mu         sync.Mutex
	byMachine  map[string]*planClockLifecycleIdentity
	byLicense  map[string]*planClockLifecycleIdentity
	offline    bool
	serverTime int64
}

func newPlanClockLifecyclePlatform(t *testing.T) *planClockLifecyclePlatform {
	platform := &planClockLifecyclePlatform{
		keysetTestPlatform: newKeysetTestPlatform(t),
		byMachine:          map[string]*planClockLifecycleIdentity{},
		byLicense:          map[string]*planClockLifecycleIdentity{},
	}
	platform.issue(1, "license-key-v1", false)
	platform.server = httptest.NewServer(http.HandlerFunc(platform.handle))
	t.Cleanup(platform.server.Close)
	return platform
}

func (this *planClockLifecyclePlatform) now() int64 {
	this.mu.Lock()
	defer this.mu.Unlock()
	if this.serverTime != 0 {
		return this.serverTime
	}
	return time.Now().UnixMilli()
}

func (this *planClockLifecyclePlatform) setServerTime(value time.Time) {
	this.mu.Lock()
	this.serverTime = value.UnixMilli()
	this.mu.Unlock()
}

func (this *planClockLifecyclePlatform) setOffline(offline bool) {
	this.mu.Lock()
	this.offline = offline
	this.mu.Unlock()
}

func (this *planClockLifecyclePlatform) isOffline() bool {
	this.mu.Lock()
	defer this.mu.Unlock()
	return this.offline
}

func (this *planClockLifecyclePlatform) provision(body provisionBody) *planClockLifecycleIdentity {
	this.mu.Lock()
	defer this.mu.Unlock()
	if identity := this.byMachine[body.FingerprintHash]; identity != nil {
		return identity
	}
	serial := len(this.byMachine) + 1
	now := time.Now().UTC()
	identity := &planClockLifecycleIdentity{
		licenseNo: fmt.Sprintf("LIC-CLOCK-%06d", serial),
		instance:  fmt.Sprintf("INS-CLOCK-%06d", serial),
		plan: &LicenceProtocol.PayloadPlan{
			Code: "ultimate", Name: "旗舰版", Billing: "monthly", Kind: LicenceProtocol.PlanKindTrial,
			ValidFrom: now.Add(-time.Hour).Format(time.RFC3339), ValidUntil: now.Add(time.Hour).Format(time.RFC3339),
		},
		basePlan: &LicenceProtocol.PayloadBasePlan{
			Code: "free", Name: "标准版", Entitlements: map[string]any{"federation": true, "ai": false},
		},
	}
	this.byMachine[body.FingerprintHash] = identity
	this.byLicense[identity.licenseNo] = identity
	return identity
}

func (this *planClockLifecyclePlatform) identity(licenseNo string) *planClockLifecycleIdentity {
	this.mu.Lock()
	defer this.mu.Unlock()
	return this.byLicense[licenseNo]
}

func (this *planClockLifecyclePlatform) identityForToken(token string) *planClockLifecycleIdentity {
	this.mu.Lock()
	defer this.mu.Unlock()
	for licenseNo, identity := range this.byLicense {
		if token == "token-"+licenseNo {
			return identity
		}
	}
	return nil
}

func (this *planClockLifecyclePlatform) setPlan(licenseNo string, kind string, validUntil time.Time) {
	this.mu.Lock()
	defer this.mu.Unlock()
	identity := this.byLicense[licenseNo]
	identity.plan.Kind = kind
	identity.plan.ValidUntil = validUntil.UTC().Format(time.RFC3339)
}

func (this *planClockLifecyclePlatform) keyset() json.RawMessage {
	keysetRaw, _, _ := this.snapshot()
	return keysetRaw
}

func (this *planClockLifecyclePlatform) envelope(identity *planClockLifecycleIdentity) json.RawMessage {
	now := time.Now().UTC()
	envelope, err := LicenceProtocol.Licence.Payload(LicenceProtocol.Payload{
		LicenseId: identity.licenseNo, UserId: "USR-CLOCK", ProjectId: this.projectNo,
		InstanceId: identity.instance, Environment: "test", ValidFrom: now.Add(-time.Hour).Format(time.RFC3339),
		ValidUntil: "", Entitlements: map[string]any{"federation": true, "ai": true},
		Plan: identity.plan, BasePlan: identity.basePlan, KeyVersion: "license-key-v1",
		IssuedAt: now.Format(time.RFC3339), Nonce: LicenceProtocol.RandomNonce(),
		BindingPolicy: LicenceProtocol.BindingPolicySingle, SeatLimit: 1,
	}).Seed(this.licenseSeeds["license-key-v1"]).Issue()
	if err != nil {
		this.t.Errorf("签发双时钟信封失败: %v", err)
		return nil
	}
	raw, err := json.Marshal(envelope)
	if err != nil {
		this.t.Errorf("序列化双时钟信封失败: %v", err)
		return nil
	}
	return raw
}

func (this *planClockLifecyclePlatform) runtime(writer http.ResponseWriter, identity *planClockLifecycleIdentity) {
	if identity == nil {
		writeNotFound(writer)
		return
	}
	writeJson(writer, map[string]any{
		"status": LicenceProtocol.StatusValid, "serverTime": this.now(),
		"keyset": this.keyset(), "envelope": this.envelope(identity),
		"activationNo": "ACT-" + identity.licenseNo, "activationToken": "token-" + identity.licenseNo,
		"seatNo": "SEAT-" + identity.licenseNo, "expiresAt": time.Now().Add(time.Hour).UnixMilli(),
	})
}

func (this *planClockLifecyclePlatform) handle(writer http.ResponseWriter, request *http.Request) {
	if this.isOffline() {
		writer.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	switch request.URL.Path {
	case "/api/v1/licenses/provision":
		var body provisionBody
		if err := json.NewDecoder(request.Body).Decode(&body); err != nil {
			writer.WriteHeader(http.StatusBadRequest)
			return
		}
		if body.FingerprintHash == "" {
			writeJson(writer, map[string]any{"status": "FINGERPRINT_REQUIRED", "salt": "clock-salt", "serverTime": this.now()})
			return
		}
		identity := this.provision(body)
		writeJson(writer, map[string]any{
			"status": "OK", "serverTime": this.now(), "licenseNo": identity.licenseNo, "salt": "clock-salt",
			"bindingPolicy": "single", "seatLimit": 1, "expiresAt": time.Now().Add(time.Hour).UnixMilli(), "keyset": this.keyset(),
		})
	case "/api/v1/licenses/activate":
		var body activateBody
		if err := json.NewDecoder(request.Body).Decode(&body); err != nil {
			writer.WriteHeader(http.StatusBadRequest)
			return
		}
		this.runtime(writer, this.identity(body.LicenseNo))
	case "/api/v1/licenses/validate":
		var body validateBody
		if err := json.NewDecoder(request.Body).Decode(&body); err != nil {
			writer.WriteHeader(http.StatusBadRequest)
			return
		}
		this.runtime(writer, this.identity(body.LicenseNo))
	case "/api/v1/licenses/current":
		this.runtime(writer, this.identity(request.URL.Query().Get("licenseNo")))
	case "/api/v1/plans/catalog":
		identity := this.identityForToken(request.Header.Get("X-License-Token"))
		if identity == nil {
			writeNotFound(writer)
			return
		}
		writeJson(writer, map[string]any{
			"code": 0, "msg": "ok", "data": map[string]any{
				"plans": []any{}, "currentPlan": nil,
				"lastPlan": map[string]any{
					"planCode": identity.plan.Code, "planName": identity.plan.Name, "billing": identity.plan.Billing,
					"kind": identity.plan.Kind, "validFrom": identity.plan.ValidFrom, "validUntil": identity.plan.ValidUntil,
					"graceDays": identity.plan.GraceDays, "planStatus": LicenceProtocol.JudgePlanStatus(identity.plan, this.now()),
				},
				"basePlan": map[string]any{"planCode": identity.basePlan.Code, "planName": identity.basePlan.Name, "entitlements": identity.basePlan.Entitlements},
			},
		})
	default:
		writeNotFound(writer)
	}
}

func startPlanClockLifecycleClient(t *testing.T, platform *planClockLifecyclePlatform, dir, machine string) (AutoResult, error) {
	t.Helper()
	return AutoStartWithOptions(t.Context(), AutoOptions{
		ProjectNo: platform.projectNo, AppVersion: "1.0.0", ServerURL: platform.server.URL,
		BootstrapPublicKeys: platform.roots(), StorageDir: dir,
		Provider:        func() (string, error) { return machine, nil },
		DisableCommands: true, DisableConsumptionReport: true, HTTPTimeout: 2 * time.Second,
	})
}

func assertPlanClockLifecycle(t *testing.T, client *Client, licenseNo, planStatus string, ai bool) {
	t.Helper()
	snapshot := client.PlanClock()
	if snapshot.Status != LicenceProtocol.StatusValid || snapshot.PlanStatus != planStatus ||
		snapshot.LastPlan == nil || snapshot.BasePlan == nil || snapshot.Entitlements["ai"] != ai ||
		snapshot.Entitlements["federation"] != true {
		t.Fatalf("双时钟运行快照不符: %+v", snapshot)
	}
	envelope, ok := client.Envelope()
	if !ok || envelope.Payload.LicenseId != licenseNo || envelope.Payload.ValidUntil != "" {
		t.Fatalf("实例身份或长期授权不符: %+v ok=%v", envelope.Payload, ok)
	}
}

func TestPlanClockTwoInstancesLifecycle(t *testing.T) {
	platform := newPlanClockLifecyclePlatform(t)
	dirA, dirB := t.TempDir(), t.TempDir()

	firstA, err := startPlanClockLifecycleClient(t, platform, dirA, "machine-a")
	if err != nil || !firstA.Provisioned {
		t.Fatalf("实例 A 首装失败: result=%+v err=%v", firstA, err)
	}
	defer firstA.Client.Close()
	firstB, err := startPlanClockLifecycleClient(t, platform, dirB, "machine-b")
	if err != nil || !firstB.Provisioned {
		t.Fatalf("实例 B 首装失败: result=%+v err=%v", firstB, err)
	}
	defer firstB.Client.Close()
	if firstA.LicenseNo == firstB.LicenseNo || firstA.InstanceNo == firstB.InstanceNo {
		t.Fatalf("两个实例身份不得复用: A=%+v B=%+v", firstA, firstB)
	}
	assertPlanClockLifecycle(t, firstA.Client, firstA.LicenseNo, LicenceProtocol.PlanStatusExpiring, true)
	assertPlanClockLifecycle(t, firstB.Client, firstB.LicenseNo, LicenceProtocol.PlanStatusExpiring, true)

	platform.setServerTime(time.Now().Add(48 * time.Hour))
	if _, err = firstA.Client.Current(t.Context()); err != nil {
		t.Fatalf("推进可信时间失败: %v", err)
	}
	assertPlanClockLifecycle(t, firstA.Client, firstA.LicenseNo, LicenceProtocol.PlanStatusExpired, false)
	highWater := firstA.Client.TrustedNow()
	platform.setServerTime(time.Now().Add(-48 * time.Hour))
	if _, err = firstA.Client.Current(t.Context()); err != nil {
		t.Fatalf("模拟平台时间回拨失败: %v", err)
	}
	if firstA.Client.TrustedNow() < highWater {
		t.Fatalf("可信时间被回拨: before=%d after=%d", highWater, firstA.Client.TrustedNow())
	}
	assertPlanClockLifecycle(t, firstA.Client, firstA.LicenseNo, LicenceProtocol.PlanStatusExpired, false)
	assertPlanClockLifecycle(t, firstB.Client, firstB.LicenseNo, LicenceProtocol.PlanStatusExpiring, true)

	if err = firstA.Client.Close(); err != nil {
		t.Fatal(err)
	}
	platform.setOffline(true)
	offlineA, err := startPlanClockLifecycleClient(t, platform, dirA, "machine-a")
	if err != nil {
		t.Fatalf("实例 A 断网恢复失败: %v", err)
	}
	assertPlanClockLifecycle(t, offlineA.Client, firstA.LicenseNo, LicenceProtocol.PlanStatusExpired, false)
	if offlineA.Provisioned {
		t.Fatal("断网恢复不得重新申领")
	}

	platform.setOffline(false)
	platform.setServerTime(time.UnixMilli(highWater))
	platform.setPlan(firstA.LicenseNo, LicenceProtocol.PlanKindSubscription, time.Now().Add(-time.Hour))
	catalog, err := offlineA.Client.PlansCatalog(t.Context())
	if err != nil || catalog.CurrentPlan != nil || catalog.LastPlan == nil || catalog.BasePlan == nil ||
		catalog.LastPlan.PlanStatus != LicenceProtocol.PlanStatusExpired || catalog.BasePlan.PlanCode != "free" {
		t.Fatalf("套餐到期后基础 SDK 目录调用异常: lastPlan=%+v basePlan=%+v err=%v", catalog.LastPlan, catalog.BasePlan, err)
	}
	platform.setPlan(firstA.LicenseNo, LicenceProtocol.PlanKindSubscription, time.Now().Add(40*24*time.Hour))
	if err = offlineA.Client.Reactivate(t.Context()); err != nil {
		t.Fatalf("续费后重新激活失败: %v", err)
	}
	assertPlanClockLifecycle(t, offlineA.Client, firstA.LicenseNo, LicenceProtocol.PlanStatusActive, true)

	platform.setPlan(firstA.LicenseNo, LicenceProtocol.PlanKindSubscription, time.Now().Add(-time.Hour))
	if err = offlineA.Client.Reset(); err != nil {
		t.Fatalf("重置实例 A 本地凭证失败: %v", err)
	}
	resetA, err := startPlanClockLifecycleClient(t, platform, dirA, "machine-a")
	if err != nil {
		t.Fatalf("重置后恢复实例 A 失败: %v", err)
	}
	defer resetA.Client.Close()
	if resetA.LicenseNo != firstA.LicenseNo || resetA.InstanceNo != firstA.InstanceNo {
		t.Fatalf("同机重置不得换证刷体验: before=%s/%s after=%s/%s", firstA.LicenseNo, firstA.InstanceNo, resetA.LicenseNo, resetA.InstanceNo)
	}
	assertPlanClockLifecycle(t, resetA.Client, firstA.LicenseNo, LicenceProtocol.PlanStatusExpired, false)
	if len(platform.byMachine) != 2 {
		t.Fatalf("同机重置不得新增第三个体验身份: %d", len(platform.byMachine))
	}
}
