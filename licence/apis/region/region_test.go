package region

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

// apisCannedRegionJSON - 罐头节点 JSON（村级：带城乡分类）
const apisCannedRegionJSON = `{"code":"330902001001","name":"XX社区","level":5,"levelName":"村级",
	"parentCode":"330902001000","urbanRuralCode":"111","urbanRuralName":"主城区"}`

// apisCannedReceiptJSON - 罐头回执 JSON
const apisCannedReceiptJSON = `{"requestId":"req_region_1","chargeMode":"free_quota","cacheHit":false,
	"quantity":1,"amount":0,"quotaRemaining":9,"balanceAfter":0,"serverTime":1786000000000}`

// TestRegionLookupRequestConstruction - Lookup 请求构造：路径/方法/请求体（只含 code）、显式幂等键透传、
// 节点与路径解析；契约字段数守卫（Region 7 / LookupResult 2）
func TestRegionLookupRequestConstruction(t *testing.T) {

	doer := &fakeDoer{response: []byte(`{"code":0,"msg":"ok","data":{
		"result":{
			"region":` + apisCannedRegionJSON + `,
			"path":[
				{"code":"330000000000","name":"浙江省","level":1,"levelName":"省级","parentCode":"","urbanRuralCode":"","urbanRuralName":""},
				{"code":"330900000000","name":"舟山市","level":2,"levelName":"市级","parentCode":"330000000000","urbanRuralCode":"","urbanRuralName":""},
				{"code":"330902000000","name":"定海区","level":3,"levelName":"县区级","parentCode":"330900000000","urbanRuralCode":"","urbanRuralName":""},
				` + apisCannedRegionJSON + `
			]},
		"receipt":` + apisCannedReceiptJSON + `}}`)}
	resource := New(doer)
	result, receipt, err := resource.Lookup(context.Background(), "330902001001", "req_region_1")
	if err != nil {
		t.Fatalf("Lookup 不应报错：%v", err)
	}
	if doer.method != "POST" || doer.path != lookupPath {
		t.Fatalf("请求路由不符：%s %s", doer.method, doer.path)
	}
	if doer.requestId != "req_region_1" {
		t.Fatalf("显式幂等键应原样透传，实际 %q", doer.requestId)
	}
	if string(doer.body) != `{"code":"330902001001"}` {
		t.Fatalf("请求体应仅含 code：%s", string(doer.body))
	}
	expectedRegion := Region{
		Code: "330902001001", Name: "XX社区", Level: 5, LevelName: "村级",
		ParentCode: "330902001000", UrbanRuralCode: "111", UrbanRuralName: "主城区",
	}
	if !reflect.DeepEqual(result.Region, expectedRegion) {
		t.Fatalf("查询节点不符：%+v（期望 %+v）", result.Region, expectedRegion)
	}
	if len(result.Path) != 4 || result.Path[0].Name != "浙江省" || result.Path[3].Name != "XX社区" {
		t.Fatalf("行政路径不符：%+v", result.Path)
	}
	if receipt.Quantity != 1 || receipt.RequestId != "req_region_1" || receipt.QuotaRemaining != 9 {
		t.Fatalf("回执不符：%+v", receipt)
	}
	// 契约字段数守卫：Region 7 字段、LookupResult 2 字段（与 proto 对齐）
	for name, value := range map[string]any{"Region": Region{}, "LookupResult": LookupResult{}} {
		encoded, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		fields := map[string]any{}
		if err = json.Unmarshal(encoded, &fields); err != nil {
			t.Fatal(err)
		}
		if len(fields) != 7 && name == "Region" {
			t.Fatalf("%s 应为 7 字段，实际 %d：%s", name, len(fields), string(encoded))
		}
		if len(fields) != 2 && name == "LookupResult" {
			t.Fatalf("%s 应为 2 字段，实际 %d：%s", name, len(fields), string(encoded))
		}
	}
}

