package runtime

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/inis-io/aide/licence/apis"
	"github.com/inis-io/aide/licence/apis/email"
	"github.com/inis-io/aide/licence/apis/holiday"
	"github.com/inis-io/aide/licence/apis/iplocate"
	"github.com/inis-io/aide/licence/apis/referral"
	"github.com/inis-io/aide/licence/apis/region"
	"github.com/inis-io/aide/licence/apis/signin"
	apisv1 "github.com/inis-io/aide/licence/proto/apis/v1"
	LicenceProtocol "github.com/inis-io/aide/licence/protocol"
	"github.com/spf13/cast"
	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/structpb"
)

// 本文件覆盖 API 商城四路径（invoke / ip-locate/query / mail-send/send / usage）的 SDK 传输绑定：
// 同一组用例分别跑 HTTP httptest 与 gRPC bufconn（licence/AGENTS.md 双协议同组用例纪律），
// 断言结果字段、幂等键透传、业务错误等价与未激活闸门在两种传输下逐项一致。
// 假平台按「服务端视角」自声明字段名（不复用 apis 包类型），避免客户端字段漂移自我掩盖。

// ============================= 假平台罐头数据 =============================

const (
	// apisCannedChargeMode - 罐头回执计费模式
	apisCannedChargeMode = "subscription_quota"
	// apisCannedQuotaRemaining - 罐头回执订阅额度余量
	apisCannedQuotaRemaining = 9832
	// apisCannedServerTime - 罐头回执服务端时间（毫秒）
	apisCannedServerTime = 1786000000000
	// apisCannedCount - 罐头分页总条数
	apisCannedCount = 42
)

// apisCannedIPLocate - 假平台归属地出参（字段名与 proto IPLocateResult / 后端 provider 逐字对齐）
type apisCannedIPLocate struct {
	Ip        string `json:"ip"`
	Nation    string `json:"nation"`
	Province  string `json:"province"`
	City      string `json:"city"`
	Adcode    string `json:"adcode"`
	Rectangle string `json:"rectangle"`
	Isp       string `json:"isp"`
	Source    string `json:"source"`
	CacheHit  bool   `json:"cacheHit"`
	Stale     bool   `json:"stale"`
}

// apisCannedMailSend - 假平台邮件代发出参（字段名与 proto MailSendResult / 后端 provider 逐字对齐）
type apisCannedMailSend struct {
	Sent       int32    `json:"sent"`
	Recipients []string `json:"recipients"`
	Subject    string   `json:"subject"`
}

// apisCannedMailSendOf - 罐头代发出参：收件人回显请求值（证明入参真实抵达服务端）、发送数 = 收件人数、
// 主题取服务端归一后的值（回显请求主题的去空白形态）
func apisCannedMailSendOf(to []string, subject string) apisCannedMailSend {
	return apisCannedMailSend{Sent: int32(len(to)), Recipients: to, Subject: strings.TrimSpace(subject)}
}

// apisCannedHolidayCheck - 假平台单日判定出参（字段名与 proto HolidayCheckResult / 后端 provider 逐字对齐）
type apisCannedHolidayCheck struct {
	Date      string `json:"date"`
	Year      int32  `json:"year"`
	Weekday   int32  `json:"weekday"`
	IsHoliday bool   `json:"isHoliday"`
	IsWorkday bool   `json:"isWorkday"`
	Name      string `json:"name"`
	CacheHit  bool   `json:"cacheHit"`
}

// apisCannedHolidayPeriod - 假平台节假日区间（字段名与 proto HolidayPeriod / 后端 provider 逐字对齐）
type apisCannedHolidayPeriod struct {
	Name      string `json:"name"`
	StartDate string `json:"startDate"`
	EndDate   string `json:"endDate"`
	Days      int32  `json:"days"`
}

// apisCannedHolidayYear - 假平台整年安排出参（字段名与 proto HolidayYearResult / 后端 provider 逐字对齐）
type apisCannedHolidayYear struct {
	Year     int32                     `json:"year"`
	Holidays []apisCannedHolidayPeriod `json:"holidays"`
	Workdays []apisCannedHolidayPeriod `json:"workdays"`
	CacheHit bool                      `json:"cacheHit"`
}

// apisCannedHolidayCheckOf - 罐头单日判定：日期回显请求值（证明入参真实抵达服务端），其余固定
func apisCannedHolidayCheckOf(date string) apisCannedHolidayCheck {
	return apisCannedHolidayCheck{
		Date: date, Year: 2027, Weekday: 5, IsHoliday: true, IsWorkday: false, Name: "元旦", CacheHit: false,
	}
}

// apisCannedHolidayYearOf - 罐头整年安排：年份回显请求值，固定两条放假区间 + 一条调休上班日
func apisCannedHolidayYearOf(year int32) apisCannedHolidayYear {
	return apisCannedHolidayYear{
		Year: year,
		Holidays: []apisCannedHolidayPeriod{
			{Name: "元旦", StartDate: "2027-01-01", EndDate: "2027-01-03", Days: 3},
			{Name: "春节", StartDate: "2027-02-05", EndDate: "2027-02-13", Days: 9},
		},
		Workdays: []apisCannedHolidayPeriod{
			{Name: "春节", StartDate: "2027-01-31", EndDate: "2027-01-31", Days: 1},
		},
		CacheHit: true,
	}
}

// apisCannedRegion - 假平台行政区划节点出参（字段名与 proto RegionView / 后端 provider 逐字对齐）
type apisCannedRegion struct {
	Code           string `json:"code"`
	Name           string `json:"name"`
	Level          int32  `json:"level"`
	LevelName      string `json:"levelName"`
	ParentCode     string `json:"parentCode"`
	UrbanRuralCode string `json:"urbanRuralCode"`
	UrbanRuralName string `json:"urbanRuralName"`
}

// apisCannedRegionLookup - 假平台按代码查询出参（字段名与 proto RegionLookupResult 逐字对齐）
type apisCannedRegionLookup struct {
	Region apisCannedRegion   `json:"region"`
	Path   []apisCannedRegion `json:"path"`
}

// apisCannedRegionChildren - 假平台下级列表出参（字段名与 proto RegionChildrenResult 逐字对齐；
// parent 为 null 表示查询全国省级列表）
type apisCannedRegionChildren struct {
	Parent  *apisCannedRegion  `json:"parent"`
	Level   int32              `json:"level"`
	Regions []apisCannedRegion `json:"regions"`
}

// apisCannedRegionSearch - 假平台搜索出参（字段名与 proto RegionSearchResult 逐字对齐）
type apisCannedRegionSearch struct {
	Keyword   string             `json:"keyword"`
	Level     int32              `json:"level"`
	Truncated bool               `json:"truncated"`
	Regions   []apisCannedRegion `json:"regions"`
}

// apisCannedRegionOf - 罐头行政区划节点：代码回显请求值（证明入参真实抵达服务端），其余固定
func apisCannedRegionOf(code string) apisCannedRegion {
	return apisCannedRegion{
		Code: code, Name: "XX社区", Level: 5, LevelName: "村级", ParentCode: "330902000000",
		UrbanRuralCode: "111", UrbanRuralName: "主城区",
	}
}

// apisCannedRegionLookupOf - 罐头按代码查询：命中节点代码回显请求值 + 固定四级路径
func apisCannedRegionLookupOf(code string) apisCannedRegionLookup {
	return apisCannedRegionLookup{
		Region: apisCannedRegionOf(code),
		Path: []apisCannedRegion{
			{Code: "330000000000", Name: "浙江省", Level: 1, LevelName: "省级"},
			{Code: "330900000000", Name: "舟山市", Level: 2, LevelName: "市级", ParentCode: "330000000000"},
			{Code: "330902000000", Name: "定海区", Level: 3, LevelName: "县区级", ParentCode: "330900000000"},
			apisCannedRegionOf(code),
		},
	}
}

// apisCannedRegionChildrenOf - 罐头下级列表：parentCode 为空返回全国省级列表（parent 为 nil），
// 否则返回固定市级节点 + 两个县区下级（parentCode 回显请求值）
func apisCannedRegionChildrenOf(parentCode string) apisCannedRegionChildren {
	if parentCode == "" {
		return apisCannedRegionChildren{
			Parent: nil, Level: 1,
			Regions: []apisCannedRegion{
				{Code: "330000000000", Name: "浙江省", Level: 1, LevelName: "省级"},
				{Code: "440000000000", Name: "广东省", Level: 1, LevelName: "省级"},
			},
		}
	}
	return apisCannedRegionChildren{
		Parent: &apisCannedRegion{
			Code: parentCode, Name: "舟山市", Level: 2, LevelName: "市级", ParentCode: "330000000000",
		},
		Level: 3,
		Regions: []apisCannedRegion{
			{Code: "330902000000", Name: "定海区", Level: 3, LevelName: "县区级", ParentCode: parentCode},
			{Code: "330903000000", Name: "普陀区", Level: 3, LevelName: "县区级", ParentCode: parentCode},
		},
	}
}

// apisCannedRegionSearchOf - 罐头搜索：关键词/层级回显请求值，limit=1 时置截断标记，固定返回舟山市
func apisCannedRegionSearchOf(keyword string, level, limit int32) apisCannedRegionSearch {
	return apisCannedRegionSearch{
		Keyword: keyword, Level: level, Truncated: limit == 1,
		Regions: []apisCannedRegion{
			{Code: "330900000000", Name: "舟山市", Level: 2, LevelName: "市级", ParentCode: "330000000000"},
		},
	}
}

// apisCannedReceipt - 假平台计量回执（字段名与 proto Receipt / 后端 metering.Receipt 逐字对齐）
type apisCannedReceipt struct {
	RequestId      string `json:"requestId"`
	ChargeMode     string `json:"chargeMode"`
	CacheHit       bool   `json:"cacheHit"`
	Quantity       int64  `json:"quantity"`
	Amount         int64  `json:"amount"`
	QuotaRemaining int64  `json:"quotaRemaining"`
	BalanceAfter   int64  `json:"balanceAfter"`
	ServerTime     int64  `json:"serverTime"`
}

// apisCannedUsageRow - 假平台流水行（字段名与 proto UsageRecord / 平台 ApisUsageRecord 逐字对齐）
type apisCannedUsageRow struct {
	Id           int64  `json:"id"`
	RequestId    string `json:"requestId"`
	UserId       int64  `json:"userId"`
	Capability   string `json:"capability"`
	ProductId    int64  `json:"productId"`
	ActivationNo string `json:"activationNo"`
	SubId        int64  `json:"subId"`
	Quantity     int64  `json:"quantity"`
	ChargeMode   string `json:"chargeMode"`
	CacheHit     bool   `json:"cacheHit"`
	Amount       int64  `json:"amount"`
	Result       string `json:"result"`
	UpstreamMs   int64  `json:"upstreamMs"`
	CreateAt     int64  `json:"createAt"`
	Asset        string `json:"asset"`
	PointsAmount int64  `json:"pointsAmount"`
	ListAmount   int64  `json:"listAmount"`
}

// apisCannedLocate - 罐头归属地（ip 回显请求值，其余固定）
func apisCannedLocate(ip string) apisCannedIPLocate {
	return apisCannedIPLocate{
		Ip: ip, Nation: "中国", Province: "浙江省", City: "杭州市", Adcode: "330100",
		Rectangle: "119.9,29.9;120.4,30.4", Isp: "", Source: "amap", CacheHit: true, Stale: false,
	}
}

// apisCannedReceiptOf - 罐头回执（requestId 原样回显调用级幂等键：证明键真实抵达服务端）
func apisCannedReceiptOf(requestId string) apisCannedReceipt {
	return apisCannedReceipt{
		RequestId: requestId, ChargeMode: apisCannedChargeMode, CacheHit: true, Quantity: 1,
		Amount: 0, QuotaRemaining: apisCannedQuotaRemaining, BalanceAfter: 0, ServerTime: apisCannedServerTime,
	}
}

// apisUsageFilter - 假平台解析出的 Usage 查询条件（HTTP 从 query、gRPC 从 UsageRequest 取，
// 同一结构保证两协议回显一致）
type apisUsageFilter struct {
	Page       int
	Capability string
	ProductId  int64
	ChargeMode string
	RequestId  string
	CreateAt   int64
}

// apisCannedUsageRowOf - 罐头流水行：把查询条件回显进行（断言筛选条件确实抵达服务端）
func apisCannedUsageRowOf(filter apisUsageFilter) apisCannedUsageRow {
	return apisCannedUsageRow{
		Id: 7, RequestId: "req_row_0001", UserId: 9, Capability: filter.Capability,
		ProductId: filter.ProductId, ActivationNo: "ACT-2026-000001", SubId: 0, Quantity: 1,
		ChargeMode: filter.ChargeMode, CacheHit: true, Amount: 0, Result: "success",
		UpstreamMs: 12, CreateAt: filter.CreateAt,
		Asset: "points", PointsAmount: 5000, ListAmount: 100,
	}
}

// ============================= 客户端侧期望值（apis 包类型） =============================

// apisExpectedLocate - 客户端应解析出的归属地结果（iplocate 能力子包类型）
func apisExpectedLocate(ip string) iplocate.Result {
	canned := apisCannedLocate(ip)
	return iplocate.Result{
		Ip: canned.Ip, Nation: canned.Nation, Province: canned.Province, City: canned.City,
		Adcode: canned.Adcode, Rectangle: canned.Rectangle, Isp: canned.Isp, Source: canned.Source,
		CacheHit: canned.CacheHit, Stale: canned.Stale,
	}
}

// apisExpectedReceipt - 客户端应解析出的计量回执
func apisExpectedReceipt(requestId string) apis.Receipt {
	canned := apisCannedReceiptOf(requestId)
	return apis.Receipt{
		RequestId: canned.RequestId, ChargeMode: canned.ChargeMode, CacheHit: canned.CacheHit,
		Quantity: canned.Quantity, Amount: canned.Amount, QuotaRemaining: canned.QuotaRemaining,
		BalanceAfter: canned.BalanceAfter, ServerTime: canned.ServerTime,
	}
}

// apisExpectedMailSend - 客户端应解析出的代发结果（email 能力子包类型）
func apisExpectedMailSend(canned apisCannedMailSend) email.Result {
	return email.Result{Sent: int(canned.Sent), Recipients: canned.Recipients, Subject: canned.Subject}
}

// apisExpectedHolidayCheck - 客户端应解析出的单日判定结果（holiday 能力子包类型）
func apisExpectedHolidayCheck(date string) holiday.CheckResult {
	canned := apisCannedHolidayCheckOf(date)
	return holiday.CheckResult{
		Date: canned.Date, Year: int(canned.Year), Weekday: int(canned.Weekday),
		IsHoliday: canned.IsHoliday, IsWorkday: canned.IsWorkday, Name: canned.Name, CacheHit: canned.CacheHit,
	}
}

