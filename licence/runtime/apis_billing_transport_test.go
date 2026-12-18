package runtime

import (
	"net/http"
	"reflect"
	"testing"

	"github.com/inis-io/aide/licence/apis"
	apisv1 "github.com/inis-io/aide/licence/proto/apis/v1"
)

// 账单与用量汇总（UsageSummary / Bills / BillTake，2026-12）的双协议同组用例与罐头数据：
// 与 apis_transport_test.go 同一假平台（apisFake），HTTP handler 与 gRPC server 共用本文件的
// 罐头构造函数，保证「同一组用例跑两协议」时服务端行为同源。

// apisBillsFilter - 假平台解析出的 Bills 查询条件（HTTP 从 query、gRPC 从 BillsRequest 取，
// 同一结构保证两协议回显一致）
type apisBillsFilter struct {
	Page     int
	BillType string
	Status   string
	No       string
	CreateAt int64
}

// ============================= 罐头数据（HTTP map 形态） =============================

// apisCannedUsageSummaryData - 罐头用量汇总（capability 回显进能力分布与今日实时首行键，
// 证明筛选条件确实抵达服务端；空值回退 ip-locate）
func apisCannedUsageSummaryData(capability string) map[string]any {
	key := capability
	if key == "" {
		key = "ip-locate"
	}
	return map[string]any{
		"range": []string{"2026-12-01", "2026-12-07"},
		"totals": map[string]any{
			"quantity": int64(200), "amount": int64(4500),
			"successCount": int64(190), "rejectCount": int64(8), "errorCount": int64(2),
			"cacheHitQuantity": int64(120), "cacheMissQuantity": int64(80),
			"listAmount": int64(10000), "savedAmount": int64(5500), "pointsAmount": int64(450000),
		},
		"days": []map[string]any{
			{
				"statDate": "2026-12-01", "quantity": int64(120), "amount": int64(3000),
				"successCount": int64(115), "rejectCount": int64(4), "errorCount": int64(1),
				"cacheHitQuantity": int64(70), "listAmount": int64(6000), "savedAmount": int64(3000),
				"pointsAmount": int64(270000),
				"capabilities": []map[string]any{
					{"key": key, "quantity": int64(120), "amount": int64(3000), "pointsAmount": int64(270000)},
				},
			},
			{
				"statDate": "2026-12-02", "quantity": int64(80), "amount": int64(1500),
				"successCount": int64(75), "rejectCount": int64(4), "errorCount": int64(1),
				"cacheHitQuantity": int64(50), "listAmount": int64(4000), "savedAmount": int64(2500),
				"pointsAmount": int64(180000),
				"capabilities": []map[string]any{
					{"key": key, "quantity": int64(80), "amount": int64(1500), "pointsAmount": int64(180000)},
				},
			},
		},
		"capabilities":  []map[string]any{{"key": key, "quantity": int64(200), "amount": int64(4500)}},
		"chargeModes":   []map[string]any{{"key": "metered_balance", "quantity": int64(200), "amount": int64(4500)}},
		"todayRealtime": []map[string]any{{"key": key, "quantity": int64(6), "amount": int64(0)}},
	}
}

// apisCannedBillJSON - 罐头账单行（信封 records 元素 / take 的 data 本体；
// 查询条件回显进行，断言筛选条件确实抵达服务端）
func apisCannedBillJSON(filter apisBillsFilter) map[string]any {
	billType := filter.BillType
	if billType == "" {
		billType = "metered"
	}
	status := filter.Status
	if status == "" {
		status = "settled"
	}
	billNo := filter.No
	if billNo == "" {
		billNo = "BILL-2026-000021"
	}
	return map[string]any{
		"id": int64(21), "billNo": billNo, "userId": int64(9), "billType": billType,
		"periodStart": int64(1767225600000), "periodEnd": int64(1769817600000),
		"subId": int64(0), "orderNo": "", "totalQuantity": int64(128), "totalAmount": int64(6400),
		"detail":    `[{"capability":"ip-locate","charge_mode":"metered_balance","cache_hit":false,"quantity":128,"unit_price":50,"amount":6400}]`,
		"status":    status,
		"createAt":  filter.CreateAt,
	}
}

// apisCannedBillsData - 罐头账单分页结果 {records,count,page}（page 按服务端归一：<1 取 1）
func apisCannedBillsData(filter apisBillsFilter) map[string]any {
	page := filter.Page
	if page < 1 {
		page = 1
	}
	return map[string]any{
		"records": []map[string]any{apisCannedBillJSON(filter)},
		"count":   apisCannedCount, "page": page,
	}
}

// apisCannedBillData - 罐头账单详情（take 的 data 本体；id 原样回显）
func apisCannedBillData(id int64) map[string]any {
	bill := apisCannedBillJSON(apisBillsFilter{})
	bill["id"] = id
	return bill
}

// ============================= 罐头数据（proto 形态，gRPC 假服务端用） =============================

