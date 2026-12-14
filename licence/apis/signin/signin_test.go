package signin

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/inis-io/aide/licence/apis/core"
)

// ============================= 假宿主 =============================

// fakeDoer - 记录调用的假宿主（断言请求构造、幂等键与错误归一）
type fakeDoer struct {
	// calls - 调用次数
	calls int
	// method/path/body/requestId - 最近一次调用的请求参数
	method    string
	path      string
	body      []byte
	requestId string
	// response - 罐头响应（业务信封 JSON 原文）
	response []byte
	// err - 非空时直接返回该错误（模拟网络/传输失败）
	err error
}

func (this *fakeDoer) Do(ctx context.Context, method string, path string, body []byte, requestId string) ([]byte, error) {

	this.calls++
	this.method, this.path, this.body, this.requestId = method, path, body, requestId
	if this.err != nil {
		return nil, this.err
	}
	return this.response, nil
}

// TestNewAssemblesDoer - New 仅装配宿主调用能力，不发起网络请求
func TestNewAssemblesDoer(t *testing.T) {

	doer := &fakeDoer{}
	resource := New(doer)
	if resource == nil || resource.doer != doer {
		t.Fatalf("New 应原样装配 doer")
	}
	if doer.calls != 0 {
		t.Fatalf("New 不得发起调用，实际 %d 次", doer.calls)
	}
}

// TestStatus - 签到状态：GET + 固定 path + 无请求体 + 不下发幂等键 + camelCase 字段解析
func TestStatus(t *testing.T) {

	doer := &fakeDoer{response: []byte(`{"code":0,"msg":"ok","data":{
		"enabled":true,"todaySigned":true,"streak":6,"cycleTotal":7,"cycleDay":6,
		"streakBonusAt":1,"todayPoints":100000,"nextPoints":150000,
		"totalDays":42,"totalPoints":4200000,
		"weekDays":[{"day":6,"date":"2026-12-12","signed":true,"points":100000}]}}`)}
	status, err := New(doer).Status(context.Background())
	if err != nil {
		t.Fatalf("Status 不应报错：%v", err)
	}
	if doer.calls != 1 || doer.method != "GET" || doer.path != statusPath {
		t.Fatalf("请求构造不符：%s %s（调用 %d 次）", doer.method, doer.path, doer.calls)
	}
	if doer.body != nil {
		t.Fatalf("Status 不应有请求体：%s", string(doer.body))
	}
	if doer.requestId != "" {
		t.Fatalf("只读调用不应下发调用级幂等键，实际 %q", doer.requestId)
	}
	want := Status{
		Enabled: true, TodaySigned: true, Streak: 6, CycleTotal: 7, CycleDay: 6,
		StreakBonusAt: 1, TodayPoints: 100000, NextPoints: 150000,
		TotalDays: 42, TotalPoints: 4200000,
		WeekDays: []WeekDaySign{{Day: 6, Date: "2026-12-12", Signed: true, Points: 100000}},
	}
	if !reflect.DeepEqual(status, want) {
		t.Fatalf("签到状态字段不符：%+v", status)
	}
}

// TestStatusEmptyData - 空 data 容错：字段缺失不 panic，零值返回（客户按零值判空）
func TestStatusEmptyData(t *testing.T) {

	doer := &fakeDoer{response: []byte(`{"code":0,"msg":"ok","data":{}}`)}
	status, err := New(doer).Status(context.Background())
	if err != nil {
		t.Fatalf("空 data 应正常返回：%v", err)
	}
	if !reflect.DeepEqual(status, Status{}) {
		t.Fatalf("空 data 应返回零值状态：%+v", status)
	}
}

// TestCheckIn - 签到：POST + 固定 path + 请求体为 nil + requestId 为空（证明刻意未走
// core.ResolveRequestID：服务端按自然日锚点强制幂等）+ camelCase 字段解析
func TestCheckIn(t *testing.T) {

	doer := &fakeDoer{response: []byte(`{"code":0,"msg":"ok","data":{
		"signed":true,"reason":"","points":100000,"streak":7,"pointsBalance":4300000}}`)}
	result, err := New(doer).CheckIn(context.Background())
	if err != nil {
		t.Fatalf("CheckIn 不应报错：%v", err)
	}
	if doer.calls != 1 || doer.method != "POST" || doer.path != checkInPath {
		t.Fatalf("请求构造不符：%s %s（调用 %d 次）", doer.method, doer.path, doer.calls)
	}
	if doer.body != nil {
		t.Fatalf("CheckIn 请求体应为 nil（消息体恒为空），实际 %s", string(doer.body))
	}
	// 本能力刻意例外：不得下发调用级幂等键（已签回放由服务端按日强制幂等）
	if doer.requestId != "" {
		t.Fatalf("CheckIn 应刻意不下发调用级幂等键，实际 %q", doer.requestId)
	}
	want := CheckInResult{Signed: true, Reason: "", Points: 100000, Streak: 7, PointsBalance: 4300000}
	if result != want {
		t.Fatalf("签到回执字段不符：%+v", result)
	}
}

// TestCheckInAlreadySignedReplay - 当日已签幂等回放：signed=false + reason="already"，不视为错误
func TestCheckInAlreadySignedReplay(t *testing.T) {

	doer := &fakeDoer{response: []byte(`{"code":0,"msg":"ok","data":{
		"signed":false,"reason":"already","points":100000,"streak":7,"pointsBalance":4300000}}`)}
	result, err := New(doer).CheckIn(context.Background())
	if err != nil {
		t.Fatalf("幂等回放不是错误：%v", err)
	}
	if result.Signed || result.Reason != "already" || result.Points != 100000 {
		t.Fatalf("幂等回放回执不符：%+v", result)
	}
}

// TestNetworkErrorPassthrough - 网络/传输错误原样返回：不伪装业务码（errors.Is 可穿透）
func TestNetworkErrorPassthrough(t *testing.T) {

	networkErr := errors.New("dial tcp 127.0.0.1:443: connect: connection refused")
	resource := New(&fakeDoer{err: networkErr})
	_, statusErr := resource.Status(context.Background())
	if !errors.Is(statusErr, networkErr) {
		t.Fatalf("Status 网络错误应原样返回，实际 %v", statusErr)
	}
	_, checkInErr := resource.CheckIn(context.Background())
	if !errors.Is(checkInErr, networkErr) {
		t.Fatalf("CheckIn 网络错误应原样返回，实际 %v", checkInErr)
	}
	var apiErr *core.Error
	if errors.As(statusErr, &apiErr) || errors.As(checkInErr, &apiErr) {
		t.Fatalf("网络错误不得伪装成业务码：%+v", apiErr)
	}
}

// TestBusinessError - 失败信封统一归一为 *apis.Error（errors.As 断言，Code 逐字一致）
func TestBusinessError(t *testing.T) {

	failure := []byte(`{"code":"INVALID_STATE","msg":"签到功能未开启","detail":{"scope":"platform"}}`)
	resource := New(&fakeDoer{response: failure})
	var apiErr *core.Error
	if _, err := resource.Status(context.Background()); !errors.As(err, &apiErr) || apiErr.Code != core.ErrorCodeInvalidState {
		t.Fatalf("Status 业务失败应归一：%v", err)
	}
	if _, err := resource.CheckIn(context.Background()); !errors.As(err, &apiErr) || apiErr.Code != core.ErrorCodeInvalidState {
		t.Fatalf("CheckIn 业务失败应归一：%v", err)
	}
}