// apisExpectedHolidayYear - 客户端应解析出的整年安排结果（holiday 能力子包类型）
func apisExpectedHolidayYear(year int) holiday.YearResult {
	canned := apisCannedHolidayYearOf(int32(year))
	convert := func(periods []apisCannedHolidayPeriod) []holiday.Period {
		items := make([]holiday.Period, 0, len(periods))
		for _, period := range periods {
			items = append(items, holiday.Period{
				Name: period.Name, StartDate: period.StartDate, EndDate: period.EndDate, Days: int(period.Days),
			})
		}
		return items
	}
	return holiday.YearResult{
		Year: int(canned.Year), Holidays: convert(canned.Holidays), Workdays: convert(canned.Workdays),
		CacheHit: canned.CacheHit,
	}
}

// apisExpectedRegion - 客户端应解析出的行政区划节点（region 能力子包类型）
func apisExpectedRegion(canned apisCannedRegion) region.Region {
	return region.Region{
		Code: canned.Code, Name: canned.Name, Level: int(canned.Level), LevelName: canned.LevelName,
		ParentCode: canned.ParentCode, UrbanRuralCode: canned.UrbanRuralCode, UrbanRuralName: canned.UrbanRuralName,
	}
}

// apisExpectedRegionLookup - 客户端应解析出的按代码查询结果
func apisExpectedRegionLookup(code string) region.LookupResult {
	canned := apisCannedRegionLookupOf(code)
	path := make([]region.Region, 0, len(canned.Path))
	for _, item := range canned.Path {
		path = append(path, apisExpectedRegion(item))
	}
	return region.LookupResult{Region: apisExpectedRegion(canned.Region), Path: path}
}

// apisExpectedRegionChildren - 客户端应解析出的下级列表结果
func apisExpectedRegionChildren(parentCode string) region.ChildrenResult {
	canned := apisCannedRegionChildrenOf(parentCode)
	result := region.ChildrenResult{Level: int(canned.Level)}
	if canned.Parent != nil {
		parent := apisExpectedRegion(*canned.Parent)
		result.Parent = &parent
	}
	result.Regions = make([]region.Region, 0, len(canned.Regions))
	for _, item := range canned.Regions {
		result.Regions = append(result.Regions, apisExpectedRegion(item))
	}
	return result
}

// apisExpectedRegionSearch - 客户端应解析出的搜索
func apisExpectedRegionSearch(keyword string, level, limit int32) region.SearchResult {
	canned := apisCannedRegionSearchOf(keyword, level, limit)
	result := region.SearchResult{
		Keyword: canned.Keyword, Level: int(canned.Level), Truncated: canned.Truncated,
	}
	result.Regions = make([]region.Region, 0, len(canned.Regions))
	for _, item := range canned.Regions {
		result.Regions = append(result.Regions, apisExpectedRegion(item))
	}
	return result
}

// apisExpectedUsageRow - 客户端应解析出的流水行
func apisExpectedUsageRow(filter apisUsageFilter) apis.UsageRecord {
	canned := apisCannedUsageRowOf(filter)
	return apis.UsageRecord{
		Id: canned.Id, RequestId: canned.RequestId, UserId: canned.UserId, Capability: canned.Capability,
		ProductId: canned.ProductId, ActivationNo: canned.ActivationNo, SubId: canned.SubId,
		Quantity: canned.Quantity, ChargeMode: canned.ChargeMode, CacheHit: canned.CacheHit,
		Amount: canned.Amount, Result: canned.Result, UpstreamMs: canned.UpstreamMs, CreateAt: canned.CreateAt,
		Asset: canned.Asset, PointsAmount: canned.PointsAmount, ListAmount: canned.ListAmount,
	}
}

// ============================= 假平台模型（HTTP 与 gRPC 共用） =============================

// apisFake - API 商城运行面假平台：四能力的罐头响应 + 请求留痕 + 失败态开关。
// HTTP handler 与 gRPC server 共用本模型，保证「同一组用例跑两协议」时服务端行为同源。
type apisFake struct {
	// t - 用例句柄（HTTP handler 在服务端 goroutine 内运行，失败用 Errorf 记录）
	t *testing.T
	// mu - 状态与留痕读写锁
	mu sync.Mutex
	// clientPublicKey - SDK 客户端验签公钥（假平台复核请求签名，证明幂等键不进 canonical）
	clientPublicKey string
	// failCode/failMsg/failDetail - 非空时返回业务失败
	failCode   string
	failMsg    string
	failDetail map[string]any
	// requests - 请求留痕（幂等键为 HTTP 头 X-Request-Id / gRPC metadata x-request-id）
	requests []apisFakeRequest
	// mailBodies - 邮件代发请求体留痕（仅 /api/v1/apis/mail-send/send 路径填充：HTTP 取请求原文、
	// gRPC 取 proto 请求字段，两协议同形比对——证明 typed 请求体与 gRPC 映射逐字段一致）
	mailBodies []apisFakeMailBody
	// holidayChecks - 法定节假日单日判定请求体留痕（HTTP 取请求原文 / gRPC 取 proto 字段，两协议同形比对）
	holidayChecks []apisFakeHolidayCheckBody
	// holidayYears - 法定节假日整年安排请求体留痕（同上）
	holidayYears []apisFakeHolidayYearBody
	// regionLookups - 行政区划按代码查询请求体留痕（HTTP 取请求原文 / gRPC 取 proto 字段，两协议同形比对）
	regionLookups []apisFakeRegionLookupBody
	// regionChildrens - 行政区划下级列表请求体留痕（同上）
	regionChildrens []apisFakeRegionChildrenBody
	// regionSearches - 行政区划搜索请求体留痕（同上）
	regionSearches []apisFakeRegionSearchBody
}

// apisFakeHolidayCheckBody - 假平台收到的节假日单日判定请求体（字段与平台 typed 入口 / proto HolidayCheckRequest 一致）
type apisFakeHolidayCheckBody struct {
	Date string `json:"date"`
}

// apisFakeHolidayYearBody - 假平台收到的节假日整年安排请求体（字段与平台 typed 入口 / proto HolidayYearRequest 一致）
type apisFakeHolidayYearBody struct {
	Year int32 `json:"year"`
}

// apisFakeRegionLookupBody - 假平台收到的行政区划按代码查询请求体（字段与平台 typed 入口 / proto RegionLookupRequest 一致）
type apisFakeRegionLookupBody struct {
	Code string `json:"code"`
}

// apisFakeRegionChildrenBody - 假平台收到的行政区划下级列表请求体（字段与平台 typed 入口 / proto RegionChildrenRequest 一致）
type apisFakeRegionChildrenBody struct {
	ParentCode string `json:"parentCode"`
}

// apisFakeRegionSearchBody - 假平台收到的行政区划搜索请求体（字段与平台 typed 入口 / proto RegionSearchRequest 一致）
type apisFakeRegionSearchBody struct {
	Keyword string `json:"keyword"`
	Level   int32  `json:"level"`
	Limit   int32  `json:"limit"`
}

// apisFakeMailBody - 假平台收到的代发请求体（字段与平台 typed 入口 / proto MailSendRequest 一致）
type apisFakeMailBody struct {
	To      []string `json:"to"`
	Subject string   `json:"subject"`
	Content string   `json:"content"`
	Html    bool     `json:"html"`
}

// apisFakeRequest - 单向请求留痕
type apisFakeRequest struct {
	method    string
	path      string
	requestId string
}

// newApisFake - 新建假平台模型
func newApisFake(t *testing.T) *apisFake {
	return &apisFake{t: t}
}

// setClientPublicKey - 注入 SDK 客户端验签公钥
func (this *apisFake) setClientPublicKey(publicKey string) {
	this.mu.Lock()
	defer this.mu.Unlock()
	this.clientPublicKey = publicKey
}

// publicKey - 读取验签公钥
func (this *apisFake) publicKey() string {
	this.mu.Lock()
	defer this.mu.Unlock()
	return this.clientPublicKey
}

// record - 记录一次请求
func (this *apisFake) record(method, path, requestId string) {
	this.mu.Lock()
	defer this.mu.Unlock()
	this.requests = append(this.requests, apisFakeRequest{method: method, path: path, requestId: requestId})
}

// recordMail - 记录一次代发请求体（仅 mail-send/send 路径调用）
func (this *apisFake) recordMail(body apisFakeMailBody) {
	this.mu.Lock()
	defer this.mu.Unlock()
	this.mailBodies = append(this.mailBodies, body)
}

// lastMailBody - 最近一次代发请求体（无请求即测试失败）
func (this *apisFake) lastMailBody(t *testing.T) apisFakeMailBody {
	t.Helper()
	this.mu.Lock()
	defer this.mu.Unlock()
	if len(this.mailBodies) == 0 {
		t.Fatalf("假平台未收到代发请求体")
	}
	return this.mailBodies[len(this.mailBodies)-1]
}

// recordHolidayCheck - 记录一次节假日单日判定请求体
func (this *apisFake) recordHolidayCheck(body apisFakeHolidayCheckBody) {
	this.mu.Lock()
	defer this.mu.Unlock()
	this.holidayChecks = append(this.holidayChecks, body)
}

// lastHolidayCheck - 最近一次节假日单日判定请求体（无请求即测试失败）
func (this *apisFake) lastHolidayCheck(t *testing.T) apisFakeHolidayCheckBody {
	t.Helper()
	this.mu.Lock()
	defer this.mu.Unlock()
	if len(this.holidayChecks) == 0 {
		t.Fatalf("假平台未收到节假日单日判定请求体")
	}
	return this.holidayChecks[len(this.holidayChecks)-1]
}

// recordHolidayYear - 记录一次节假日整年安排请求体
func (this *apisFake) recordHolidayYear(body apisFakeHolidayYearBody) {
	this.mu.Lock()
	defer this.mu.Unlock()
	this.holidayYears = append(this.holidayYears, body)
}

// lastHolidayYear - 最近一次节假日整年安排请求体（无请求即测试失败）
func (this *apisFake) lastHolidayYear(t *testing.T) apisFakeHolidayYearBody {
	t.Helper()
	this.mu.Lock()
	defer this.mu.Unlock()
	if len(this.holidayYears) == 0 {
		t.Fatalf("假平台未收到节假日整年安排请求体")
	}
	return this.holidayYears[len(this.holidayYears)-1]
}

// recordRegionLookup - 记录一次行政区划按代码查询请求体
func (this *apisFake) recordRegionLookup(body apisFakeRegionLookupBody) {
	this.mu.Lock()
	defer this.mu.Unlock()
	this.regionLookups = append(this.regionLookups, body)
}

// lastRegionLookup - 最近一次行政区划按代码查询请求体（无请求即测试失败）
func (this *apisFake) lastRegionLookup(t *testing.T) apisFakeRegionLookupBody {
	t.Helper()
	this.mu.Lock()
	defer this.mu.Unlock()
	if len(this.regionLookups) == 0 {
		t.Fatalf("假平台未收到行政区划按代码查询请求体")
	}
	return this.regionLookups[len(this.regionLookups)-1]
}

// recordRegionChildren - 记录一次行政区划下级列表请求体
func (this *apisFake) recordRegionChildren(body apisFakeRegionChildrenBody) {
	this.mu.Lock()
	defer this.mu.Unlock()
	this.regionChildrens = append(this.regionChildrens, body)
}

// lastRegionChildren - 最近一次行政区划下级列表请求体（无请求即测试失败）
func (this *apisFake) lastRegionChildren(t *testing.T) apisFakeRegionChildrenBody {
	t.Helper()
	this.mu.Lock()
	defer this.mu.Unlock()
	if len(this.regionChildrens) == 0 {
		t.Fatalf("假平台未收到行政区划下级列表请求体")
	}
	return this.regionChildrens[len(this.regionChildrens)-1]
}

// recordRegionSearch - 记录一次行政区划搜索请求体
func (this *apisFake) recordRegionSearch(body apisFakeRegionSearchBody) {
	this.mu.Lock()
	defer this.mu.Unlock()
	this.regionSearches = append(this.regionSearches, body)
}

// lastRegionSearch - 最近一次行政区划搜索请求体（无请求即测试失败）
func (this *apisFake) lastRegionSearch(t *testing.T) apisFakeRegionSearchBody {
	t.Helper()
	this.mu.Lock()
	defer this.mu.Unlock()
	if len(this.regionSearches) == 0 {
		t.Fatalf("假平台未收到行政区划搜索请求体")
	}
	return this.regionSearches[len(this.regionSearches)-1]
}

// setFailure - 设置业务失败态（后续请求按该业务码拒绝）
func (this *apisFake) setFailure(code, message string, detail map[string]any) {
	this.mu.Lock()
	defer this.mu.Unlock()
	this.failCode, this.failMsg, this.failDetail = code, message, detail
}

// snapshotFailure - 读取当前失败态
func (this *apisFake) snapshotFailure() (string, string, map[string]any) {
	this.mu.Lock()
	defer this.mu.Unlock()
	return this.failCode, this.failMsg, this.failDetail
}

// requestsSnapshot - 请求留痕副本
func (this *apisFake) requestsSnapshot() []apisFakeRequest {
	this.mu.Lock()
	defer this.mu.Unlock()
	return append([]apisFakeRequest(nil), this.requests...)
}

// lastRequest - 最近一次请求（无请求即测试失败）
func (this *apisFake) lastRequest(t *testing.T) apisFakeRequest {
	t.Helper()
	requests := this.requestsSnapshot()
	if len(requests) == 0 {
		t.Fatalf("假平台未收到任何请求")
	}
	return requests[len(requests)-1]
}

// ============================= 假平台 HTTP 侧 =============================