// TestRegionChildrenRequestConstruction - Children/Provinces 请求构造：空 parentCode 查全国省级列表
// （parent 为 null）、非空查下级；缺省幂等键自动生成；契约字段数守卫（ChildrenResult 3）
func TestRegionChildrenRequestConstruction(t *testing.T) {

	doer := &fakeDoer{response: []byte(`{"code":0,"msg":"ok","data":{
		"result":{
			"parent":{"code":"330900000000","name":"舟山市","level":2,"levelName":"市级","parentCode":"330000000000","urbanRuralCode":"","urbanRuralName":""},
			"level":3,
			"regions":[
				{"code":"330902000000","name":"定海区","level":3,"levelName":"县区级","parentCode":"330900000000","urbanRuralCode":"","urbanRuralName":""},
				{"code":"330903000000","name":"普陀区","level":3,"levelName":"县区级","parentCode":"330900000000","urbanRuralCode":"","urbanRuralName":""}
			]},
		"receipt":` + apisCannedReceiptJSON + `}}`)}
	resource := New(doer)
	result, receipt, err := resource.Children(context.Background(), "330900")
	if err != nil {
		t.Fatalf("Children 不应报错：%v", err)
	}
	if doer.method != "POST" || doer.path != childrenPath {
		t.Fatalf("请求路由不符：%s %s", doer.method, doer.path)
	}
	if string(doer.body) != `{"parentCode":"330900"}` {
		t.Fatalf("请求体应仅含 parentCode：%s", string(doer.body))
	}
	if !strings.HasPrefix(doer.requestId, "req_") || len(doer.requestId) != 36 {
		t.Fatalf("缺省幂等键应自动生成 req_ + 32 位：%q", doer.requestId)
	}
	if result.Parent == nil || result.Parent.Name != "舟山市" || result.Level != 3 || len(result.Regions) != 2 ||
		result.Regions[0].Name != "定海区" || result.Regions[1].Name != "普陀区" {
		t.Fatalf("下级列表结果不符：%+v", result)
	}
	if receipt.Quantity != 1 {
		t.Fatalf("回执不符：%+v", receipt)
	}

	// Provinces 等价于 Children("")；响应 parent 为 null
	doer.response = []byte(`{"code":0,"msg":"ok","data":{
		"result":{"parent":null,"level":1,"regions":[
			{"code":"330000000000","name":"浙江省","level":1,"levelName":"省级","parentCode":"","urbanRuralCode":"","urbanRuralName":""}
		]},
		"receipt":` + apisCannedReceiptJSON + `}}`)
	provinces, _, err := resource.Provinces(context.Background(), "req_region_provinces")
	if err != nil {
		t.Fatalf("Provinces 不应报错：%v", err)
	}
	if string(doer.body) != `{"parentCode":""}` {
		t.Fatalf("全国省级列表请求体 parentCode 应为空串：%s", string(doer.body))
	}
	if doer.requestId != "req_region_provinces" {
		t.Fatalf("显式幂等键应原样透传：%q", doer.requestId)
	}
	if provinces.Parent != nil || provinces.Level != 1 || len(provinces.Regions) != 1 ||
		provinces.Regions[0].Name != "浙江省" {
		t.Fatalf("全国省级列表结果不符：%+v", provinces)
	}
	encoded, err := json.Marshal(ChildrenResult{})
	if err != nil {
		t.Fatal(err)
	}
	fields := map[string]any{}
	if err = json.Unmarshal(encoded, &fields); err != nil {
		t.Fatal(err)
	}
	if len(fields) != 3 {
		t.Fatalf("ChildrenResult 应为 3 字段，实际 %d：%s", len(fields), string(encoded))
	}
}

