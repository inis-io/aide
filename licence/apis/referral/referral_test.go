package referral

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

// TestOverview - 推广总览：GET + 固定 path + 无请求体 + 不下发幂等键 + camelCase
// （含 commission 嵌套对象）字段解析
func TestOverview(t *testing.T) {

	doer := &fakeDoer{response: []byte(`{"code":0,"msg":"ok","data":{
		"inviteCode":"INV8K2QZ","directCount":12,"totalCount":35,
		"commission":{"amount":1234500,"points":67890000}}}`)}
	overview, err := New(doer).Overview(context.Background())
	if err != nil {
		t.Fatalf("Overview 不应报错：%v", err)
	}
	if doer.calls != 1 || doer.method != "GET" || doer.path != overviewPath {
		t.Fatalf("请求构造不符：%s %s（调用 %d 次）", doer.method, doer.path, doer.calls)
	}
	if doer.body != nil {
		t.Fatalf("Overview 不应有请求体：%s", string(doer.body))
	}
	if doer.requestId != "" {
		t.Fatalf("只读调用不应下发调用级幂等键，实际 %q", doer.requestId)
	}
	want := Overview{
		InviteCode: "INV8K2QZ", DirectCount: 12, TotalCount: 35,
		Commission: Commission{Amount: 1234500, Points: 67890000},
	}
	if overview != want {
		t.Fatalf("推广总览字段不符：%+v", overview)
	}
}

// TestOverviewWithoutInviteCode - 无码场景：inviteCode 为空串、返利为零值（纯只读不建码）
func TestOverviewWithoutInviteCode(t *testing.T) {

	doer := &fakeDoer{response: []byte(`{"code":0,"msg":"ok","data":{"inviteCode":"","directCount":0,"totalCount":0,"commission":{"amount":0,"points":0}}}`)}
	overview, err := New(doer).Overview(context.Background())
	if err != nil {
		t.Fatalf("Overview 不应报错：%v", err)
	}
	if overview != (Overview{}) {
		t.Fatalf("无码场景应返回零值总览：%+v", overview)
	}
}

// TestPoster - 推广海报数据：GET + 固定 path + 无请求体 + 不下发幂等键 + 字段解析
func TestPoster(t *testing.T) {

	doer := &fakeDoer{response: []byte(`{"code":0,"msg":"ok","data":{
		"inviteCode":"INV8K2QZ",
		"project":{"projectId":7,"projectNo":"PRJ-2026-000007","projectName":"测试项目"},
		"benefits":{
			"endAt":0,
			"firstPurchaseGift":{"asset":"points","value":500000},
			"buyerRebate":{"rewardType":"points","purchase":{"mode":"rate","rate":200,"value":0}},
			"giftTiers":[{"threshold":590000,"points":1000000},{"threshold":1990000,"points":3000000}]
		}}}`)}
	poster, err := New(doer).Poster(context.Background())
	if err != nil {
		t.Fatalf("Poster 不应报错：%v", err)
	}
	if doer.calls != 1 || doer.method != "GET" || doer.path != posterPath {
		t.Fatalf("请求构造不符：%s %s（调用 %d 次）", doer.method, doer.path, doer.calls)
	}
	if doer.body != nil {
		t.Fatalf("Poster 不应有请求体：%s", string(doer.body))
	}
	if doer.requestId != "" {
		t.Fatalf("只读调用不应下发调用级幂等键，实际 %q", doer.requestId)
	}
	want := PosterView{
		InviteCode: "INV8K2QZ",
		Project:    PosterProject{ProjectId: 7, ProjectNo: "PRJ-2026-000007", ProjectName: "测试项目"},
		Benefits: &PosterBenefits{
			EndAt:             0,
			FirstPurchaseGift: &PosterGift{Asset: "points", Value: 500000},
			BuyerRebate: &MarketingBuyer{
				RewardType: "points",
				Purchase:   &MarketingBuyerScene{Mode: "rate", Rate: 200, Value: 0},
			},
			GiftTiers: []MarketingGiftTier{
				{Threshold: 590000, Points: 1000000},
				{Threshold: 1990000, Points: 3000000},
			},
		},
	}
	if !reflect.DeepEqual(poster, want) {
		t.Fatalf("海报数据字段不符：%+v（期望 %+v）", poster, want)
	}
}