// serveHTTP - 假平台 HTTP 适配：签名复核 → 失败态/成功态信封（{code,msg,data,detail}）
func (this *apisFake) serveHTTP(writer http.ResponseWriter, request *http.Request) {
	body, _ := io.ReadAll(request.Body)
	// 注意：URL.Path（不含 query）与 gRPC 侧 record 的路径同形，便于两协议逐项对照
	if !this.verifyHTTP(request, body) {
		return
	}
	this.record(request.Method, request.URL.Path, request.Header.Get(apisRequestIDHeader))
	if code, message, detail := this.snapshotFailure(); code != "" {
		this.writeFailureEnvelope(writer, code, message, detail)
		return
	}
	query := request.URL.Query()
	switch request.URL.Path {
	case "/api/v1/apis/ip-locate/query":
		var input struct {
			Ip string `json:"ip"`
		}
		_ = json.Unmarshal(body, &input)
		this.writeSuccessEnvelope(writer, map[string]any{
			"result": apisCannedLocate(input.Ip), "receipt": apisCannedReceiptOf(request.Header.Get(apisRequestIDHeader)),
		})
	case "/api/v1/apis/mail-send/send":
		var input apisFakeMailBody
		_ = json.Unmarshal(body, &input)
		this.recordMail(input)
		this.writeSuccessEnvelope(writer, map[string]any{
			"result":  apisCannedMailSendOf(input.To, input.Subject),
			"receipt": apisCannedReceiptOf(request.Header.Get(apisRequestIDHeader)),
		})
	case "/api/v1/apis/cn-holiday/check":
		var input apisFakeHolidayCheckBody
		_ = json.Unmarshal(body, &input)
		this.recordHolidayCheck(input)
		this.writeSuccessEnvelope(writer, map[string]any{
			"result":  apisCannedHolidayCheckOf(input.Date),
			"receipt": apisCannedReceiptOf(request.Header.Get(apisRequestIDHeader)),
		})
	case "/api/v1/apis/cn-holiday/year":
		var input apisFakeHolidayYearBody
		_ = json.Unmarshal(body, &input)
		this.recordHolidayYear(input)
		this.writeSuccessEnvelope(writer, map[string]any{
			"result":  apisCannedHolidayYearOf(input.Year),
			"receipt": apisCannedReceiptOf(request.Header.Get(apisRequestIDHeader)),
		})
	case "/api/v1/apis/cn-region/lookup":
		var input apisFakeRegionLookupBody
		_ = json.Unmarshal(body, &input)
		this.recordRegionLookup(input)
		this.writeSuccessEnvelope(writer, map[string]any{
			"result":  apisCannedRegionLookupOf(input.Code),
			"receipt": apisCannedReceiptOf(request.Header.Get(apisRequestIDHeader)),
		})
	case "/api/v1/apis/cn-region/children":
		var input apisFakeRegionChildrenBody
		_ = json.Unmarshal(body, &input)
		this.recordRegionChildren(input)
		this.writeSuccessEnvelope(writer, map[string]any{
			"result":  apisCannedRegionChildrenOf(input.ParentCode),
			"receipt": apisCannedReceiptOf(request.Header.Get(apisRequestIDHeader)),
		})
	case "/api/v1/apis/cn-region/search":
		var input apisFakeRegionSearchBody
		_ = json.Unmarshal(body, &input)
		this.recordRegionSearch(input)
		this.writeSuccessEnvelope(writer, map[string]any{
			"result":  apisCannedRegionSearchOf(input.Keyword, input.Level, input.Limit),
			"receipt": apisCannedReceiptOf(request.Header.Get(apisRequestIDHeader)),
		})
	case "/api/v1/apis/invoke":
		var input struct {
			Capability string         `json:"capability"`
			Action     string         `json:"action"`
			Params     map[string]any `json:"params"`
			ProductId  int64          `json:"productId"`
			Quantity   int64          `json:"quantity"`
		}
		_ = json.Unmarshal(body, &input)
		params := input.Params
		if params == nil {
			params = map[string]any{}
		}
		this.writeSuccessEnvelope(writer, map[string]any{
			"result": map[string]any{
				"capability": input.Capability, "action": input.Action, "params": params,
				"productId": input.ProductId, "quantity": input.Quantity,
			},
			"receipt": apisCannedReceiptOf(request.Header.Get(apisRequestIDHeader)),
		})
	case "/api/v1/apis/usage":
		filter := apisUsageFilter{
			Page:       cast.ToInt(query.Get("page")),
			Capability: query.Get("capability"),
			ProductId:  cast.ToInt64(query.Get("productId")),
			ChargeMode: query.Get("chargeMode"),
			RequestId:  query.Get("requestId"),
		}
		if values := query["createAt[]"]; len(values) > 0 {
			filter.CreateAt = cast.ToInt64(values[0])
		}
		this.writeSuccessEnvelope(writer, apisCannedUsageData(filter))
	case "/api/v1/apis/account":
		this.writeSuccessEnvelope(writer, apisCannedAccountData())
	case "/api/v1/apis/products":
		this.writeSuccessEnvelope(writer, apisCannedProductsData())
	case "/api/v1/apis/usage/summary":
		this.writeSuccessEnvelope(writer, apisCannedUsageSummaryData(query.Get("capability")))
	case "/api/v1/apis/bills":
		filter := apisBillsFilter{
			Page: cast.ToInt(query.Get("page")), BillType: query.Get("billType"),
			Status: query.Get("status"), No: query.Get("no"),
		}
		if values := query["createAt[]"]; len(values) > 0 {
			filter.CreateAt = cast.ToInt64(values[0])
		}
		this.writeSuccessEnvelope(writer, apisCannedBillsData(filter))
	case "/api/v1/apis/bills/take":
		this.writeSuccessEnvelope(writer, apisCannedBillData(cast.ToInt64(query.Get("id"))))
	case "/api/v1/apis/signin/status":
		this.writeSuccessEnvelope(writer, apisCannedSignInStatusData())
	case "/api/v1/apis/signin/check-in":
		this.writeSuccessEnvelope(writer, apisCannedSignInCheckInData())
	case "/api/v1/apis/referral/overview":
		this.writeSuccessEnvelope(writer, apisCannedReferralOverviewData())
	case "/api/v1/apis/referral/poster":
		this.writeSuccessEnvelope(writer, apisCannedReferralPosterData())
	case "/api/v1/apis/referral/ensure-code":
		this.writeSuccessEnvelope(writer, map[string]any{"code": "005253", "created": true})
	default:
		writer.WriteHeader(http.StatusNotFound)
	}
}

// writeSuccessEnvelope - 成功信封 {code:0,msg:"ok",data:…}（与平台 runtimeJSON/usageJSON 同形）
func (this *apisFake) writeSuccessEnvelope(writer http.ResponseWriter, data map[string]any) {
	raw, err := json.Marshal(map[string]any{"code": 0, "msg": "ok", "data": data})
	if err != nil {
		writer.WriteHeader(http.StatusInternalServerError)
		return
	}
	writer.Header().Set("Content-Type", "application/json")
	_, _ = writer.Write(raw)
}

// writeFailureEnvelope - 失败信封 {code:"业务码",msg,detail} + 业务码对应的 HTTP 状态码
func (this *apisFake) writeFailureEnvelope(writer http.ResponseWriter, code, message string, detail map[string]any) {
	payload := map[string]any{"code": code, "msg": message}
	if len(detail) > 0 {
		payload["detail"] = detail
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		writer.WriteHeader(http.StatusInternalServerError)
		return
	}
	writer.Header().Set("Content-Type", "application/json")
	writer.WriteHeader(apis.HTTPStatusByCode(code))
	_, _ = writer.Write(raw)
}

// verifyHTTP - 请求签名复核（契约 §2.4 canonical：METHOD\nuri\nts\nnonce\nsha256hex(body)）。
// 只用头族四要素 + 请求原文重算：X-Request-Id 不在 canonical 内（04 §2.2），
// 故带幂等键不影响验签，反之签名通过即证明幂等键未被塞进签名内容。
func (this *apisFake) verifyHTTP(request *http.Request, body []byte) bool {
	publicKey := this.publicKey()
	if publicKey == "" {
		return true
	}
	content := LicenceProtocol.HTTPContent(request.Method, request.URL.RequestURI(),
		request.Header.Get("X-License-Timestamp"), request.Header.Get("X-License-Nonce"), body)
	if !LicenceProtocol.Licence.VerifyRaw(content, request.Header.Get("X-License-Sign"), publicKey) {
		this.t.Errorf("apis 假平台验签失败：%s %s", request.Method, request.URL.RequestURI())
		request.Close = true
		return false
	}
	return true
}

// apisCannedUsageData - 罐头分页结果 {records,count,page}（page 按服务端归一：<1 取 1）
func apisCannedUsageData(filter apisUsageFilter) map[string]any {
	page := filter.Page
	if page < 1 {
		page = 1
	}
	return map[string]any{
		"records": []apisCannedUsageRow{apisCannedUsageRowOf(filter)},
		"count":   apisCannedCount, "page": page,
	}
}

// apisCannedAccountData - 罐头账户总览（信封 data 本体；字段与 proto AccountResponse /
// 平台 RuntimeAccountView 逐字对齐，单位：万分 / 万分之一积分）
func apisCannedAccountData() map[string]any {
	return map[string]any{
		"balance": int64(1234500), "frozen": int64(500),
		"pointsBalance": int64(67890000), "pointsFrozen": int64(0),
		"status": "normal", "avatar": "https://hub.example.com/storage/avatar/u1.png",
	}
}

// apisExpectedAccountView - 客户端应解析出的账户总览（与 apisCannedAccountData 同值）
func apisExpectedAccountView() apis.AccountView {
	return apis.AccountView{
		Balance: 1234500, Frozen: 500, PointsBalance: 67890000, PointsFrozen: 0, Status: "normal",
		Avatar: "https://hub.example.com/storage/avatar/u1.png",
	}
}

// apisCannedProductsData - 罐头 API 产品目录与定价（信封 data 本体；字段与 proto ProductsResponse /
// 平台 RuntimeProductsResult 逐字对齐）
func apisCannedProductsData() map[string]any {
	return map[string]any{
		"products": []map[string]any{
			{
				"productId": int64(15), "productNo": "APD-2026-000015",
				"capability": "oauth-login", "name": "三方授权登录", "status": "on_sale",
				"meterUnit": "call", "meteredPrice": int64(50),
				"pointsDeduct": true, "pointsPrice": int64(5000),
				"freeDailyQuota": int64(10), "freeMonthlyQuota": int64(0),
				"trialQuota": int64(20), "cacheDiscount": int32(100),
			},
			{
				"productId": int64(16), "productNo": "APD-2026-000016",
				"capability": "llm-gateway", "name": "AI 大模型统一网关", "status": "draft",
				"meterUnit": "token", "meteredPrice": int64(0),
				"pointsDeduct": false, "pointsPrice": int64(0),
				"freeDailyQuota": int64(0), "freeMonthlyQuota": int64(0),
				"trialQuota": int64(0), "cacheDiscount": int32(100),
			},
		},
	}
}

// apisExpectedProductsResult - 客户端应解析出的产品目录（与 apisCannedProductsData 同值）
func apisExpectedProductsResult() apis.ProductsResult {
	return apis.ProductsResult{Products: []apis.ProductPricing{
		{
			ProductId: 15, ProductNo: "APD-2026-000015", Capability: "oauth-login",
			Name: "三方授权登录", Status: "on_sale", MeterUnit: "call", MeteredPrice: 50,
			PointsDeduct: true, PointsPrice: 5000, FreeDailyQuota: 10, FreeMonthlyQuota: 0,
			TrialQuota: 20, CacheDiscount: 100,
		},
		{
			ProductId: 16, ProductNo: "APD-2026-000016", Capability: "llm-gateway",
			Name: "AI 大模型统一网关", Status: "draft", MeterUnit: "token", MeteredPrice: 0,
			PointsDeduct: false, PointsPrice: 0, FreeDailyQuota: 0, FreeMonthlyQuota: 0,
			TrialQuota: 0, CacheDiscount: 100,
		},
	}}
}

// apisCannedSignInStatusData - 假平台签到状态（信封 data 本体；字段与 proto SignInStatusResponse /
// 平台 HTTP data 逐字对齐，积分单位：万分之一积分；周期口径为自然周，cycleTotal 恒 7）
func apisCannedSignInStatusData() map[string]any {
	return map[string]any{
		"enabled": true, "todaySigned": false, "streak": 3, "cycleTotal": 7, "cycleDay": 3,
		"streakBonusAt": 4, "todayPoints": int64(100000), "nextPoints": int64(100000),
		"totalDays": int64(12), "totalPoints": int64(1200000),
		"weekDays": []map[string]any{
			{"day": 1, "date": "2026-12-07", "signed": true, "points": int64(100000)},
			{"day": 2, "date": "2026-12-08", "signed": true, "points": int64(100000)},
			{"day": 3, "date": "2026-12-09", "signed": false, "points": int64(100000)},
		},
	}
}

// apisCannedSignInCheckInData - 假平台签到回执（新签场景；字段与 proto SignInCheckInResponse /
// 平台 HTTP data 逐字对齐）
func apisCannedSignInCheckInData() map[string]any {
	return map[string]any{
		"signed": true, "reason": "", "points": int64(100000), "streak": 4, "pointsBalance": int64(1300000),
	}
}

// apisCannedReferralOverviewData - 假平台推广总览（HTTP 侧返利为 commission 嵌套对象；
// gRPC proto 为 commission_amount / commission_points 扁平字段，传输层负责组合回嵌套形态；
// marketing 摘要为 ReferralOverview 增量字段，双协议字段名一致）
func apisCannedReferralOverviewData() map[string]any {
	return map[string]any{
		"inviteCode": "INV8K2QZ", "directCount": int64(12), "totalCount": int64(35),
		"commission": map[string]any{"amount": int64(1234500), "points": int64(67890000)},
		"marketing": map[string]any{
			"planName": "正式推广奖励方案", "endAt": int64(0),
			"firstInvite": map[string]any{
				"inviterRewardType": "points", "inviterValue": int64(1000000),
				"buyerGiftType": "points", "buyerGiftValue": int64(500000),
				"stackReferral": true,
			},
			"referral": map[string]any{
				"rewardType": "amount",
				"purchase": map[string]any{"maxLevel": 3, "levels": []map[string]any{
					{"level": 1, "rate": int64(500)}, {"level": 2, "rate": int64(200)}, {"level": 3, "rate": int64(100)},
				}},
				"renew": map[string]any{"maxLevel": 3, "levels": []map[string]any{
					{"level": 1, "rate": int64(200)}, {"level": 2, "rate": int64(50)}, {"level": 3, "rate": int64(50)},
				}},
			},
			"buyer": map[string]any{
				"rewardType": "points",
				"purchase":   map[string]any{"mode": "rate", "rate": int64(200), "value": int64(0)},
			},
			"gift": map[string]any{"tiers": []map[string]any{
				{"threshold": int64(590000), "points": int64(1000000)},
				{"threshold": int64(1990000), "points": int64(3000000)},
			}},
		},
	}
}

// apisCannedReferralPosterData - 假平台推广海报数据（信封 data 本体；与 HTTP 侧
// ReferralPosterView JSON 逐字对齐：project 对象 + 可选 benefits 对象）
func apisCannedReferralPosterData() map[string]any {
	return map[string]any{
		"inviteCode": "INV8K2QZ",
		"project": map[string]any{
			"projectId": 7, "projectNo": "PRJ-2026-000007", "projectName": "测试项目",
		},
		"benefits": map[string]any{
			"endAt":             int64(0),
			"firstPurchaseGift": map[string]any{"asset": "points", "value": int64(500000)},
			"buyerRebate": map[string]any{
				"rewardType": "points",
				"purchase":   map[string]any{"mode": "rate", "rate": int64(200), "value": int64(0)},
			},
			"giftTiers": []map[string]any{
				{"threshold": int64(590000), "points": int64(1000000)},
				{"threshold": int64(1990000), "points": int64(3000000)},
			},
		},
	}
}