// apisCannedUsageSummaryProto - 罐头用量汇总（proto 形态；取值与 apisCannedUsageSummaryData 逐字一致）
func apisCannedUsageSummaryProto(capability string) *apisv1.UsageSummaryResponse {
	key := capability
	if key == "" {
		key = "ip-locate"
	}
	return &apisv1.UsageSummaryResponse{
		Range: []string{"2026-12-01", "2026-12-07"},
		Totals: &apisv1.UsageSummaryTotals{
			Quantity: 200, Amount: 4500, SuccessCount: 190, RejectCount: 8, ErrorCount: 2,
			CacheHitQuantity: 120, CacheMissQuantity: 80,
			ListAmount: 10000, SavedAmount: 5500, PointsAmount: 450000,
		},
		Days: []*apisv1.UsageSummaryDay{
			{
				StatDate: "2026-12-01", Quantity: 120, Amount: 3000,
				SuccessCount: 115, RejectCount: 4, ErrorCount: 1,
				CacheHitQuantity: 70, ListAmount: 6000, SavedAmount: 3000, PointsAmount: 270000,
				Capabilities: []*apisv1.UsageSummaryGroup{{Key: key, Quantity: 120, Amount: 3000, PointsAmount: 270000}},
			},
			{
				StatDate: "2026-12-02", Quantity: 80, Amount: 1500,
				SuccessCount: 75, RejectCount: 4, ErrorCount: 1,
				CacheHitQuantity: 50, ListAmount: 4000, SavedAmount: 2500, PointsAmount: 180000,
				Capabilities: []*apisv1.UsageSummaryGroup{{Key: key, Quantity: 80, Amount: 1500, PointsAmount: 180000}},
			},
		},
		Capabilities:  []*apisv1.UsageSummaryGroup{{Key: key, Quantity: 200, Amount: 4500}},
		ChargeModes:   []*apisv1.UsageSummaryGroup{{Key: "metered_balance", Quantity: 200, Amount: 4500}},
		TodayRealtime: []*apisv1.UsageSummaryGroup{{Key: key, Quantity: 6, Amount: 0}},
	}
}

// apisCannedBillProto - 罐头账单行（proto 形态；取值与 apisCannedBillJSON 逐字一致）
func apisCannedBillProto(filter apisBillsFilter) *apisv1.Bill {
	billType := filter.BillType
	if billType == "" {
		billType = "metered"
	}
	status := filter.Status
	if status == "" {
		status = "settled"
	}
	billNo := filter.No
	if billNo == "" {
		billNo = "BILL-2026-000021"
	}
	return &apisv1.Bill{
		Id: 21, BillNo: billNo, UserId: 9, BillType: billType,
		PeriodStart: 1767225600000, PeriodEnd: 1769817600000,
		SubId: 0, OrderNo: "", TotalQuantity: 128, TotalAmount: 6400,
		Detail:   `[{"capability":"ip-locate","charge_mode":"metered_balance","cache_hit":false,"quantity":128,"unit_price":50,"amount":6400}]`,
		Status:   status,
		CreateAt: filter.CreateAt,
	}
}

// ============================= 客户端侧期望值（apis 包类型） =============================

// apisExpectedUsageSummary - 客户端应解析出的用量汇总（与两路罐头数据逐字一致）
func apisExpectedUsageSummary(capability string) apis.UsageSummary {
	key := capability
	if key == "" {
		key = "ip-locate"
	}
	return apis.UsageSummary{
		Range: []string{"2026-12-01", "2026-12-07"},
		Totals: apis.UsageSummaryTotals{
			Quantity: 200, Amount: 4500, SuccessCount: 190, RejectCount: 8, ErrorCount: 2,
			CacheHitQuantity: 120, CacheMissQuantity: 80,
			ListAmount: 10000, SavedAmount: 5500, PointsAmount: 450000,
		},
		Days: []apis.UsageSummaryDay{
			{
				StatDate: "2026-12-01", Quantity: 120, Amount: 3000,
				SuccessCount: 115, RejectCount: 4, ErrorCount: 1,
				CacheHitQuantity: 70, ListAmount: 6000, SavedAmount: 3000, PointsAmount: 270000,
				Capabilities: []apis.UsageSummaryGroup{{Key: key, Quantity: 120, Amount: 3000, PointsAmount: 270000}},
			},
			{
				StatDate: "2026-12-02", Quantity: 80, Amount: 1500,
				SuccessCount: 75, RejectCount: 4, ErrorCount: 1,
				CacheHitQuantity: 50, ListAmount: 4000, SavedAmount: 2500, PointsAmount: 180000,
				Capabilities: []apis.UsageSummaryGroup{{Key: key, Quantity: 80, Amount: 1500, PointsAmount: 180000}},
			},
		},
		Capabilities:  []apis.UsageSummaryGroup{{Key: key, Quantity: 200, Amount: 4500}},
		ChargeModes:   []apis.UsageSummaryGroup{{Key: "metered_balance", Quantity: 200, Amount: 4500}},
		TodayRealtime: []apis.UsageSummaryGroup{{Key: key, Quantity: 6, Amount: 0}},
	}
}