// TestRegionSearchRequestConstruction - Search 请求构造：关键词/层级/条数透传、截断标记与结果解析；
// 契约字段数守卫（SearchInput 3 / SearchResult 4）
func TestRegionSearchRequestConstruction(t *testing.T) {

	doer := &fakeDoer{response: []byte(`{"code":0,"msg":"ok","data":{
		"result":{"keyword":"舟山","level":2,"truncated":true,"regions":[
			{"code":"330900000000","name":"舟山市","level":2,"levelName":"市级","parentCode":"330000000000","urbanRuralCode":"","urbanRuralName":""}
		]},
		"receipt":` + apisCannedReceiptJSON + `}}`)}
	resource := New(doer)
	result, receipt, err := resource.Search(context.Background(), SearchInput{Keyword: "舟山", Level: LevelCity, Limit: 20}, "req_region_search")
	if err != nil {
		t.Fatalf("Search 不应报错：%v", err)
	}
	if doer.method != "POST" || doer.path != searchPath {
		t.Fatalf("请求路由不符：%s %s", doer.method, doer.path)
	}
	if string(doer.body) != `{"keyword":"舟山","level":2,"limit":20}` {
		t.Fatalf("请求体不符：%s", string(doer.body))
	}
	if doer.requestId != "req_region_search" {
		t.Fatalf("显式幂等键应原样透传：%q", doer.requestId)
	}
	if result.Keyword != "舟山" || result.Level != 2 || !result.Truncated || len(result.Regions) != 1 ||
		result.Regions[0].Code != "330900000000" || result.Regions[0].LevelName != "市级" {
		t.Fatalf("搜索结果不符：%+v", result)
	}
	if receipt.Quantity != 1 {
		t.Fatalf("回执不符：%+v", receipt)
	}
	// 契约字段数守卫：SearchInput 3 字段、SearchResult 4 字段（与 proto 对齐）
	for name, want := range map[string]int{"SearchInput": 3, "SearchResult": 4} {
		var value any = SearchInput{}
		if name == "SearchResult" {
			value = SearchResult{}
		}
		encoded, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		fields := map[string]any{}
		if err = json.Unmarshal(encoded, &fields); err != nil {
			t.Fatal(err)
		}
		if len(fields) != want {
			t.Fatalf("%s 应为 %d 字段，实际 %d：%s", name, want, len(fields), string(encoded))
		}
	}
}

// TestRegionLevelName - 层级名称与平台 RegionLevelName 一致（未知层级返回空串）
func TestRegionLevelName(t *testing.T) {

	cases := map[int]string{
		LevelProvince: "省级", LevelCity: "市级", LevelDistrict: "县区级",
		LevelTown: "乡镇街道级", LevelVillage: "村级", 0: "", 6: "",
	}
	for level, want := range cases {
		if got := LevelName(level); got != want {
			t.Fatalf("LevelName(%d) = %q，期望 %q", level, got, want)
		}
	}
}

// TestRegionBusinessError - 失败信封统一归一为 *apis.Error（NOT_FOUND 未知代码 / INVALID_ARGUMENT 入参）
func TestRegionBusinessError(t *testing.T) {

	failure := []byte(`{"code":"NOT_FOUND","msg":"未找到行政区划代码：999999999999"}`)
	resource := New(&fakeDoer{response: failure})
	var apiErr *core.Error
	if _, _, err := resource.Lookup(context.Background(), "999999"); !errors.As(err, &apiErr) || apiErr.Code != core.ErrorCodeNotFound {
		t.Fatalf("Lookup 业务失败应归一：%v", err)
	}
	if _, _, err := resource.Children(context.Background(), "999999"); !errors.As(err, &apiErr) || apiErr.Code != core.ErrorCodeNotFound {
		t.Fatalf("Children 业务失败应归一：%v", err)
	}
	if _, _, err := resource.Search(context.Background(), SearchInput{Keyword: " "}); !errors.As(err, &apiErr) || apiErr.Code != core.ErrorCodeNotFound {
		t.Fatalf("Search 业务失败应归一：%v", err)
	}
}