// apisExpectedReferralPoster - 客户端应解析出的推广海报数据（referral 能力子包类型，与罐头同值）
func apisExpectedReferralPoster() referral.PosterView {
	return referral.PosterView{
		InviteCode: "INV8K2QZ",
		Project:    referral.PosterProject{ProjectId: 7, ProjectNo: "PRJ-2026-000007", ProjectName: "测试项目"},
		Benefits: &referral.PosterBenefits{
			EndAt:             0,
			FirstPurchaseGift: &referral.PosterGift{Asset: "points", Value: 500000},
			BuyerRebate: &referral.MarketingBuyer{
				RewardType: "points",
				Purchase:   &referral.MarketingBuyerScene{Mode: "rate", Rate: 200, Value: 0},
			},
			GiftTiers: []referral.MarketingGiftTier{
				{Threshold: 590000, Points: 1000000},
				{Threshold: 1990000, Points: 3000000},
			},
		},
	}
}

// apisExpectedSignInStatus - 客户端应解析出的签到状态（signin 能力子包类型，与罐头同值）
func apisExpectedSignInStatus() signin.Status {
	return signin.Status{
		Enabled: true, TodaySigned: false, Streak: 3, CycleTotal: 7, CycleDay: 3,
		StreakBonusAt: 4, TodayPoints: 100000, NextPoints: 100000, TotalDays: 12, TotalPoints: 1200000,
		WeekDays: []signin.WeekDaySign{
			{Day: 1, Date: "2026-12-07", Signed: true, Points: 100000},
			{Day: 2, Date: "2026-12-08", Signed: true, Points: 100000},
			{Day: 3, Date: "2026-12-09", Signed: false, Points: 100000},
		},
	}
}

// apisExpectedSignInCheckIn - 客户端应解析出的签到回执（signin 能力子包类型，与罐头同值）
func apisExpectedSignInCheckIn() signin.CheckInResult {
	return signin.CheckInResult{Signed: true, Reason: "", Points: 100000, Streak: 4, PointsBalance: 1300000}
}

// apisExpectedReferralOverview - 客户端应解析出的推广总览（referral 能力子包类型，与罐头同值）
func apisExpectedReferralOverview() referral.Overview {
	return referral.Overview{
		InviteCode: "INV8K2QZ", DirectCount: 12, TotalCount: 35,
		Commission: referral.Commission{Amount: 1234500, Points: 67890000},
		Marketing: &referral.MarketingSummary{
			PlanName: "正式推广奖励方案", EndAt: 0,
			FirstInvite: &referral.MarketingFirstInvite{
				InviterRewardType: "points", InviterValue: 1000000,
				BuyerGiftType: "points", BuyerGiftValue: 500000, StackReferral: true,
			},
			Referral: &referral.MarketingReferral{
				RewardType: "amount",
				Purchase: &referral.MarketingReferralScene{MaxLevel: 3, Levels: []referral.MarketingLevelRate{
					{Level: 1, Rate: 500}, {Level: 2, Rate: 200}, {Level: 3, Rate: 100},
				}},
				Renew: &referral.MarketingReferralScene{MaxLevel: 3, Levels: []referral.MarketingLevelRate{
					{Level: 1, Rate: 200}, {Level: 2, Rate: 50}, {Level: 3, Rate: 50},
				}},
			},
			Buyer: &referral.MarketingBuyer{
				RewardType: "points",
				Purchase:   &referral.MarketingBuyerScene{Mode: "rate", Rate: 200, Value: 0},
			},
			Gift: &referral.MarketingGift{Tiers: []referral.MarketingGiftTier{
				{Threshold: 590000, Points: 1000000}, {Threshold: 1990000, Points: 3000000},
			}},
		},
	}
}

// ============================= 假平台 gRPC 侧 =============================

// apisFakeGRPCServer - 假平台 gRPC 适配：与 HTTP 侧同一罐头模型；
// 业务失败按服务端口径返回 status + errdetails.ErrorInfo（Reason 逐字等于业务码，
// Metadata 为扁平化 detail），客户端据此还原与 HTTP 完全同形的失败信封。
type apisFakeGRPCServer struct {
	apisv1.UnimplementedApisRuntimeServiceServer
	t    *testing.T
	fake *apisFake
}

// check - 签名 metadata 齐备 + 请求签名复核 + 请求留痕（幂等键取自 metadata x-request-id）
func (this *apisFakeGRPCServer) check(ctx context.Context, method, path, fullMethod string, request proto.Message) {
	this.t.Helper()
	md, _ := metadata.FromIncomingContext(ctx)
	for _, key := range []string{
		LicenceProtocol.MetadataToken, LicenceProtocol.MetadataTimestamp, LicenceProtocol.MetadataNonce,
		LicenceProtocol.MetadataSignature, LicenceProtocol.MetadataSignVersion,
	} {
		if len(md.Get(key)) == 0 {
			this.t.Errorf("gRPC 请求缺少签名 metadata %s", key)
		}
	}
	requestId := ""
	if values := md.Get(LicenceProtocol.MetadataRequestID); len(values) > 0 {
		requestId = values[0]
	}
	this.fake.record(method, path, requestId)
	// canonical 复核：GRPC\n{fullMethod 常量原值}\n{ts}\n{nonce}\n{sha256(确定性 protobuf)}，
	// 幂等键不在其中（不进 canonical，与 HTTP 头不入签名同口径）
	if publicKey := this.fake.publicKey(); publicKey != "" {
		content, err := LicenceProtocol.GRPCContent(fullMethod, metadataFirst(md, LicenceProtocol.MetadataTimestamp), metadataFirst(md, LicenceProtocol.MetadataNonce), request)
		if err != nil {
			this.t.Errorf("gRPC 签名原文构造失败：%v", err)
			return
		}
		if !LicenceProtocol.Licence.VerifyRaw(content, metadataFirst(md, LicenceProtocol.MetadataSignature), publicKey) {
			this.t.Errorf("gRPC 请求验签失败（%s）", fullMethod)
		}
	}
}

// metadataFirst - 读取首个同名 metadata 值（缺失返回空串）
func metadataFirst(md metadata.MD, key string) string {
	if values := md.Get(key); len(values) > 0 {
		return values[0]
	}
	return ""
}

// failure - 当前失败态 → gRPC status（业务码 → status code 为 04 §2.4 表的测试镜像）。
// 与 licen-hub grpc/apis/v1 的 serviceError 同口径：**恒挂 ErrorInfo**（Reason 逐字等于业务码，
// 无明细时 Metadata 为 nil），客户端因此总能取到与 HTTP 逐字一致的业务码。
func (this *apisFakeGRPCServer) failure() error {
	code, message, detail := this.fake.snapshotFailure()
	if code == "" {
		return nil
	}
	st := status.New(apisCannedGRPCCode(code), message)
	var flattened map[string]string
	if len(detail) > 0 {
		flattened = make(map[string]string, len(detail))
		for key, value := range detail {
			flattened[key] = fmt.Sprint(value)
		}
	}
	detailed, err := st.WithDetails(&errdetails.ErrorInfo{Reason: code, Metadata: flattened})
	if err != nil {
		return st.Err()
	}
	return detailed.Err()
}

// apisCannedGRPCCode - 业务码 → gRPC status code（04 §2.4 映射表的测试镜像，仅覆盖用例用到的码）
func apisCannedGRPCCode(code string) codes.Code {
	switch code {
	case apis.ErrorCodeInvalidArgument:
		return codes.InvalidArgument
	case apis.ErrorCodeUnauthorized:
		return codes.Unauthenticated
	case apis.ErrorCodeForbidden, apis.ErrorCodeNoEntitlement:
		return codes.PermissionDenied
	case apis.ErrorCodeAccountFrozen, apis.ErrorCodeConflict, apis.ErrorCodeInvalidState:
		return codes.FailedPrecondition
	case apis.ErrorCodeQuotaExceeded, apis.ErrorCodeInsufficientBalance,
		apis.ErrorCodeSpendLimitExceeded, apis.ErrorCodeConcurrencyLimited, apis.ErrorCodeRateLimited:
		return codes.ResourceExhausted
	case apis.ErrorCodeIPNotFound, apis.ErrorCodeCapabilityNotFound, apis.ErrorCodeNotFound:
		return codes.NotFound
	default:
		return codes.Internal
	}
}

// receiptProto - 罐头回执 → proto（逐字段映射）
func apisCannedReceiptProto(receipt apisCannedReceipt) *apisv1.Receipt {
	return &apisv1.Receipt{
		RequestId: receipt.RequestId, ChargeMode: receipt.ChargeMode, CacheHit: receipt.CacheHit,
		Quantity: receipt.Quantity, Amount: receipt.Amount, QuotaRemaining: receipt.QuotaRemaining,
		BalanceAfter: receipt.BalanceAfter, ServerTime: receipt.ServerTime,
	}
}

// Invoke - 通用调用：回显 capability/action/params/productId/quantity（断言入参抵达服务端）
func (this *apisFakeGRPCServer) Invoke(ctx context.Context, request *apisv1.InvokeRequest) (*apisv1.InvokeResponse, error) {
	this.check(ctx, http.MethodPost, "/api/v1/apis/invoke", apisv1.ApisRuntimeService_Invoke_FullMethodName, request)
	if err := this.failure(); err != nil {
		return nil, err
	}
	params := map[string]any{}
	if request.GetParams() != nil {
		params = request.GetParams().AsMap()
	}
	result, err := structpb.NewStruct(map[string]any{
		"capability": request.GetCapability(), "action": request.GetAction(), "params": params,
		"productId": request.GetProductId(), "quantity": request.GetQuantity(),
	})
	if err != nil {
		return nil, status.Error(codes.Internal, err.Error())
	}
	requestId := ""
	if md, ok := metadata.FromIncomingContext(ctx); ok {
		requestId = metadataFirst(md, LicenceProtocol.MetadataRequestID)
	}
	return &apisv1.InvokeResponse{Result: result, Receipt: apisCannedReceiptProto(apisCannedReceiptOf(requestId))}, nil
}

// IPLocate - typed IP 定位：能力/动作由服务端固定，只回显 ip
func (this *apisFakeGRPCServer) IPLocate(ctx context.Context, request *apisv1.IPLocateRequest) (*apisv1.IPLocateResponse, error) {
	this.check(ctx, http.MethodPost, "/api/v1/apis/ip-locate/query", apisv1.ApisRuntimeService_IPLocate_FullMethodName, request)
	if err := this.failure(); err != nil {
		return nil, err
	}
	canned := apisCannedLocate(request.GetIp())
	requestId := ""
	if md, ok := metadata.FromIncomingContext(ctx); ok {
		requestId = metadataFirst(md, LicenceProtocol.MetadataRequestID)
	}
	return &apisv1.IPLocateResponse{
		Result: &apisv1.IPLocateResult{
			Ip: canned.Ip, Nation: canned.Nation, Province: canned.Province, City: canned.City,
			Adcode: canned.Adcode, Rectangle: canned.Rectangle, Isp: canned.Isp, Source: canned.Source,
			CacheHit: canned.CacheHit, Stale: canned.Stale,
		},
		Receipt: apisCannedReceiptProto(apisCannedReceiptOf(requestId)),
	}, nil
}

// MailSend - typed 邮件代发：能力/动作由服务端固定，收件人回显请求值（出参字段与后端 MailSendResult 一致）
func (this *apisFakeGRPCServer) MailSend(ctx context.Context, request *apisv1.MailSendRequest) (*apisv1.MailSendResponse, error) {
	this.check(ctx, http.MethodPost, "/api/v1/apis/mail-send/send", apisv1.ApisRuntimeService_MailSend_FullMethodName, request)
	if err := this.failure(); err != nil {
		return nil, err
	}
	canned := apisCannedMailSendOf(request.GetTo(), request.GetSubject())
	this.fake.recordMail(apisFakeMailBody{
		To: request.GetTo(), Subject: request.GetSubject(), Content: request.GetContent(), Html: request.GetHtml(),
	})
	requestId := ""
	if md, ok := metadata.FromIncomingContext(ctx); ok {
		requestId = metadataFirst(md, LicenceProtocol.MetadataRequestID)
	}
	return &apisv1.MailSendResponse{
		Result: &apisv1.MailSendResult{
			Sent: canned.Sent, Recipients: canned.Recipients, Subject: canned.Subject,
		},
		Receipt: apisCannedReceiptProto(apisCannedReceiptOf(requestId)),
	}, nil
}

// HolidayCheck - typed 法定节假日单日判定：能力/动作由服务端固定，日期回显请求值
func (this *apisFakeGRPCServer) HolidayCheck(ctx context.Context, request *apisv1.HolidayCheckRequest) (*apisv1.HolidayCheckResponse, error) {
	this.check(ctx, http.MethodPost, "/api/v1/apis/cn-holiday/check", apisv1.ApisRuntimeService_HolidayCheck_FullMethodName, request)
	if err := this.failure(); err != nil {
		return nil, err
	}
	this.fake.recordHolidayCheck(apisFakeHolidayCheckBody{Date: request.GetDate()})
	canned := apisCannedHolidayCheckOf(request.GetDate())
	requestId := ""
	if md, ok := metadata.FromIncomingContext(ctx); ok {
		requestId = metadataFirst(md, LicenceProtocol.MetadataRequestID)
	}
	return &apisv1.HolidayCheckResponse{
		Result: &apisv1.HolidayCheckResult{
			Date: canned.Date, Year: canned.Year, Weekday: canned.Weekday,
			IsHoliday: canned.IsHoliday, IsWorkday: canned.IsWorkday, Name: canned.Name, CacheHit: canned.CacheHit,
		},
		Receipt: apisCannedReceiptProto(apisCannedReceiptOf(requestId)),
	}, nil
}