// apisExpectedBill - 客户端应解析出的账单行（与两路罐头数据逐字一致）
func apisExpectedBill(filter apisBillsFilter) apis.Bill {
	billType := filter.BillType
	if billType == "" {
		billType = "metered"
	}
	status := filter.Status
	if status == "" {
		status = "settled"
	}
	billNo := filter.No
	if billNo == "" {
		billNo = "BILL-2026-000021"
	}
	return apis.Bill{
		Id: 21, BillNo: billNo, UserId: 9, BillType: billType,
		PeriodStart: 1767225600000, PeriodEnd: 1769817600000,
		SubId: 0, OrderNo: "", TotalQuantity: 128, TotalAmount: 6400,
		Detail:   `[{"capability":"ip-locate","charge_mode":"metered_balance","cache_hit":false,"quantity":128,"unit_price":50,"amount":6400}]`,
		Status:   status,
		CreateAt: filter.CreateAt,
	}
}

// ============================= 用例 =============================

// TestApisDualUsageSummary - 双协议用量汇总：区间/总量（含原价/节省/积分实扣）/日序列/分布
// 跨协议逐字段一致 + 筛选条件真实抵达服务端 + 只读调用不下发调用级幂等键
func TestApisDualUsageSummary(t *testing.T) {

	runApisDual(t, func(t *testing.T, fake *apisFake, client *Client) {
		summary, err := client.Apis.UsageSummary(t.Context(), apis.UsageSummaryQuery{
			Capability: "ip-locate", StatDate: []string{"2026-12-01", "2026-12-07"},
		})
		if err != nil {
			t.Fatalf("UsageSummary 失败: %v", err)
		}
		if want := apisExpectedUsageSummary("ip-locate"); !reflect.DeepEqual(summary, want) {
			t.Fatalf("用量汇总不符：%+v（期望 %+v）", summary, want)
		}
		request := fake.lastRequest(t)
		if request.method != http.MethodGet || request.path != "/api/v1/apis/usage/summary" {
			t.Fatalf("请求路由不符：%+v", request)
		}
		if request.requestId != "" {
			t.Fatalf("只读调用不应下发调用级幂等键：%+v", request)
		}
	})
}

// TestApisDualBills - 双协议账单分页：筛选条件抵达服务端 + 分页回显 + 账单行字段跨协议一致
func TestApisDualBills(t *testing.T) {

	runApisDual(t, func(t *testing.T, fake *apisFake, client *Client) {
		filter := apisBillsFilter{
			Page: 2, BillType: "metered", Status: "settled", No: "BILL-2026-000021", CreateAt: 1700000000000,
		}
		page, err := client.Apis.Bills(t.Context(), apis.BillsQuery{
			Page: filter.Page, Limit: 20, BillType: filter.BillType, Status: filter.Status,
			No: filter.No, CreateAt: []int64{filter.CreateAt, 1800000000000},
		})
		if err != nil {
			t.Fatalf("Bills 失败: %v", err)
		}
		if page.Count != apisCannedCount || page.Page != filter.Page || len(page.Records) != 1 {
			t.Fatalf("分页结果不符：%+v", page)
		}
		if want := apisExpectedBill(filter); page.Records[0] != want {
			t.Fatalf("账单行不符：%+v（期望 %+v）", page.Records[0], want)
		}
		request := fake.lastRequest(t)
		if request.method != http.MethodGet || request.path != "/api/v1/apis/bills" {
			t.Fatalf("请求路由不符：%+v", request)
		}
		if request.requestId != "" {
			t.Fatalf("只读调用不应下发调用级幂等键：%+v", request)
		}
	})
}

// TestApisDualBillTake - 双协议账单详情：id 抵达服务端 + 账单字段跨协议一致 + 明细快照可解析
func TestApisDualBillTake(t *testing.T) {

	runApisDual(t, func(t *testing.T, fake *apisFake, client *Client) {
		bill, err := client.Apis.BillTake(t.Context(), 21)
		if err != nil {
			t.Fatalf("BillTake 失败: %v", err)
		}
		if want := apisExpectedBill(apisBillsFilter{}); bill != want {
			t.Fatalf("账单详情不符：%+v（期望 %+v）", bill, want)
		}
		details, err := bill.Details()
		if err != nil {
			t.Fatalf("明细快照解析失败: %v", err)
		}
		wantDetails := []apis.BillDetailRow{{
			Capability: "ip-locate", ChargeMode: "metered_balance", CacheHit: false,
			Quantity: 128, UnitPrice: 50, Amount: 6400,
		}}
		if !reflect.DeepEqual(details, wantDetails) {
			t.Fatalf("明细快照不符：%+v（期望 %+v）", details, wantDetails)
		}
		request := fake.lastRequest(t)
		if request.method != http.MethodGet || request.path != "/api/v1/apis/bills/take" {
			t.Fatalf("请求路由不符：%+v", request)
		}
		if request.requestId != "" {
			t.Fatalf("只读调用不应下发调用级幂等键：%+v", request)
		}
	})
}