// TestPosterWithoutBenefits - 无权益方案：benefits 省略解码为 nil，项目信息仍返回
func TestPosterWithoutBenefits(t *testing.T) {

	doer := &fakeDoer{response: []byte(`{"code":0,"msg":"ok","data":{
		"inviteCode":"","project":{"projectId":3,"projectNo":"PRJ-3","projectName":"无方案项目"}}}`)}
	poster, err := New(doer).Poster(context.Background())
	if err != nil {
		t.Fatalf("Poster 不应报错：%v", err)
	}
	if poster.InviteCode != "" || poster.Benefits != nil {
		t.Fatalf("无权益场景应返回空邀请码与 nil benefits：%+v", poster)
	}
	if poster.Project.ProjectNo != "PRJ-3" || poster.Project.ProjectName != "无方案项目" {
		t.Fatalf("项目信息不符：%+v", poster.Project)
	}
}

// TestNetworkErrorPassthrough - 网络/传输错误原样返回：不伪装业务码（errors.Is 可穿透）
func TestNetworkErrorPassthrough(t *testing.T) {

	networkErr := errors.New("dial tcp 127.0.0.1:443: connect: connection refused")
	_, err := New(&fakeDoer{err: networkErr}).Overview(context.Background())
	if !errors.Is(err, networkErr) {
		t.Fatalf("网络错误应原样返回，实际 %v", err)
	}
	var apiErr *core.Error
	if errors.As(err, &apiErr) {
		t.Fatalf("网络错误不得伪装成业务码：%+v", apiErr)
	}
}

// TestBusinessError - 失败信封统一归一为 *apis.Error（errors.As 断言，Code 逐字一致）
func TestBusinessError(t *testing.T) {

	failure := []byte(`{"code":"UNAUTHORIZED","msg":"凭证无效"}`)
	var apiErr *core.Error
	if _, err := New(&fakeDoer{response: failure}).Overview(context.Background()); !errors.As(err, &apiErr) || apiErr.Code != core.ErrorCodeUnauthorized {
		t.Fatalf("Overview 业务失败应归一：%v", err)
	}
}

// TestEnsureCode - 自助建码：POST + 固定 path + 无请求体 + 不下发幂等键 + 字段解析
func TestEnsureCode(t *testing.T) {

	doer := &fakeDoer{response: []byte(`{"code":0,"msg":"ok","data":{"code":"INV8K2QZ","created":true}}`)}
	result, err := New(doer).EnsureCode(context.Background())
	if err != nil {
		t.Fatalf("EnsureCode 不应报错：%v", err)
	}
	if doer.calls != 1 || doer.method != "POST" || doer.path != ensureCodePath {
		t.Fatalf("请求构造不符：%s %s（调用 %d 次）", doer.method, doer.path, doer.calls)
	}
	if doer.body != nil {
		t.Fatalf("EnsureCode 不应有请求体：%s", string(doer.body))
	}
	if doer.requestId != "" {
		t.Fatalf("幂等写由服务端保证，不应下发调用级幂等键，实际 %q", doer.requestId)
	}
	if result != (EnsureCodeResult{Code: "INV8K2QZ", Created: true}) {
		t.Fatalf("建码结果字段不符：%+v", result)
	}
}

// TestEnsureCodeIdempotentReplay - 幂等返回（已有 active 码）：created=false
func TestEnsureCodeIdempotentReplay(t *testing.T) {

	doer := &fakeDoer{response: []byte(`{"code":0,"msg":"ok","data":{"code":"INV8K2QZ","created":false}}`)}
	result, err := New(doer).EnsureCode(context.Background())
	if err != nil {
		t.Fatalf("EnsureCode 不应报错：%v", err)
	}
	if result.Created || result.Code != "INV8K2QZ" {
		t.Fatalf("幂等返回不符：%+v", result)
	}
}

// TestEnsureCodeBusinessError - 建码业务失败归一（429 创建限流）
func TestEnsureCodeBusinessError(t *testing.T) {

	failure := []byte(`{"code":"RATE_LIMITED","msg":"创建邀请码过于频繁，请稍后再试！"}`)
	var apiErr *core.Error
	if _, err := New(&fakeDoer{response: failure}).EnsureCode(context.Background()); !errors.As(err, &apiErr) || apiErr.Code != core.ErrorCodeRateLimited {
		t.Fatalf("EnsureCode 业务失败应归一：%v", err)
	}
}