// HolidayYear - typed 法定节假日整年安排：能力/动作由服务端固定，年份回显请求值
func (this *apisFakeGRPCServer) HolidayYear(ctx context.Context, request *apisv1.HolidayYearRequest) (*apisv1.HolidayYearResponse, error) {
	this.check(ctx, http.MethodPost, "/api/v1/apis/cn-holiday/year", apisv1.ApisRuntimeService_HolidayYear_FullMethodName, request)
	if err := this.failure(); err != nil {
		return nil, err
	}
	this.fake.recordHolidayYear(apisFakeHolidayYearBody{Year: request.GetYear()})
	canned := apisCannedHolidayYearOf(request.GetYear())
	convert := func(periods []apisCannedHolidayPeriod) []*apisv1.HolidayPeriod {
		items := make([]*apisv1.HolidayPeriod, 0, len(periods))
		for _, period := range periods {
			items = append(items, &apisv1.HolidayPeriod{
				Name: period.Name, StartDate: period.StartDate, EndDate: period.EndDate, Days: period.Days,
			})
		}
		return items
	}
	requestId := ""
	if md, ok := metadata.FromIncomingContext(ctx); ok {
		requestId = metadataFirst(md, LicenceProtocol.MetadataRequestID)
	}
	return &apisv1.HolidayYearResponse{
		Result: &apisv1.HolidayYearResult{
			Year: canned.Year, Holidays: convert(canned.Holidays), Workdays: convert(canned.Workdays),
			CacheHit: canned.CacheHit,
		},
		Receipt: apisCannedReceiptProto(apisCannedReceiptOf(requestId)),
	}, nil
}

// apisCannedRegionProto - 罐头行政区划节点 → proto RegionView
func apisCannedRegionProto(canned apisCannedRegion) *apisv1.RegionView {
	return &apisv1.RegionView{
		Code: canned.Code, Name: canned.Name, Level: canned.Level, LevelName: canned.LevelName,
		ParentCode: canned.ParentCode, UrbanRuralCode: canned.UrbanRuralCode, UrbanRuralName: canned.UrbanRuralName,
	}
}

// apisCannedRegionListProto - 罐头行政区划节点列表 → repeated RegionView（空列表保持非 nil）
func apisCannedRegionListProto(canned []apisCannedRegion) []*apisv1.RegionView {
	items := make([]*apisv1.RegionView, 0, len(canned))
	for _, item := range canned {
		items = append(items, apisCannedRegionProto(item))
	}
	return items
}

// RegionLookup - typed 行政区划按代码查询：能力/动作由服务端固定，代码回显请求值
func (this *apisFakeGRPCServer) RegionLookup(ctx context.Context, request *apisv1.RegionLookupRequest) (*apisv1.RegionLookupResponse, error) {
	this.check(ctx, http.MethodPost, "/api/v1/apis/cn-region/lookup", apisv1.ApisRuntimeService_RegionLookup_FullMethodName, request)
	if err := this.failure(); err != nil {
		return nil, err
	}
	this.fake.recordRegionLookup(apisFakeRegionLookupBody{Code: request.GetCode()})
	canned := apisCannedRegionLookupOf(request.GetCode())
	requestId := ""
	if md, ok := metadata.FromIncomingContext(ctx); ok {
		requestId = metadataFirst(md, LicenceProtocol.MetadataRequestID)
	}
	return &apisv1.RegionLookupResponse{
		Result: &apisv1.RegionLookupResult{
			Region: apisCannedRegionProto(canned.Region), Path: apisCannedRegionListProto(canned.Path),
		},
		Receipt: apisCannedReceiptProto(apisCannedReceiptOf(requestId)),
	}, nil
}

// RegionChildren - typed 行政区划下级列表：能力/动作由服务端固定，parentCode 回显请求值
func (this *apisFakeGRPCServer) RegionChildren(ctx context.Context, request *apisv1.RegionChildrenRequest) (*apisv1.RegionChildrenResponse, error) {
	this.check(ctx, http.MethodPost, "/api/v1/apis/cn-region/children", apisv1.ApisRuntimeService_RegionChildren_FullMethodName, request)
	if err := this.failure(); err != nil {
		return nil, err
	}
	this.fake.recordRegionChildren(apisFakeRegionChildrenBody{ParentCode: request.GetParentCode()})
	canned := apisCannedRegionChildrenOf(request.GetParentCode())
	result := &apisv1.RegionChildrenResult{Level: canned.Level, Regions: apisCannedRegionListProto(canned.Regions)}
	if canned.Parent != nil {
		result.Parent = apisCannedRegionProto(*canned.Parent)
	}
	requestId := ""
	if md, ok := metadata.FromIncomingContext(ctx); ok {
		requestId = metadataFirst(md, LicenceProtocol.MetadataRequestID)
	}
	return &apisv1.RegionChildrenResponse{
		Result:  result,
		Receipt: apisCannedReceiptProto(apisCannedReceiptOf(requestId)),
	}, nil
}

// RegionSearch - typed 行政区划搜索：能力/动作由服务端固定，关键词/层级/条数回显请求值
func (this *apisFakeGRPCServer) RegionSearch(ctx context.Context, request *apisv1.RegionSearchRequest) (*apisv1.RegionSearchResponse, error) {
	this.check(ctx, http.MethodPost, "/api/v1/apis/cn-region/search", apisv1.ApisRuntimeService_RegionSearch_FullMethodName, request)
	if err := this.failure(); err != nil {
		return nil, err
	}
	this.fake.recordRegionSearch(apisFakeRegionSearchBody{
		Keyword: request.GetKeyword(), Level: request.GetLevel(), Limit: request.GetLimit(),
	})
	canned := apisCannedRegionSearchOf(request.GetKeyword(), request.GetLevel(), request.GetLimit())
	requestId := ""
	if md, ok := metadata.FromIncomingContext(ctx); ok {
		requestId = metadataFirst(md, LicenceProtocol.MetadataRequestID)
	}
	return &apisv1.RegionSearchResponse{
		Result: &apisv1.RegionSearchResult{
			Keyword: canned.Keyword, Level: canned.Level, Truncated: canned.Truncated,
			Regions: apisCannedRegionListProto(canned.Regions),
		},
		Receipt: apisCannedReceiptProto(apisCannedReceiptOf(requestId)),
	}, nil
}

// Usage - 流水自助查询：查询条件回显进流水行（断言筛选条件抵达服务端），page 按归一口径回显
func (this *apisFakeGRPCServer) Usage(ctx context.Context, request *apisv1.UsageRequest) (*apisv1.UsageResponse, error) {
	this.check(ctx, http.MethodGet, "/api/v1/apis/usage", apisv1.ApisRuntimeService_Usage_FullMethodName, request)
	if err := this.failure(); err != nil {
		return nil, err
	}
	filter := apisUsageFilter{
		Page: int(request.GetPage()), Capability: request.GetCapability(),
		ProductId: request.GetProductId(), ChargeMode: request.GetChargeMode(),
		RequestId: request.GetRequestId(),
	}
	if createAt := request.GetCreateAt(); len(createAt) > 0 {
		filter.CreateAt = createAt[0]
	}
	canned := apisCannedUsageRowOf(filter)
	page := request.GetPage()
	if page < 1 {
		page = 1
	}
	return &apisv1.UsageResponse{
		Records: []*apisv1.UsageRecord{{
			Id: canned.Id, RequestId: canned.RequestId, UserId: canned.UserId, Capability: canned.Capability,
			ProductId: canned.ProductId, ActivationNo: canned.ActivationNo, SubId: canned.SubId,
			Quantity: canned.Quantity, ChargeMode: canned.ChargeMode, CacheHit: canned.CacheHit,
			Amount: canned.Amount, Result: canned.Result, UpstreamMs: canned.UpstreamMs, CreateAt: canned.CreateAt,
			Asset: canned.Asset, PointsAmount: canned.PointsAmount, ListAmount: canned.ListAmount,
		}},
		Count: apisCannedCount, Page: page,
	}, nil
}

// Account - 账户总览自助查询：罐头总览原样返回（只读，无计量回执）
func (this *apisFakeGRPCServer) Account(ctx context.Context, request *apisv1.AccountRequest) (*apisv1.AccountResponse, error) {
	this.check(ctx, http.MethodGet, "/api/v1/apis/account", apisv1.ApisRuntimeService_Account_FullMethodName, request)
	if err := this.failure(); err != nil {
		return nil, err
	}
	return &apisv1.AccountResponse{
		Balance: 1234500, Frozen: 500, PointsBalance: 67890000, PointsFrozen: 0, Status: "normal",
		Avatar: "https://hub.example.com/storage/avatar/u1.png",
	}, nil
}

// Products - API 产品目录与定价自助查询：罐头目录原样返回（只读，无计量回执）
func (this *apisFakeGRPCServer) Products(ctx context.Context, request *apisv1.ProductsRequest) (*apisv1.ProductsResponse, error) {
	this.check(ctx, http.MethodGet, "/api/v1/apis/products", apisv1.ApisRuntimeService_Products_FullMethodName, request)
	if err := this.failure(); err != nil {
		return nil, err
	}
	return &apisv1.ProductsResponse{Products: []*apisv1.ProductPricing{
		{
			ProductId: 15, ProductNo: "APD-2026-000015", Capability: "oauth-login",
			Name: "三方授权登录", Status: "on_sale", MeterUnit: "call", MeteredPrice: 50,
			PointsDeduct: true, PointsPrice: 5000, FreeDailyQuota: 10, FreeMonthlyQuota: 0,
			TrialQuota: 20, CacheDiscount: 100,
		},
		{
			ProductId: 16, ProductNo: "APD-2026-000016", Capability: "llm-gateway",
			Name: "AI 大模型统一网关", Status: "draft", MeterUnit: "token", MeteredPrice: 0,
			PointsDeduct: false, PointsPrice: 0, FreeDailyQuota: 0, FreeMonthlyQuota: 0,
			TrialQuota: 0, CacheDiscount: 100,
		},
	}}, nil
}

// UsageSummary - 用量汇总自助查询：capability 回显进能力分布首行键（断言筛选条件抵达服务端）
func (this *apisFakeGRPCServer) UsageSummary(ctx context.Context, request *apisv1.UsageSummaryRequest) (*apisv1.UsageSummaryResponse, error) {
	this.check(ctx, http.MethodGet, "/api/v1/apis/usage/summary", apisv1.ApisRuntimeService_UsageSummary_FullMethodName, request)
	if err := this.failure(); err != nil {
		return nil, err
	}
	return apisCannedUsageSummaryProto(request.GetCapability()), nil
}

// Bills - 账单分页自助查询：查询条件回显进账单行（断言筛选条件抵达服务端），page 按归一口径回显
func (this *apisFakeGRPCServer) Bills(ctx context.Context, request *apisv1.BillsRequest) (*apisv1.BillsResponse, error) {
	this.check(ctx, http.MethodGet, "/api/v1/apis/bills", apisv1.ApisRuntimeService_Bills_FullMethodName, request)
	if err := this.failure(); err != nil {
		return nil, err
	}
	filter := apisBillsFilter{
		Page: int(request.GetPage()), BillType: request.GetBillType(),
		Status: request.GetStatus(), No: request.GetNo(),
	}
	if createAt := request.GetCreateAt(); len(createAt) > 0 {
		filter.CreateAt = createAt[0]
	}
	page := request.GetPage()
	if page < 1 {
		page = 1
	}
	return &apisv1.BillsResponse{
		Records: []*apisv1.Bill{apisCannedBillProto(filter)},
		Count:   apisCannedCount, Page: page,
	}, nil
}

// BillTake - 账单详情自助查询：id 回显进账单行（断言查询条件抵达服务端）
func (this *apisFakeGRPCServer) BillTake(ctx context.Context, request *apisv1.BillTakeRequest) (*apisv1.BillTakeResponse, error) {
	this.check(ctx, http.MethodGet, "/api/v1/apis/bills/take", apisv1.ApisRuntimeService_BillTake_FullMethodName, request)
	if err := this.failure(); err != nil {
		return nil, err
	}
	bill := apisCannedBillProto(apisBillsFilter{})
	bill.Id = request.GetId()
	return &apisv1.BillTakeResponse{Bill: bill}, nil
}

// SignInStatus - 签到状态自助查询：罐头状态原样返回（只读，无计量回执）
func (this *apisFakeGRPCServer) SignInStatus(ctx context.Context, request *apisv1.SignInStatusRequest) (*apisv1.SignInStatusResponse, error) {
	this.check(ctx, http.MethodGet, "/api/v1/apis/signin/status", apisv1.ApisRuntimeService_SignInStatus_FullMethodName, request)
	if err := this.failure(); err != nil {
		return nil, err
	}
	return &apisv1.SignInStatusResponse{
		Enabled: true, TodaySigned: false, Streak: 3, CycleTotal: 7, CycleDay: 3,
		StreakBonusAt: 4, TodayPoints: 100000, NextPoints: 100000,
		TotalDays: 12, TotalPoints: 1200000,
		WeekDays: []*apisv1.WeekDaySign{
			{Day: 1, Date: "2026-12-07", Signed: true, Points: 100000},
			{Day: 2, Date: "2026-12-08", Signed: true, Points: 100000},
			{Day: 3, Date: "2026-12-09", Signed: false, Points: 100000},
		},
	}, nil
}

// SignInCheckIn - 每日签到：账号维自助写（不计量、无回执），罐头新签回执原样返回
func (this *apisFakeGRPCServer) SignInCheckIn(ctx context.Context, request *apisv1.SignInCheckInRequest) (*apisv1.SignInCheckInResponse, error) {
	this.check(ctx, http.MethodPost, "/api/v1/apis/signin/check-in", apisv1.ApisRuntimeService_SignInCheckIn_FullMethodName, request)
	if err := this.failure(); err != nil {
		return nil, err
	}
	return &apisv1.SignInCheckInResponse{Signed: true, Reason: "", Points: 100000, Streak: 4, PointsBalance: 1300000}, nil
}

// ReferralOverview - 推广总览自助查询：罐头总览原样返回（只读，无计量回执；
// proto 扁平返利字段由传输层组合成 HTTP 同形的 commission 嵌套对象）
func (this *apisFakeGRPCServer) ReferralOverview(ctx context.Context, request *apisv1.ReferralOverviewRequest) (*apisv1.ReferralOverviewResponse, error) {
	this.check(ctx, http.MethodGet, "/api/v1/apis/referral/overview", apisv1.ApisRuntimeService_ReferralOverview_FullMethodName, request)
	if err := this.failure(); err != nil {
		return nil, err
	}
	return &apisv1.ReferralOverviewResponse{
		InviteCode: "INV8K2QZ", DirectCount: 12, TotalCount: 35,
		CommissionAmount: 1234500, CommissionPoints: 67890000,
		Marketing: &apisv1.MarketingSummary{
			PlanName: "正式推广奖励方案", EndAt: 0,
			FirstInvite: &apisv1.MarketingFirstInvite{
				InviterRewardType: "points", InviterValue: 1000000,
				BuyerGiftType: "points", BuyerGiftValue: 500000, StackReferral: true,
			},
			Referral: &apisv1.MarketingReferral{
				RewardType: "amount",
				Purchase: &apisv1.MarketingReferralScene{MaxLevel: 3, Levels: []*apisv1.MarketingLevelRate{
					{Level: 1, Rate: 500}, {Level: 2, Rate: 200}, {Level: 3, Rate: 100},
				}},
				Renew: &apisv1.MarketingReferralScene{MaxLevel: 3, Levels: []*apisv1.MarketingLevelRate{
					{Level: 1, Rate: 200}, {Level: 2, Rate: 50}, {Level: 3, Rate: 50},
				}},
			},
			Buyer: &apisv1.MarketingBuyer{
				RewardType: "points",
				Purchase:   &apisv1.MarketingBuyerScene{Mode: "rate", Rate: 200, Value: 0},
			},
			Gift: &apisv1.MarketingGift{Tiers: []*apisv1.MarketingGiftTier{
				{Threshold: 590000, Points: 1000000}, {Threshold: 1990000, Points: 3000000},
			}},
		},
	}, nil
}

