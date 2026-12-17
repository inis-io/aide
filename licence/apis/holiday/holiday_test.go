package holiday

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/inis-io/aide/licence/apis/core"
)

// ============================= 假宿主 =============================

// fakeDoer - 记录调用的假宿主（断言请求构造、幂等键透传与错误归一）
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

// TestHolidayCheckRequestConstruction - Check 请求构造：路径/方法/请求体（只含 date）、显式幂等键透传、
// 结果字段与回执解析；契约字段数守卫（CheckResult 与 proto HolidayCheckResult 同为 7 字段）
func TestHolidayCheckRequestConstruction(t *testing.T) {

	doer := &fakeDoer{response: []byte(`{"code":0,"msg":"ok","data":{
		"result":{"date":"2027-01-01","year":2027,"weekday":5,"isHoliday":true,"isWorkday":false,"name":"元旦","cacheHit":false},
		"receipt":{"requestId":"req_holiday_1","chargeMode":"free_quota","cacheHit":false,"quantity":1,
			"amount":0,"quotaRemaining":9,"balanceAfter":0,"serverTime":1786000000000}}}`)}
	resource := New(doer)
	result, receipt, err := resource.Check(context.Background(), "2027-01-01", "req_holiday_1")
	if err != nil {
		t.Fatalf("Check 不应报错：%v", err)
	}
	if doer.method != "POST" || doer.path != checkPath {
		t.Fatalf("请求路由不符：%s %s", doer.method, doer.path)
	}
	if doer.requestId != "req_holiday_1" {
		t.Fatalf("显式幂等键应原样透传，实际 %q", doer.requestId)
	}
	if string(doer.body) != `{"date":"2027-01-01"}` {
		t.Fatalf("请求体应仅含 date：%s", string(doer.body))
	}
	expected := CheckResult{
		Date: "2027-01-01", Year: 2027, Weekday: 5, IsHoliday: true, IsWorkday: false, Name: "元旦", CacheHit: false,
	}
	if !reflect.DeepEqual(result, expected) {
		t.Fatalf("单日判定结果不符：%+v（期望 %+v）", result, expected)
	}
	if receipt.Quantity != 1 || receipt.ChargeMode != "free_quota" || receipt.RequestId != "req_holiday_1" {
		t.Fatalf("回执不符：%+v", receipt)
	}
	// 契约字段数守卫：CheckResult 与 proto HolidayCheckResult 同为 7 字段
	encoded, err := json.Marshal(CheckResult{})
	if err != nil {
		t.Fatal(err)
	}
	fields := map[string]any{}
	if err = json.Unmarshal(encoded, &fields); err != nil {
		t.Fatal(err)
	}
	if len(fields) != 7 {
		t.Fatalf("CheckResult 应为 7 字段，实际 %d：%s", len(fields), string(encoded))
	}
}

// TestHolidayYearRequestConstruction - Year 请求构造：路径/方法/请求体（只含 year）、缺省幂等键自动生成、
// 整年安排两区间数组与回执解析；契约字段数守卫（YearResult 4 / Period 4）
func TestHolidayYearRequestConstruction(t *testing.T) {

	doer := &fakeDoer{response: []byte(`{"code":0,"msg":"ok","data":{
		"result":{"year":2027,
			"holidays":[{"name":"元旦","startDate":"2027-01-01","endDate":"2027-01-03","days":3},
				{"name":"春节","startDate":"2027-02-05","endDate":"2027-02-13","days":9}],
			"workdays":[{"name":"春节","startDate":"2027-01-31","endDate":"2027-01-31","days":1}],
			"cacheHit":true},
		"receipt":{"requestId":"req_x","chargeMode":"free_quota","cacheHit":true,"quantity":1,
			"amount":0,"quotaRemaining":8,"balanceAfter":0,"serverTime":1786000000000}}}`)}
	resource := New(doer)
	result, receipt, err := resource.Year(context.Background(), 2027)
	if err != nil {
		t.Fatalf("Year 不应报错：%v", err)
	}
	if doer.method != "POST" || doer.path != yearPath {
		t.Fatalf("请求路由不符：%s %s", doer.method, doer.path)
	}
	if string(doer.body) != `{"year":2027}` {
		t.Fatalf("请求体应仅含 year：%s", string(doer.body))
	}
	if !strings.HasPrefix(doer.requestId, "req_") || len(doer.requestId) != 36 {
		t.Fatalf("缺省幂等键应自动生成 req_ + 32 位：%q", doer.requestId)
	}
	expected := YearResult{
		Year: 2027,
		Holidays: []Period{
			{Name: "元旦", StartDate: "2027-01-01", EndDate: "2027-01-03", Days: 3},
			{Name: "春节", StartDate: "2027-02-05", EndDate: "2027-02-13", Days: 9},
		},
		Workdays: []Period{{Name: "春节", StartDate: "2027-01-31", EndDate: "2027-01-31", Days: 1}},
		CacheHit: true,
	}
	if !reflect.DeepEqual(result, expected) {
		t.Fatalf("整年安排结果不符：%+v（期望 %+v）", result, expected)
	}
	if receipt.Quantity != 1 || receipt.CacheHit != true || receipt.QuotaRemaining != 8 {
		t.Fatalf("回执不符：%+v", receipt)
	}
	// 契约字段数守卫：YearResult 4 字段、Period 4 字段（与 proto 对齐）
	for name, value := range map[string]any{"YearResult": YearResult{}, "Period": Period{}} {
		encoded, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		fields := map[string]any{}
		if err = json.Unmarshal(encoded, &fields); err != nil {
			t.Fatal(err)
		}
		if len(fields) != 4 {
			t.Fatalf("%s 应为 4 字段，实际 %d：%s", name, len(fields), string(encoded))
		}
	}
}

// TestHolidayBusinessError - 失败信封统一归一为 *apis.Error（NOT_FOUND 未发布年份 / INVALID_ARGUMENT 入参）
func TestHolidayBusinessError(t *testing.T) {

	failure := []byte(`{"code":"NOT_FOUND","msg":"2099 年法定节假日数据尚未发布，请稍后再试！"}`)
	resource := New(&fakeDoer{response: failure})
	var apiErr *core.Error
	if _, _, err := resource.Check(context.Background(), "2099-01-01"); !errors.As(err, &apiErr) || apiErr.Code != core.ErrorCodeNotFound {
		t.Fatalf("Check 业务失败应归一：%v", err)
	}
	if _, _, err := resource.Year(context.Background(), 2099); !errors.As(err, &apiErr) || apiErr.Code != core.ErrorCodeNotFound {
		t.Fatalf("Year 业务失败应归一：%v", err)
	}
}