// ReferralPoster - 推广海报数据自助查询：罐头海报数据原样返回（只读，无计量回执；
// project / benefits 嵌套形态由传输层从 proto 组合，与 HTTP JSON 同形）
func (this *apisFakeGRPCServer) ReferralPoster(ctx context.Context, request *apisv1.ReferralPosterRequest) (*apisv1.ReferralPosterResponse, error) {
	this.check(ctx, http.MethodGet, "/api/v1/apis/referral/poster", apisv1.ApisRuntimeService_ReferralPoster_FullMethodName, request)
	if err := this.failure(); err != nil {
		return nil, err
	}
	return &apisv1.ReferralPosterResponse{
		InviteCode: "INV8K2QZ",
		Project: &apisv1.ReferralProject{
			ProjectId: 7, ProjectNo: "PRJ-2026-000007", ProjectName: "测试项目",
		},
		Benefits: &apisv1.ReferralBenefits{
			EndAt: 0,
			FirstPurchaseGift: &apisv1.ReferralGift{
				Asset: "points", Value: 500000,
			},
			BuyerRebate: &apisv1.MarketingBuyer{
				RewardType: "points",
				Purchase:   &apisv1.MarketingBuyerScene{Mode: "rate", Rate: 200, Value: 0},
			},
			GiftTiers: []*apisv1.MarketingGiftTier{
				{Threshold: 590000, Points: 1000000},
				{Threshold: 1990000, Points: 3000000},
			},
		},
	}, nil
}

// ReferralEnsureCode - 自助建码：返回固定邀请码与新建标记（不计量、无回执）。
func (this *apisFakeGRPCServer) ReferralEnsureCode(ctx context.Context, request *apisv1.ReferralEnsureCodeRequest) (*apisv1.ReferralEnsureCodeResponse, error) {
	this.check(ctx, http.MethodPost, "/api/v1/apis/referral/ensure-code", apisv1.ApisRuntimeService_ReferralEnsureCode_FullMethodName, request)
	if err := this.failure(); err != nil {
		return nil, err
	}
	return &apisv1.ReferralEnsureCodeResponse{Code: "005253", Created: true}, nil
}

// ============================= 双协议客户端装配与用例驱动 =============================

// activateApisClient - 置入已激活状态（本测试只验证 apis 四路径与闸门，不重跑激活链路），
// 返回客户端验签公钥（假平台据此复核请求签名）
func activateApisClient(t *testing.T, client *Client) string {
	t.Helper()
	seed, _, err := LicenceProtocol.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	client.mu.Lock()
	client.state = runtimeState{
		ActivationToken: "token", ClientSeed: hex.EncodeToString(seed), Status: LicenceProtocol.StatusValid,
	}
	client.mu.Unlock()
	return hex.EncodeToString(LicenceProtocol.Ed25519PublicKey(seed))
}

// newApisHTTPClient - HTTP 侧客户端：httptest 假平台（仅本机回环，禁止联网测试）
func newApisHTTPClient(t *testing.T, fake *apisFake) *Client {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(fake.serveHTTP))
	t.Cleanup(server.Close)
	client, err := New(Options{
		ServerURL: server.URL, LicenseNo: "LIC-2026-000123", Salt: "apis-test-salt",
		PublicKeys: map[string]string{"license-key-2026-01": "unused-in-apis-test"},
		StorageDir: t.TempDir(), Fingerprint: "apis-test-fingerprint", HTTPTimeout: 2 * time.Second,
	})
	if err != nil {
		t.Fatalf("New 失败: %v", err)
	}
	t.Cleanup(func() { _ = client.Close() })
	fake.setClientPublicKey(activateApisClient(t, client))
	return client
}

// newApisGRPCClient - gRPC 侧客户端：bufconn 假服务端（进程内，禁止联网测试）
func newApisGRPCClient(t *testing.T, fake *apisFake) *Client {
	t.Helper()
	listener := bufconn.Listen(1 << 20)
	server := grpc.NewServer()
	apisv1.RegisterApisRuntimeServiceServer(server, &apisFakeGRPCServer{t: t, fake: fake})
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(server.Stop)
	conn, err := grpc.NewClient("passthrough:///bufnet", grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) { return listener.Dial() }))
	if err != nil {
		t.Fatalf("bufconn 建连失败: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	client := &Client{options: Options{HTTPTimeout: 2 * time.Second}}
	fake.setClientPublicKey(activateApisClient(t, client))
	client.transport = &grpcRuntimeTransport{client: client, conn: conn, apis: apisv1.NewApisRuntimeServiceClient(conn)}
	client.Apis = apis.New(apisDoer{client: client})
	return client
}

// runApisDual - 双协议同组用例：同一断言函数分别以 HTTP（httptest）与 gRPC（bufconn）客户端执行，
// 每协议独立一套假平台与客户端。
func runApisDual(t *testing.T, run func(t *testing.T, fake *apisFake, client *Client)) {
	t.Helper()
	t.Run("http", func(t *testing.T) {
		fake := newApisFake(t)
		run(t, fake, newApisHTTPClient(t, fake))
	})
	t.Run("grpc", func(t *testing.T) {
		fake := newApisFake(t)
		run(t, fake, newApisGRPCClient(t, fake))
	})
}

// ============================= 用例 =============================

// TestApisDualIPLocate - 双协议 IPLocate 成功：结果字段 + 计量回执 + 幂等键真实下发并回显
func TestApisDualIPLocate(t *testing.T) {

	runApisDual(t, func(t *testing.T, fake *apisFake, client *Client) {
		loc, receipt, err := client.Apis.IPLocate.Query(t.Context(), "203.0.113.10")
		if err != nil {
			t.Fatalf("IPLocate 失败: %v", err)
		}
		if want := apisExpectedLocate("203.0.113.10"); loc != want {
			t.Fatalf("归属地结果不符：%+v（期望 %+v）", loc, want)
		}
		request := fake.lastRequest(t)
		if request.method != http.MethodPost || request.path != "/api/v1/apis/ip-locate/query" {
			t.Fatalf("请求路由不符：%+v", request)
		}
		if !strings.HasPrefix(request.requestId, "req_") {
			t.Fatalf("SDK 应自动生成 req_ 前缀幂等键，实际 %q", request.requestId)
		}
		if receipt.RequestId != request.requestId {
			t.Fatalf("回执 requestId 应回显真实用键：%q ≠ %q", receipt.RequestId, request.requestId)
		}
		if want := apisExpectedReceipt(request.requestId); receipt != want {
			t.Fatalf("计量回执不符：%+v（期望 %+v）", receipt, want)
		}
	})
}

// TestApisDualInvokeGeneral - 双协议通用 Invoke：参数/产品/计量数抵达服务端，result 原文返回
func TestApisDualInvokeGeneral(t *testing.T) {

	runApisDual(t, func(t *testing.T, fake *apisFake, client *Client) {
		result, receipt, err := client.Apis.Invoke(t.Context(), apis.InvokeInput{
			Capability: "ip-locate", Action: "query",
			Params:    map[string]any{"ip": "203.0.113.10", "batch": 3},
			ProductId: 12, Quantity: 5, RequestId: "req_invoke_dual",
		})
		if err != nil {
			t.Fatalf("Invoke 失败: %v", err)
		}
		decoded := map[string]any{}
		if err = json.Unmarshal(result, &decoded); err != nil {
			t.Fatalf("result 应为 JSON 对象：%v（%s）", err, string(result))
		}
		want := map[string]any{
			"capability": "ip-locate", "action": "query",
			"params":    map[string]any{"ip": "203.0.113.10", "batch": float64(3)},
			"productId": float64(12), "quantity": float64(5),
		}
		if !reflect.DeepEqual(decoded, want) {
			t.Fatalf("通用调用回显不符：%s", string(result))
		}
		request := fake.lastRequest(t)
		if request.method != http.MethodPost || request.path != "/api/v1/apis/invoke" {
			t.Fatalf("请求路由不符：%+v", request)
		}
		if request.requestId != "req_invoke_dual" {
			t.Fatalf("显式幂等键应原样下发：%+v", request)
		}
		if receipt.RequestId != "req_invoke_dual" {
			t.Fatalf("回执应回显显式幂等键：%+v", receipt)
		}
	})
}

// TestApisDualMailSend - 双协议 MailSend 成功：收件人/主题/正文/正文类型逐字段抵达服务端（留痕断言，
// 正文含 ${code} 占位符原样透传）、出参三字段（sent/recipients/subject）、计量回执、
// 显式幂等键透传（写操作失败重试必须复用同一键）
func TestApisDualMailSend(t *testing.T) {

	runApisDual(t, func(t *testing.T, fake *apisFake, client *Client) {
		to := []string{"a@example.com", "b@example.com"}
		// 正文刻意含 pushx 内置占位符：SDK 与传输层都不得做任何模板替换（服务端才是唯一投递方）
		content := "验证码 ${code}（收件人 ${target}）"
		result, receipt, err := client.Apis.Email.Send(t.Context(), email.Input{
			To: to, Subject: "  对账单  ", Content: content, HTML: true,
		}, "req_mail_dual")
		if err != nil {
			t.Fatalf("MailSend 失败: %v", err)
		}
		request := fake.lastRequest(t)
		if request.method != http.MethodPost || request.path != "/api/v1/apis/mail-send/send" {
			t.Fatalf("请求路由不符：%+v", request)
		}
		if request.requestId != "req_mail_dual" {
			t.Fatalf("显式幂等键应原样下发：%+v", request)
		}
		// 请求体逐字段抵达服务端（主题保持客户端原文——归一由服务端做，SDK 不改业务参数）
		wantBody := apisFakeMailBody{To: to, Subject: "  对账单  ", Content: content, Html: true}
		if body := fake.lastMailBody(t); !reflect.DeepEqual(body, wantBody) {
			t.Fatalf("代发请求体不符：got=%+v want=%+v", body, wantBody)
		}
		// 出参：服务端归一后的主题 + 收件人回显 + 发送数
		if want := apisExpectedMailSend(apisCannedMailSendOf(to, "对账单")); !reflect.DeepEqual(result, want) {
			t.Fatalf("出参不符：got=%+v want=%+v", result, want)
		}
		if want := apisExpectedReceipt(request.requestId); receipt != want {
			t.Fatalf("计量回执不符：%+v（期望 %+v）", receipt, want)
		}
	})
}

// TestApisDualMailSendBusinessError - 双协议 MailSend 业务失败等价：
// INVALID_ARGUMENT（非法收件人；服务端拒绝、不触上游）与 UPSTREAM_ERROR（SMTP 投递失败）两个码
// 在 HTTP 与 gRPC 下 Error.Code / HTTPStatus / Message 逐字一致（04 §2.4 同一映射表）
func TestApisDualMailSendBusinessError(t *testing.T) {

	cases := []struct {
		name       string
		code       string
		httpStatus int
	}{
		{"非法收件人", apis.ErrorCodeInvalidArgument, http.StatusBadRequest},
		{"投递失败", apis.ErrorCodeUpstreamError, http.StatusBadGateway},
	}
	runApisDual(t, func(t *testing.T, fake *apisFake, client *Client) {
		for _, item := range cases {
			t.Run(item.name, func(t *testing.T) {
				message := "代发拒绝：" + item.code
				fake.setFailure(item.code, message, nil)
				_, _, err := client.Apis.Email.Send(t.Context(), email.Input{
					To: []string{"user@example.com"}, Subject: "对账单", Content: "正文",
				})
				var apiErr *apis.Error
				if !errors.As(err, &apiErr) {
					t.Fatalf("业务失败应归一为 *apis.Error：%v", err)
				}
				if apiErr.Code != item.code || apiErr.Message != message || apiErr.HTTPStatus != item.httpStatus {
					t.Fatalf("业务码/提示/HTTP 等价码不符：%+v（期望 %s / %s / %d）", apiErr, item.code, message, item.httpStatus)
				}
			})
		}
	})
}

// TestApisDualHoliday - 双协议法定节假日 typed：Check 单日判定与 Year 整年安排逐字段一致
// （请求体/路由/显式幂等键透传 + 结果字段 + 计量回执）
func TestApisDualHoliday(t *testing.T) {

	runApisDual(t, func(t *testing.T, fake *apisFake, client *Client) {
		check, receipt, err := client.Apis.Holiday.Check(t.Context(), "2027-01-01", "req_holiday_check")
		if err != nil {
			t.Fatalf("Holiday.Check 失败: %v", err)
		}
		request := fake.lastRequest(t)
		if request.method != http.MethodPost || request.path != "/api/v1/apis/cn-holiday/check" {
			t.Fatalf("Check 请求路由不符：%+v", request)
		}
		if request.requestId != "req_holiday_check" {
			t.Fatalf("显式幂等键应原样下发：%+v", request)
		}
		if body := fake.lastHolidayCheck(t); body != (apisFakeHolidayCheckBody{Date: "2027-01-01"}) {
			t.Fatalf("Check 请求体不符：%+v", body)
		}
		if want := apisExpectedHolidayCheck("2027-01-01"); check != want {
			t.Fatalf("单日判定结果不符：%+v（期望 %+v）", check, want)
		}
		if want := apisExpectedReceipt("req_holiday_check"); receipt != want {
			t.Fatalf("计量回执不符：%+v（期望 %+v）", receipt, want)
		}

		year, receipt, err := client.Apis.Holiday.Year(t.Context(), 2027, "req_holiday_year")
		if err != nil {
			t.Fatalf("Holiday.Year 失败: %v", err)
		}
		request = fake.lastRequest(t)
		if request.method != http.MethodPost || request.path != "/api/v1/apis/cn-holiday/year" {
			t.Fatalf("Year 请求路由不符：%+v", request)
		}
		if request.requestId != "req_holiday_year" {
			t.Fatalf("显式幂等键应原样下发：%+v", request)
		}
		if body := fake.lastHolidayYear(t); body != (apisFakeHolidayYearBody{Year: 2027}) {
			t.Fatalf("Year 请求体不符：%+v", body)
		}
		if want := apisExpectedHolidayYear(2027); !reflect.DeepEqual(year, want) {
			t.Fatalf("整年安排结果不符：%+v（期望 %+v）", year, want)
		}
		if want := apisExpectedReceipt("req_holiday_year"); receipt != want {
			t.Fatalf("计量回执不符：%+v（期望 %+v）", receipt, want)
		}
	})
}

// TestApisDualHolidayBusinessError - 双协议法定节假日业务失败等价：
// NOT_FOUND（未发布年份，404）与 INVALID_ARGUMENT（非法日期/年份越界，400）跨协议逐字一致
func TestApisDualHolidayBusinessError(t *testing.T) {

	cases := []struct {
		name       string
		code       string
		httpStatus int
	}{
		{"未发布年份", apis.ErrorCodeNotFound, http.StatusNotFound},
		{"入参非法", apis.ErrorCodeInvalidArgument, http.StatusBadRequest},
	}
	runApisDual(t, func(t *testing.T, fake *apisFake, client *Client) {
		for _, item := range cases {
			t.Run(item.name, func(t *testing.T) {
				message := "节假日拒绝：" + item.code
				fake.setFailure(item.code, message, nil)
				_, _, err := client.Apis.Holiday.Check(t.Context(), "2099-01-01")
				var apiErr *apis.Error
				if !errors.As(err, &apiErr) {
					t.Fatalf("业务失败应归一为 *apis.Error：%v", err)
				}
				if apiErr.Code != item.code || apiErr.Message != message || apiErr.HTTPStatus != item.httpStatus {
					t.Fatalf("业务码/提示/HTTP 等价码不符：%+v（期望 %s / %s / %d）", apiErr, item.code, message, item.httpStatus)
				}
				_, _, err = client.Apis.Holiday.Year(t.Context(), 2099)
				if !errors.As(err, &apiErr) || apiErr.Code != item.code {
					t.Fatalf("Year 业务失败应归一：%v", err)
				}
			})
		}
	})
}

// TestApisDualRegion - 双协议行政区划代码 typed：Lookup / Children（含全国省级）/ Provinces / Search
// 逐字段一致（请求体/路由/显式幂等键透传 + 结果字段 + 计量回执）
func TestApisDualRegion(t *testing.T) {

	runApisDual(t, func(t *testing.T, fake *apisFake, client *Client) {
		lookup, receipt, err := client.Apis.Region.Lookup(t.Context(), "330902001001", "req_region_lookup")
		if err != nil {
			t.Fatalf("Region.Lookup 失败: %v", err)
		}
		request := fake.lastRequest(t)
		if request.method != http.MethodPost || request.path != "/api/v1/apis/cn-region/lookup" {
			t.Fatalf("Lookup 请求路由不符：%+v", request)
		}
		if request.requestId != "req_region_lookup" {
			t.Fatalf("显式幂等键应原样下发：%+v", request)
		}
		if body := fake.lastRegionLookup(t); body != (apisFakeRegionLookupBody{Code: "330902001001"}) {
			t.Fatalf("Lookup 请求体不符：%+v", body)
		}
		if want := apisExpectedRegionLookup("330902001001"); !reflect.DeepEqual(lookup, want) {
			t.Fatalf("按代码查询结果不符：%+v（期望 %+v）", lookup, want)
		}
		if want := apisExpectedReceipt("req_region_lookup"); receipt != want {
			t.Fatalf("计量回执不符：%+v（期望 %+v）", receipt, want)
		}

		children, receipt, err := client.Apis.Region.Children(t.Context(), "3309", "req_region_children")
		if err != nil {
			t.Fatalf("Region.Children 失败: %v", err)
		}
		request = fake.lastRequest(t)
		if request.method != http.MethodPost || request.path != "/api/v1/apis/cn-region/children" {
			t.Fatalf("Children 请求路由不符：%+v", request)
		}
		if request.requestId != "req_region_children" {
			t.Fatalf("显式幂等键应原样下发：%+v", request)
		}
		if body := fake.lastRegionChildren(t); body != (apisFakeRegionChildrenBody{ParentCode: "3309"}) {
			t.Fatalf("Children 请求体不符：%+v", body)
		}
		if want := apisExpectedRegionChildren("3309"); !reflect.DeepEqual(children, want) {
			t.Fatalf("下级列表结果不符：%+v（期望 %+v）", children, want)
		}
		if want := apisExpectedReceipt("req_region_children"); receipt != want {
			t.Fatalf("计量回执不符：%+v（期望 %+v）", receipt, want)
		}

		provinces, receipt, err := client.Apis.Region.Provinces(t.Context(), "req_region_provinces")
		if err != nil {
			t.Fatalf("Region.Provinces 失败: %v", err)
		}
		if body := fake.lastRegionChildren(t); body != (apisFakeRegionChildrenBody{ParentCode: ""}) {
			t.Fatalf("Provinces 请求体应为空 parentCode：%+v", body)
		}
		if want := apisExpectedRegionChildren(""); !reflect.DeepEqual(provinces, want) {
			t.Fatalf("全国省级列表结果不符：%+v（期望 %+v）", provinces, want)
		}
		if provinces.Parent != nil {
			t.Fatalf("全国省级列表 parent 应为 nil：%+v", provinces.Parent)
		}
		if want := apisExpectedReceipt("req_region_provinces"); receipt != want {
			t.Fatalf("计量回执不符：%+v（期望 %+v）", receipt, want)
		}

		search, receipt, err := client.Apis.Region.Search(t.Context(),
			region.SearchInput{Keyword: "舟山", Level: region.LevelCity, Limit: 1}, "req_region_search")
		if err != nil {
			t.Fatalf("Region.Search 失败: %v", err)
		}
		request = fake.lastRequest(t)
		if request.method != http.MethodPost || request.path != "/api/v1/apis/cn-region/search" {
			t.Fatalf("Search 请求路由不符：%+v", request)
		}
		if request.requestId != "req_region_search" {
			t.Fatalf("显式幂等键应原样下发：%+v", request)
		}
		if body := fake.lastRegionSearch(t); body != (apisFakeRegionSearchBody{Keyword: "舟山", Level: 2, Limit: 1}) {
			t.Fatalf("Search 请求体不符：%+v", body)
		}
		if want := apisExpectedRegionSearch("舟山", 2, 1); !reflect.DeepEqual(search, want) {
			t.Fatalf("搜索结果不符：%+v（期望 %+v）", search, want)
		}
		if want := apisExpectedReceipt("req_region_search"); receipt != want {
			t.Fatalf("计量回执不符：%+v（期望 %+v）", receipt, want)
		}
	})
}

// TestApisDualRegionBusinessError - 双协议行政区划业务失败等价：
// NOT_FOUND（未知代码，404）与 INVALID_ARGUMENT（入参非法，400）跨协议逐字一致
func TestApisDualRegionBusinessError(t *testing.T) {

	cases := []struct {
		name       string
		code       string
		httpStatus int
	}{
		{"未知代码", apis.ErrorCodeNotFound, http.StatusNotFound},
		{"入参非法", apis.ErrorCodeInvalidArgument, http.StatusBadRequest},
	}
	runApisDual(t, func(t *testing.T, fake *apisFake, client *Client) {
		for _, item := range cases {
			t.Run(item.name, func(t *testing.T) {
				message := "行政区划拒绝：" + item.code
				fake.setFailure(item.code, message, nil)
				_, _, err := client.Apis.Region.Lookup(t.Context(), "999999")
				var apiErr *apis.Error
				if !errors.As(err, &apiErr) {
					t.Fatalf("业务失败应归一为 *apis.Error：%v", err)
				}
				if apiErr.Code != item.code || apiErr.Message != message || apiErr.HTTPStatus != item.httpStatus {
					t.Fatalf("业务码/提示/HTTP 等价码不符：%+v（期望 %s / %s / %d）", apiErr, item.code, message, item.httpStatus)
				}
				_, _, err = client.Apis.Region.Search(t.Context(), region.SearchInput{Keyword: " "})
				if !errors.As(err, &apiErr) || apiErr.Code != item.code {
					t.Fatalf("Search 业务失败应归一：%v", err)
				}
			})
		}
	})
}

// TestApisDualUsagePagination - 双协议 Usage：筛选条件抵达服务端（回显进流水行）+ 分页字段 +
// 只读调用不下发调用级幂等键
func TestApisDualUsagePagination(t *testing.T) {

	runApisDual(t, func(t *testing.T, fake *apisFake, client *Client) {
		filter := apisUsageFilter{
			Page: 2, Capability: "ip-locate", ProductId: 3,
			ChargeMode: apisCannedChargeMode, RequestId: "req_row_0001", CreateAt: 1700000000000,
		}
		page, err := client.Apis.Usage(t.Context(), apis.UsageQuery{
			Page: filter.Page, Limit: 20, Capability: filter.Capability, ProductId: filter.ProductId,
			ChargeMode: filter.ChargeMode, RequestId: filter.RequestId,
			CreateAt: []int64{filter.CreateAt, 1800000000000},
		})
		if err != nil {
			t.Fatalf("Usage 失败: %v", err)
		}
		if page.Count != apisCannedCount || page.Page != filter.Page || len(page.Records) != 1 {
			t.Fatalf("分页结果不符：%+v", page)
		}
		if want := apisExpectedUsageRow(filter); page.Records[0] != want {
			t.Fatalf("流水行不符：%+v（期望 %+v）", page.Records[0], want)
		}
		request := fake.lastRequest(t)
		if request.method != http.MethodGet || request.path != "/api/v1/apis/usage" {
			t.Fatalf("请求路由不符：%+v", request)
		}
		if request.requestId != "" {
			t.Fatalf("只读调用不应下发调用级幂等键：%+v", request)
		}
	})
}

// TestApisDualAccount - 双协议 Account：账户总览五字段跨协议一致 + 只读调用不下发调用级幂等键
func TestApisDualAccount(t *testing.T) {

	runApisDual(t, func(t *testing.T, fake *apisFake, client *Client) {
		view, err := client.Apis.Account(t.Context())
		if err != nil {
			t.Fatalf("Account 失败: %v", err)
		}
		if want := apisExpectedAccountView(); view != want {
			t.Fatalf("账户总览不符：%+v（期望 %+v）", view, want)
		}
		request := fake.lastRequest(t)
		if request.method != http.MethodGet || request.path != "/api/v1/apis/account" {
			t.Fatalf("请求路由不符：%+v", request)
		}
		if request.requestId != "" {
			t.Fatalf("只读调用不应下发调用级幂等键：%+v", request)
		}
	})
}

// TestApisDualProducts - 双协议 Products：API 产品目录与定价字段跨协议一致 + 只读调用不下发调用级幂等键
func TestApisDualProducts(t *testing.T) {

	runApisDual(t, func(t *testing.T, fake *apisFake, client *Client) {
		result, err := client.Apis.Products(t.Context())
		if err != nil {
			t.Fatalf("Products 失败: %v", err)
		}
		if want := apisExpectedProductsResult(); !reflect.DeepEqual(result, want) {
			t.Fatalf("产品目录不符：%+v（期望 %+v）", result, want)
		}
		request := fake.lastRequest(t)
		if request.method != http.MethodGet || request.path != "/api/v1/apis/products" {
			t.Fatalf("请求路由不符：%+v", request)
		}
		if request.requestId != "" {
			t.Fatalf("只读调用不应下发调用级幂等键：%+v", request)
		}
	})
}

// TestApisDualSignIn - 双协议每日签到：状态 GET 与签到 POST 都解析出与 HTTP 同形的 data
// （不计量、无计量回执），且两者都不下发调用级幂等键——CheckIn 是刻意例外（服务端按
// 自然日锚点强制幂等，SDK 不下发 X-Request-Id）
func TestApisDualSignIn(t *testing.T) {

	runApisDual(t, func(t *testing.T, fake *apisFake, client *Client) {
		status, err := client.Apis.SignIn.Status(t.Context())
		if err != nil {
			t.Fatalf("SignIn.Status 失败: %v", err)
		}
		if want := apisExpectedSignInStatus(); !reflect.DeepEqual(status, want) {
			t.Fatalf("签到状态不符：%+v（期望 %+v）", status, want)
		}
		request := fake.lastRequest(t)
		if request.method != http.MethodGet || request.path != "/api/v1/apis/signin/status" {
			t.Fatalf("Status 请求路由不符：%+v", request)
		}
		if request.requestId != "" {
			t.Fatalf("签到状态只读调用不应下发调用级幂等键：%+v", request)
		}

		result, err := client.Apis.SignIn.CheckIn(t.Context())
		if err != nil {
			t.Fatalf("SignIn.CheckIn 失败: %v", err)
		}
		if want := apisExpectedSignInCheckIn(); result != want {
			t.Fatalf("签到回执不符：%+v（期望 %+v）", result, want)
		}
		request = fake.lastRequest(t)
		if request.method != http.MethodPost || request.path != "/api/v1/apis/signin/check-in" {
			t.Fatalf("CheckIn 请求路由不符：%+v", request)
		}
		// 刻意例外：CheckIn 不下发调用级幂等键（服务端按自然日锚点强制幂等）
		if request.requestId != "" {
			t.Fatalf("CheckIn 应刻意不下发调用级幂等键：%+v", request)
		}
	})
}

// TestApisDualReferralOverview - 双协议推广总览：只读、不下发调用级幂等键；
// proto 的 commission_amount / commission_points 扁平字段在 gRPC 传输层组合成 HTTP 同形的
// commission{amount,points} 嵌套对象，客户端解析结果跨协议一致
func TestApisDualReferralOverview(t *testing.T) {

	runApisDual(t, func(t *testing.T, fake *apisFake, client *Client) {
		overview, err := client.Apis.Referral.Overview(t.Context())
		if err != nil {
			t.Fatalf("Referral.Overview 失败: %v", err)
		}
		if want := apisExpectedReferralOverview(); !reflect.DeepEqual(overview, want) {
			t.Fatalf("推广总览不符：%+v（期望 %+v）", overview, want)
		}
		request := fake.lastRequest(t)
		if request.method != http.MethodGet || request.path != "/api/v1/apis/referral/overview" {
			t.Fatalf("请求路由不符：%+v", request)
		}
		if request.requestId != "" {
			t.Fatalf("只读调用不应下发调用级幂等键：%+v", request)
		}
	})
}

// TestApisDualReferralPoster - 双协议推广海报数据：只读、不下发调用级幂等键；
// proto 的 project / benefits 嵌套结构在 gRPC 传输层组合成 HTTP 同形的 JSON 对象，
// 客户端解析结果跨协议一致（含首购礼、自购回馈、满额赠礼）。
func TestApisDualReferralPoster(t *testing.T) {

	runApisDual(t, func(t *testing.T, fake *apisFake, client *Client) {
		poster, err := client.Apis.Referral.Poster(t.Context())
		if err != nil {
			t.Fatalf("Referral.Poster 失败: %v", err)
		}
		if want := apisExpectedReferralPoster(); !reflect.DeepEqual(poster, want) {
			t.Fatalf("海报数据不符：%+v（期望 %+v）", poster, want)
		}
		request := fake.lastRequest(t)
		if request.method != http.MethodGet || request.path != "/api/v1/apis/referral/poster" {
			t.Fatalf("请求路由不符：%+v", request)
		}
		if request.requestId != "" {
			t.Fatalf("只读调用不应下发调用级幂等键：%+v", request)
		}
	})
}

// TestApisDualBusinessErrorEquivalence - 跨协议错误等价：6 个业务码在双协议下
// Error.Code 逐字一致、HTTP 等价状态码一致、明细键值与提示文本一致
// （gRPC 侧经 errdetails.ErrorInfo.Reason 还原，HTTP 侧直接取失败信封 code）
func TestApisDualBusinessErrorEquivalence(t *testing.T) {

	cases := []struct {
		name   string
		code   string
		detail map[string]any
	}{
		{"额度耗尽", apis.ErrorCodeQuotaExceeded, map[string]any{"scope": "month", "resetAt": "2026-10-01T00:00:00+08:00"}},
		{"余额不足", apis.ErrorCodeInsufficientBalance, nil},
		{"IP空结果", apis.ErrorCodeIPNotFound, nil},
		{"模糊404认证失败", apis.ErrorCodeNotFound, nil},
		{"速率超限", apis.ErrorCodeRateLimited, map[string]any{"retryAfterMs": 2000}},
		{"账户冻结", apis.ErrorCodeAccountFrozen, nil},
	}
	runApisDual(t, func(t *testing.T, fake *apisFake, client *Client) {
		for _, item := range cases {
			t.Run(item.name, func(t *testing.T) {
				message := "商城拒绝：" + item.code
				fake.setFailure(item.code, message, item.detail)
				_, _, err := client.Apis.IPLocate.Query(t.Context(), "203.0.113.10")
				var apiErr *apis.Error
				if !errors.As(err, &apiErr) {
					t.Fatalf("业务失败应归一为 *apis.Error：%v", err)
				}
				if apiErr.Code != item.code {
					t.Fatalf("业务码应逐字一致：%q ≠ %q", apiErr.Code, item.code)
				}
				if apiErr.Message != message {
					t.Fatalf("提示文本不符：%q ≠ %q", apiErr.Message, message)
				}
				if apiErr.HTTPStatus != apis.HTTPStatusByCode(item.code) {
					t.Fatalf("HTTP 等价状态码不符：%d（期望 %d）", apiErr.HTTPStatus, apis.HTTPStatusByCode(item.code))
				}
				if got, want := apisNormalizeDetail(apiErr.Detail), apisNormalizeDetail(item.detail); !reflect.DeepEqual(got, want) {
					t.Fatalf("明细键值不符：%+v ≠ %+v", apiErr.Detail, item.detail)
				}
			})
		}
	})
}

// apisNormalizeDetail - 明细归一为字符串后比较：键名与值语义跨协议一致，类型随协议
// （HTTP 保持 JSON 原始类型，gRPC 侧服务端把明细扁平化为字符串，04 §2.4）
func apisNormalizeDetail(detail map[string]any) map[string]string {
	normalized := make(map[string]string, len(detail))
	for key, value := range detail {
		normalized[key] = fmt.Sprint(value)
	}
	return normalized
}

// TestApisDualGateNotActivated - 未激活闸门：无 token 或吊销/暂停/席位释放等非放行终态在双协议下
// 都本地闸住，假平台收不到任何请求（服务端凭证校验仍是最终边界）
func TestApisDualGateNotActivated(t *testing.T) {

	runApisDual(t, func(t *testing.T, fake *apisFake, client *Client) {
		client.mu.Lock()
		client.state.ActivationToken = ""
		client.mu.Unlock()
		if _, _, err := client.Apis.IPLocate.Query(t.Context(), "203.0.113.10"); !errors.Is(err, apis.ErrNotActivated) {
			t.Fatalf("无 token 应返回 ErrNotActivated，实际 %v", err)
		}
		for _, status := range []string{
			LicenceProtocol.StatusRevoked, LicenceProtocol.StatusSuspended,
			LicenceProtocol.StatusSeatReleased,
		} {
			client.mu.Lock()
			client.state.ActivationToken = "token"
			client.state.Status = status
			client.mu.Unlock()
			if _, err := client.Apis.Usage(t.Context(), apis.UsageQuery{}); !errors.Is(err, apis.ErrNotActivated) {
				t.Fatalf("状态 %s 应返回 ErrNotActivated，实际 %v", status, err)
			}
		}
		if requests := fake.requestsSnapshot(); len(requests) != 0 {
			t.Fatalf("未激活闸门不得发出任何请求，实际 %d 次：%+v", len(requests), requests)
		}
	})
}

// ============================= gRPC 传输层直测（合成信封与降级反推） =============================

// apisBareFailureServer - 只按 gRPC status 报错的假服务端（不挂 errdetails.ErrorInfo）：
// 覆盖「服务端未挂业务码」的降级分支
type apisBareFailureServer struct {
	apisv1.UnimplementedApisRuntimeServiceServer
	code codes.Code
}

func (this apisBareFailureServer) IPLocate(context.Context, *apisv1.IPLocateRequest) (*apisv1.IPLocateResponse, error) {
	return nil, status.Error(this.code, "服务端未挂业务码")
}

// apisBareFailureTransport - 构建只报 status 的 bufconn 传输层
func apisBareFailureTransport(t *testing.T, code codes.Code) *grpcRuntimeTransport {
	t.Helper()
	listener := bufconn.Listen(1 << 20)
	server := grpc.NewServer()
	apisv1.RegisterApisRuntimeServiceServer(server, apisBareFailureServer{code: code})
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(server.Stop)
	conn, err := grpc.NewClient("passthrough:///bufnet", grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) { return listener.Dial() }))
	if err != nil {
		t.Fatalf("bufconn 建连失败: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	client := &Client{options: Options{HTTPTimeout: 2 * time.Second}}
	activateApisClient(t, client)
	return &grpcRuntimeTransport{client: client, conn: conn, apis: apisv1.NewApisRuntimeServiceClient(conn)}
}

// TestGRPCApisFailureEnvelopeSynthesis - gRPC 失败 → 合成信封的传输层直证：
// RoundTrip 返回 HTTP 等价状态码 + 与 HTTP 失败信封同形的 {code,msg,detail} JSON
func TestGRPCApisFailureEnvelopeSynthesis(t *testing.T) {

	transport := apisBareFailureTransport(t, codes.NotFound)

	// 无 detail 的失败：业务码来自 status 反推，HTTP 等价码来自 04 §2.4 表
	code, raw, err := transport.RoundTrip(context.Background(), http.MethodPost,
		"/api/v1/apis/ip-locate/query", []byte(`{"ip":"203.0.113.10"}`), true)
	if err != nil {
		t.Fatalf("gRPC 业务失败应合成信封而非返回传输错误：%v", err)
	}
	if code != http.StatusNotFound {
		t.Fatalf("HTTP 等价状态码不符：%d（期望 404）", code)
	}
	envelope := map[string]any{}
	if err = json.Unmarshal(raw, &envelope); err != nil {
		t.Fatalf("合成信封应为 JSON：%v（%s）", err, string(raw))
	}
	if envelope["code"] != apis.ErrorCodeNotFound || envelope["msg"] != "服务端未挂业务码" {
		t.Fatalf("合成信封字段不符：%s", string(raw))
	}
	if _, exists := envelope["detail"]; exists {
		t.Fatalf("无明细时不应凭空生成 detail：%s", string(raw))
	}
}

// TestGRPCApisErrorCodeFallbackByStatus - 服务端未挂 ErrorInfo.Reason 时的反推表
// （映射表反转；Unknown/Internal 一律 INTERNAL_ERROR）
func TestGRPCApisErrorCodeFallbackByStatus(t *testing.T) {

	cases := []struct {
		code codes.Code
		want string
	}{
		{codes.InvalidArgument, apis.ErrorCodeInvalidArgument},
		{codes.Unauthenticated, apis.ErrorCodeUnauthorized},
		{codes.PermissionDenied, apis.ErrorCodeForbidden},
		{codes.FailedPrecondition, apis.ErrorCodeInvalidState},
		{codes.ResourceExhausted, apis.ErrorCodeQuotaExceeded},
		{codes.NotFound, apis.ErrorCodeNotFound},
		{codes.Internal, apis.ErrorCodeInternal},
		{codes.Unknown, apis.ErrorCodeInternal},
	}
	for _, item := range cases {
		t.Run(item.code.String(), func(t *testing.T) {
			transport := apisBareFailureTransport(t, item.code)
			_, raw, err := transport.RoundTrip(context.Background(), http.MethodPost,
				"/api/v1/apis/ip-locate/query", []byte(`{"ip":"203.0.113.10"}`), true)
			if err != nil {
				t.Fatalf("应合成信封：%v", err)
			}
			envelope := map[string]any{}
			if err = json.Unmarshal(raw, &envelope); err != nil {
				t.Fatal(err)
			}
			if envelope["code"] != item.want {
				t.Fatalf("status %s 应反推业务码 %s，实际 %v", item.code, item.want, envelope["code"])
			}
		})
	}
}

// TestApisDualMountedOnClientApis - 挂载点自检：两协议客户端都经类型化 Client.Apis 调用
// （避免测试直接摸适配器，保证用例走的是下游真实调用形态）
func TestApisDualMountedOnClientApis(t *testing.T) {

	runApisDual(t, func(t *testing.T, fake *apisFake, client *Client) {
		if client.Apis == nil {
			t.Fatalf("Client.Apis 挂载点缺失")
		}
		if _, _, err := client.Apis.IPLocate.Query(t.Context(), "203.0.113.10"); err != nil {
			t.Fatalf("经 Client.Apis 调用失败：%v", err)
		}
		if got := len(fake.requestsSnapshot()); got != 1 {
			t.Fatalf("应恰好 1 次请求，实际 %d 次", got)
		}
	})
}

// TestApisDualContextCancellation - 调用方取消上下文：双协议都返回可 errors.Is(context.Canceled)
// 的错误且都不是业务错误——客户端取消不是服务端拒绝，严禁伪装成 INTERNAL_ERROR 业务码
// （gRPC 侧 Canceled/DeadlineExceeded/Unavailable 原样透传，与 HTTP 侧传输错误分层一致）
func TestApisDualContextCancellation(t *testing.T) {

	runApisDual(t, func(t *testing.T, fake *apisFake, client *Client) {
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		_, _, err := client.Apis.IPLocate.Query(ctx, "203.0.113.10")
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("取消上下文应返回 context.Canceled，实际 %v", err)
		}
		var apiErr *apis.Error
		if errors.As(err, &apiErr) {
			t.Fatalf("客户端取消不得伪装成业务码：%+v", apiErr)
		}
	})
}

// TestGRPCApisTransportFailurePassthrough - gRPC 传输层故障（拨号失败 → Unavailable）
// 不合成业务信封：与 HTTP 侧连接失败同为传输错误，apis 包不伪装业务码
func TestGRPCApisTransportFailurePassthrough(t *testing.T) {

	conn, err := grpc.NewClient("passthrough:///bufnet", grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) {
			return nil, errors.New("dial refused")
		}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	client := &Client{options: Options{HTTPTimeout: time.Second}}
	activateApisClient(t, client)
	transport := &grpcRuntimeTransport{client: client, conn: conn, apis: apisv1.NewApisRuntimeServiceClient(conn)}

	code, raw, err := transport.RoundTrip(context.Background(), http.MethodPost,
		"/api/v1/apis/ip-locate/query", []byte(`{"ip":"203.0.113.10"}`), true)
	if err == nil {
		t.Fatalf("拨号失败应返回传输错误而非合成信封：code=%d raw=%s", code, string(raw))
	}
	if code != 0 || raw != nil {
		t.Fatalf("传输错误不应带状态码/信封：code=%d raw=%s", code, string(raw))
	}
	if status.Convert(err).Code() != codes.Unavailable {
		t.Fatalf("拨号失败应映射为 Unavailable，实际 %v", err)
	}
}

// TestApisDualNaturalExpiredAllowsProducts - 授权自然过期只限制套餐功能，API 商城全能力
// （账户增长、邮件代发、IP 定位、Usage 等）在双协议下均放行。
func TestApisDualNaturalExpiredAllowsProducts(t *testing.T) {

	runApisDual(t, func(t *testing.T, fake *apisFake, client *Client) {
		client.mu.Lock()
		client.state.ActivationToken = "token"
		client.state.Status = LicenceProtocol.StatusExpired
		client.mu.Unlock()
		if _, err := client.Apis.Account(t.Context()); err != nil {
			t.Fatalf("过期账户总览应放行: %v", err)
		}
		if _, err := client.Apis.Products(t.Context()); err != nil {
			t.Fatalf("过期 API 产品目录应放行: %v", err)
		}
		if _, err := client.Apis.SignIn.Status(t.Context()); err != nil {
			t.Fatalf("过期签到状态应放行: %v", err)
		}
		if _, err := client.Apis.SignIn.CheckIn(t.Context()); err != nil {
			t.Fatalf("过期签到应放行: %v", err)
		}
		if _, err := client.Apis.Referral.Overview(t.Context()); err != nil {
			t.Fatalf("过期推广总览应放行: %v", err)
		}
		if _, err := client.Apis.Referral.Poster(t.Context()); err != nil {
			t.Fatalf("过期推广海报应放行: %v", err)
		}
		if _, err := client.Apis.Referral.EnsureCode(t.Context()); err != nil {
			t.Fatalf("过期自助建码应放行: %v", err)
		}
		if _, _, err := client.Apis.IPLocate.Query(t.Context(), "203.0.113.10"); err != nil {
			t.Fatalf("过期 IP 定位应放行: %v", err)
		}
		if _, _, err := client.Apis.Email.Send(t.Context(), email.Input{To: []string{"a@example.com"}, Subject: "test", Content: "test"}); err != nil {
			t.Fatalf("过期邮件代发应放行: %v", err)
		}
		if _, err := client.Apis.Usage(t.Context(), apis.UsageQuery{}); err != nil {
			t.Fatalf("过期 Usage 查询应放行: %v", err)
		}
		if got := len(fake.requestsSnapshot()); got != 10 {
			t.Fatalf("过期实例的 API 产品调用均应触达平台，实际请求 %d 次", got)
		}
	})
}
