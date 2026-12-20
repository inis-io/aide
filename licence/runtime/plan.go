package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/inis-io/aide/licence/apis/core"
	LicenceProtocol "github.com/inis-io/aide/licence/protocol"
)

// 本文件承载项目套餐运行面的 SDK 公开方法：在售套餐目录查询（PlansCatalog）与套餐订单
// （PlanOrderCreate 购买/升级/续费下单、PlanOrderQuery 查单、PlanOrderCancel 取消、PlanOrderRows 分页）。
// licen-hub 为收款商户（inis-pay 收银台）：下单返回收银台链接，客户在收银台完成支付，
// 支付结果经回调通知（callback 事件 license.plan.changed）与信封重签生效，SDK 侧只负责下单/查单/取消。
//
// 契约形态与星链中枢同一范式（docs：proto/licence/v1/protocol-matrix.yaml 套餐运行面五行）：
// 业务语义只写一份（本文件），公开方法 → planCall → 根 Client doRequest（withSign=true，
// activation-sign-v1 凭证族）→ 传输层 switch 双侧 case（HTTP 直发 / gRPC 映射为同形信封）。
// 信封为 {code:0,msg:"ok",data:…} / {code:"业务码",msg,detail}，统一经 core.ParseEnvelope 解析——
// 业务拒绝返回 *apis.Error（errors.As 断言），传输/网络错误原样返回，不伪装业务码。
//
// 金额语义：线上一律 float64 元（服务端内部为万分，边界换算由服务端负责）。
// 幂等键：下单幂等键 = requestId（显式传入优先，缺省经 core.ResolveRequestID 自动生成 req_ 前缀键
// 并在结果中回显供对账），取消幂等键 = 订单号；均经 X-Request-Id 头 / metadata x-request-id 透传，
// 不进任何签名 canonical。

// 套餐计费周期（与 licen-hub 服务端逐字一致）
const (
	// PlanBillingMonthly - 包月
	PlanBillingMonthly = "monthly"
	// PlanBillingYearly - 包年
	PlanBillingYearly = "yearly"
	// PlanBillingBuyout - 买断
	PlanBillingBuyout = "buyout"
)

// 套餐订单类型（由服务端按当前套餐自动判定）
const (
	// PlanOrderTypePurchase - 新购（当前无付费套餐）
	PlanOrderTypePurchase = "purchase"
	// PlanOrderTypeUpgrade - 升级（目标套餐档位高于当前）
	PlanOrderTypeUpgrade = "upgrade"
	// PlanOrderTypeRenew - 续费（同套餐同周期）
	PlanOrderTypeRenew = "renew"
)

// 套餐订单状态机
const (
	// PlanOrderStatusPending - 待支付（仅该状态可取消）
	PlanOrderStatusPending = "pending"
	// PlanOrderStatusPaid - 已支付（套餐权益经信封重签生效）
	PlanOrderStatusPaid = "paid"
	// PlanOrderStatusCancelled - 已取消（仅 pending 可流转到此态）
	PlanOrderStatusCancelled = "cancelled"
	// PlanOrderStatusClosed - 已关闭（超期未支付由服务端关单）
	PlanOrderStatusClosed = "closed"
)

// ErrPlanNotActivated - 套餐运行面未激活闸门：根 Client 无 activation token，
// 或授权状态既非放行态也非自然过期时，PlansCatalog/PlanOrder* 直接返回本错误（不发请求）；
// 自然过期允许续费与换档新购，服务端的凭证校验仍是最终边界。
var ErrPlanNotActivated = errors.New("plan: 许可证未激活或授权状态不可用")

// PlanCatalogOption - 套餐计费选项
type PlanCatalogOption struct {
	// Billing - 计费周期（PlanBillingMonthly / PlanBillingYearly / PlanBillingBuyout）
	Billing string `json:"billing"`
	// Price - 标价（元）
	Price float64 `json:"price"`
	// ComparePrice - 划线价（元，0 = 未设置）：仅展示用参考原价（划线显示），不参与任何计价
	ComparePrice float64 `json:"comparePrice"`
	// SalePrice - 货架展示价（元）：按该实例视角算入生效的创始价或折扣
	// （创始价与常规折扣/召回互斥，命中其一即不再叠加），不含升级抵扣；
	// 仅供展示，下单金额以 PlanOrderCreate 服务端结算为准
	SalePrice float64 `json:"salePrice"`
	// DiscountTag - 折扣/创始标签（如 "8折·试用期内"、"创始价"，无折扣为空串）
	DiscountTag string `json:"discountTag"`
	// FounderLeft - 创始价剩余名额（-1 = 该选项非创始价）；
	// 服务端展示口径：已扣减营销「虚拟已购」（virtual_sold），真实计价与防超卖不受影响
	FounderLeft int `json:"founderLeft"`
	// CreditAmount - 升级抵扣预览（元，0 = 无）：升级视角下旧套餐剩余价值的预估抵扣，
	// 随剩余期限逐日变化，仅供展示参考，结算以 PlanOrderCreate 为准
	CreditAmount float64 `json:"creditAmount"`
	// DiscountExpireAt - 折扣截止（毫秒，0 = 无时限或该项无折扣）：
	// period = 限时窗口结束 / trial = 体验期结束 / recall = 召回窗口结束；创始价与长期折扣恒为 0。
	// 仅供展示倒计时，服务端计价按自身时钟判定
	DiscountExpireAt int64 `json:"discountExpireAt"`
}

// PlanCatalogItem - 套餐目录项（含停售套餐：SaleStatus=off 时仍带计费选项用于正常展示价格，
// 但不可下单，客户端应展示「尚未开售」并禁用购买；已下架套餐不会出现在目录中）
type PlanCatalogItem struct {
	// PlanCode - 套餐编码（下单入参）
	PlanCode string `json:"planCode"`
	// PlanName - 套餐名称
	PlanName string `json:"planName"`
	// SaleStatus - 售卖状态（on = 在售；off = 停售）。
	// off 时 Options 照常下发（价格可正常展示），但下单接口按停售拒绝；
	// 已下架（delisted）的套餐不下发到目录，客户端无需感知该状态
	SaleStatus string `json:"saleStatus"`
	// PointsDeductEnabled / PointsDeductRate - 积分抵扣配置（卖家开关 + 抵扣比例 0~30%，100 积分 = 1 元）
	PointsDeductEnabled bool `json:"pointsDeductEnabled"`
	PointsDeductRate    int  `json:"pointsDeductRate"`
	// Grade - 档位权重（0-1000，升降级判定依据）
	Grade int `json:"grade"`
	// Badge - 营销角标（如 "推荐"）
	Badge string `json:"badge"`
	// Summary - 一句话卖点
	Summary string `json:"summary"`
	// Entitlements - 统一权益表（模块编码 → bool / 数值，与许可证载荷 entitlements 同语义）
	Entitlements map[string]any `json:"entitlements"`
	// Options - 计费选项（仅含在售周期；下架周期不出现）
	Options []PlanCatalogOption `json:"options"`
}

// PlanCurrentSnapshot - 当前生效付费套餐快照
type PlanCurrentSnapshot struct {
	// PlanCode - 套餐编码
	PlanCode string `json:"planCode"`
	// PlanName - 套餐名称
	PlanName string `json:"planName"`
	// Billing - 计费周期
	Billing string `json:"billing"`
	// ValidUntil - 套餐有效期截止（RFC3339，与许可证载荷期限字段同格式）
	ValidUntil string `json:"validUntil"`
	// Kind - 套餐类型（trial / subscription / buyout）
	Kind string `json:"kind"`
	// ValidFrom - 当前连续付费周期起点
	ValidFrom string `json:"validFrom"`
	// PlanStatus - 套餐状态（ACTIVE / EXPIRING / GRACE / EXPIRED）
	PlanStatus string `json:"planStatus"`
	// GraceDays - 套餐宽限天数
	GraceDays int `json:"graceDays"`
}

// PlanBaseSnapshot - 项目免费标准版快照
type PlanBaseSnapshot struct {
	PlanCode     string         `json:"planCode"`
	PlanName     string         `json:"planName"`
	Entitlements map[string]any `json:"entitlements"`
}

// PlansCatalogResult - 套餐目录回执（含停售套餐：`SaleStatus=off` 时选项照常下发、仅不可下单；
// 已下架套餐不返回）
type PlansCatalogResult struct {
	// Plans - 套餐列表（在售 + 停售；已下架不下发；按 sort/grade 服务端排序原样返回）
	Plans []PlanCatalogItem
	// CurrentPlan - 当前生效付费套餐快照（无付费套餐或套餐已到期时为 nil；服务端返回空对象同样归一为 nil）
	CurrentPlan *PlanCurrentSnapshot
	// LastPlan - 最近一次体验/付费套餐快照（含到期状态）
	LastPlan *PlanCurrentSnapshot
	// BasePlan - 项目免费标准版快照
	BasePlan *PlanBaseSnapshot
}

// plansCatalogData - 目录响应 data（双协议同形：HTTP 为服务端原文，gRPC 为传输层合成）
type plansCatalogData struct {
	Plans       []PlanCatalogItem    `json:"plans"`
	CurrentPlan *PlanCurrentSnapshot `json:"currentPlan"`
	LastPlan    *PlanCurrentSnapshot `json:"lastPlan"`
	BasePlan    *PlanBaseSnapshot    `json:"basePlan"`
}

// PlansCatalog - 在售套餐目录查询（只读，不带幂等键）。
/**
 * @param ctx context.Context - 调用上下文
 * @return PlansCatalogResult - 在售套餐列表 + 当前生效付费套餐快照
 * @example：
 * 	catalog, err := client.PlansCatalog(ctx)
 * 	for _, plan := range catalog.Plans { ... }
 */
func (this *Client) PlansCatalog(ctx context.Context) (PlansCatalogResult, error) {

	data, err := this.planCall(ctx, http.MethodGet, "/api/v1/plans/catalog", nil, "")
	if err != nil {
		return PlansCatalogResult{}, err
	}
	var payload plansCatalogData
	if err = json.Unmarshal(data, &payload); err != nil {
		return PlansCatalogResult{}, fmt.Errorf("plan: catalog 响应解析失败：%w", err)
	}
	// 无付费套餐时服务端可返回空对象或缺省，统一归一为 nil
	if payload.CurrentPlan != nil && payload.CurrentPlan.PlanCode == "" {
		payload.CurrentPlan = nil
	}
	return PlansCatalogResult{Plans: payload.Plans, CurrentPlan: payload.CurrentPlan, LastPlan: payload.LastPlan, BasePlan: payload.BasePlan}, nil
}

// PlanOrderCreateInput - 套餐下单入参
type PlanOrderCreateInput struct {
	// PlanCode - 套餐编码（必填，取自 PlansCatalog 目录项）
	PlanCode string
	// Billing - 计费周期（必填：monthly / yearly / buyout）
	Billing string
	// RequestId - 幂等键（可选；缺省自动生成 req_ 前缀键并在结果中回显。
	// 同一实例同一 requestId 重复下单返回既有订单，不重复建单）
	RequestId string
	// UseBalance - 是否使用账户余额抵扣：true 时优先用授权账号钱包可用余额抵扣（不足部分走收银台，
	// 全额抵扣时订单立即交付）；false（默认）全额走收银台
	UseBalance bool
	// UsePoints - 是否使用钱包积分抵扣：true 时按套餐积分抵扣配置（≤30%）抵扣，剩余再走余额/收银台
	UsePoints bool
}

// PlanOrderCreateResult - 套餐下单回执
type PlanOrderCreateResult struct {
	// OrderNo - 订单号（后续 PlanOrderQuery / PlanOrderCancel 使用同一单号）
	OrderNo string
	// Amount - 订单应付总额（元，抵扣前）
	Amount float64
	// PayUrl - inis-pay 收银台链接（余额全额抵扣后为空）
	PayUrl string
	// ExpiredAt - 收银台过期时间（毫秒；超期未支付服务端先查单再关单）
	ExpiredAt int64
	// BalanceAmount - 余额抵扣金额（元，0 = 未使用余额）
	BalanceAmount float64
	// CashAmount - 需收银台支付的现金金额（元，= Amount - BalanceAmount）
	CashAmount float64
	// Paid - 是否已支付并交付（余额/积分全额抵扣时为 true，无需轮询支付结果）
	Paid bool
	// PointsAmount - 积分抵扣金额（元，0 = 未使用积分）
	PointsAmount float64
	// PointsUsed - 积分抵扣数量（界面单位积分，100 积分 = 1 元）
	PointsUsed float64
	// RequestId - 实际生效的幂等键（显式传入的原样回显，缺省的为自动生成值；对账依据）
	RequestId string
}

// planOrderCreateData - 下单响应 data
type planOrderCreateData struct {
	OrderNo       string  `json:"orderNo"`
	Amount        float64 `json:"amount"`
	PayUrl        string  `json:"payUrl"`
	ExpiredAt     int64   `json:"expiredAt"`
	BalanceAmount float64 `json:"balanceAmount"`
	CashAmount    float64 `json:"cashAmount"`
	Paid          bool    `json:"paid"`
	PointsAmount  float64 `json:"pointsAmount"`
	PointsUsed    float64 `json:"pointsUsed"`
}

// PlanOrderCreate - 套餐下单：创建订单并返回 inis-pay 收银台链接。
// 订单类型（purchase/upgrade/renew）由服务端按当前生效套餐自动判定；幂等键 requestId
// 同时写入请求体与 X-Request-Id 头 / metadata（服务端防呆：两者不一致即 INVALID_ARGUMENT）。
/**
 * @param ctx context.Context - 调用上下文
 * @param input PlanOrderCreateInput - 套餐编码 / 计费周期 / 幂等键
 * @return PlanOrderCreateResult - 订单号 / 金额（元）/ 收银台链接 / 过期时间
 * @example：
 * 	result, err := client.PlanOrderCreate(ctx, licence.PlanOrderCreateInput{PlanCode: "pro", Billing: licence.PlanBillingYearly})
 */
func (this *Client) PlanOrderCreate(ctx context.Context, input PlanOrderCreateInput) (PlanOrderCreateResult, error) {

	planCode := strings.TrimSpace(input.PlanCode)
	if planCode == "" {
		return PlanOrderCreateResult{}, errors.New("plan: 套餐编码不能为空")
	}
	billing := strings.TrimSpace(input.Billing)
	if billing != PlanBillingMonthly && billing != PlanBillingYearly && billing != PlanBillingBuyout {
		return PlanOrderCreateResult{}, errors.New("plan: 计费周期必须为 monthly / yearly / buyout")
	}
	requestId := core.ResolveRequestID(input.RequestId)
	body, err := json.Marshal(map[string]any{
		"planCode": planCode, "billing": billing, "requestId": requestId,
		"useBalance": input.UseBalance, "usePoints": input.UsePoints,
	})
	if err != nil {
		return PlanOrderCreateResult{}, err
	}
	data, err := this.planCall(ctx, http.MethodPost, "/api/v1/plan-orders/create", body, requestId)
	if err != nil {
		return PlanOrderCreateResult{}, err
	}
	var payload planOrderCreateData
	if err = json.Unmarshal(data, &payload); err != nil {
		return PlanOrderCreateResult{}, fmt.Errorf("plan: create 响应解析失败：%w", err)
	}
	return PlanOrderCreateResult{
		OrderNo: payload.OrderNo, Amount: payload.Amount, PayUrl: payload.PayUrl,
		ExpiredAt: payload.ExpiredAt, BalanceAmount: payload.BalanceAmount,
		CashAmount: payload.CashAmount, Paid: payload.Paid,
		PointsAmount: payload.PointsAmount, PointsUsed: payload.PointsUsed, RequestId: requestId,
	}, nil
}

// PlanOrder - 套餐订单条目
type PlanOrder struct {
	// OrderNo - 订单号
	OrderNo string `json:"orderNo"`
	// OrderType - 订单类型（purchase / upgrade / renew）
	OrderType string `json:"orderType"`
	// PlanCode - 套餐编码
	PlanCode string `json:"planCode"`
	// PlanName - 套餐名称
	PlanName string `json:"planName"`
	// Billing - 计费周期
	Billing string `json:"billing"`
	// Amount - 金额（元）
	Amount float64 `json:"amount"`
	// Status - 订单状态（pending / paid / cancelled / closed）
	Status string `json:"status"`
	// PayUrl - 收银台链接（仅 pending 有值）
	PayUrl string `json:"payUrl"`
	// PaidAt - 支付时间（毫秒，0 = 未支付）
	PaidAt int64 `json:"paidAt"`
	// CreateAt - 下单时间（毫秒）
	CreateAt int64 `json:"createAt"`
	// BalanceAmount - 余额抵扣金额（元，0 = 未使用余额）
	BalanceAmount float64 `json:"balanceAmount"`
	// CashAmount - 收银台现金金额（元，= Amount - BalanceAmount - PointsAmount）
	CashAmount float64 `json:"cashAmount"`
	// PointsAmount - 积分抵扣金额（元，0 = 未使用积分）
	PointsAmount float64 `json:"pointsAmount"`
	// PointsUsed - 积分抵扣数量（界面单位积分，100 积分 = 1 元）
	PointsUsed float64 `json:"pointsUsed"`
}

// PlanOrderQuery - 查单：按订单号查询本实例订单（支付后轮询用；他实例订单按 NOT_FOUND 模糊处理）。
/**
 * @param ctx context.Context - 调用上下文
 * @param orderNo string - 订单号（PlanOrderCreate 返回值）
 * @return PlanOrder - 订单快照
 * @example：
 * 	order, err := client.PlanOrderQuery(ctx, "PLO-2026-000001")
 */
func (this *Client) PlanOrderQuery(ctx context.Context, orderNo string) (PlanOrder, error) {

	orderNo = strings.TrimSpace(orderNo)
	if orderNo == "" {
		return PlanOrder{}, errors.New("plan: 订单号不能为空")
	}
	body, err := json.Marshal(map[string]any{"orderNo": orderNo})
	if err != nil {
		return PlanOrder{}, err
	}
	data, err := this.planCall(ctx, http.MethodPost, "/api/v1/plan-orders/query", body, "")
	if err != nil {
		return PlanOrder{}, err
	}
	var order PlanOrder
	if err = json.Unmarshal(data, &order); err != nil {
		return PlanOrder{}, fmt.Errorf("plan: query 响应解析失败：%w", err)
	}
	return order, nil
}

// PlanOrderCancel - 取消订单（仅 pending 可取消；非 pending 返回 *apis.Error{INVALID_STATE}）。
// 幂等键取订单号：重复取消返回既有订单快照，不产生二次副作用。
/**
 * @param ctx context.Context - 调用上下文
 * @param orderNo string - 订单号（必须指向既有的本实例订单）
 * @return PlanOrder - 取消后的订单快照（status=cancelled）
 * @example：
 * 	order, err := client.PlanOrderCancel(ctx, "PLO-2026-000001")
 */
func (this *Client) PlanOrderCancel(ctx context.Context, orderNo string) (PlanOrder, error) {

	orderNo = strings.TrimSpace(orderNo)
	if orderNo == "" {
		return PlanOrder{}, errors.New("plan: 订单号不能为空")
	}
	body, err := json.Marshal(map[string]any{"orderNo": orderNo})
	if err != nil {
		return PlanOrder{}, err
	}
	data, err := this.planCall(ctx, http.MethodPost, "/api/v1/plan-orders/cancel", body, orderNo)
	if err != nil {
		return PlanOrder{}, err
	}
	var order PlanOrder
	if err = json.Unmarshal(data, &order); err != nil {
		return PlanOrder{}, fmt.Errorf("plan: cancel 响应解析失败：%w", err)
	}
	return order, nil
}

// PlanOrderRowsResult - 订单分页回执
type PlanOrderRowsResult struct {
	// Records - 本页订单（createAt 倒序）
	Records []PlanOrder
	// Count - 本实例订单总数
	Count int64
	// Page - 当前页码（回显）
	Page int
}

// planOrderRowsData - 订单分页响应 data
type planOrderRowsData struct {
	Records []PlanOrder `json:"records"`
	Count   int64       `json:"count"`
	Page    int         `json:"page"`
}

// PlanOrderRows - 本实例订单分页（只读，不带幂等键；createAt 倒序，每页条数取服务端默认）。
/**
 * @param ctx context.Context - 调用上下文
 * @param page int - 页码（1 起）
 * @return PlanOrderRowsResult - 订单页 + 总数
 * @example：
 * 	rows, err := client.PlanOrderRows(ctx, 1)
 */
func (this *Client) PlanOrderRows(ctx context.Context, page int) (PlanOrderRowsResult, error) {

	if page < 1 {
		return PlanOrderRowsResult{}, errors.New("plan: 页码必须大于 0")
	}
	data, err := this.planCall(ctx, http.MethodGet, "/api/v1/plan-orders/rows?page="+strconv.Itoa(page), nil, "")
	if err != nil {
		return PlanOrderRowsResult{}, err
	}
	var payload planOrderRowsData
	if err = json.Unmarshal(data, &payload); err != nil {
		return PlanOrderRowsResult{}, fmt.Errorf("plan: rows 响应解析失败：%w", err)
	}
	return PlanOrderRowsResult{Records: payload.Records, Count: payload.Count, Page: payload.Page}, nil
}

// planCall - 套餐运行面统一调用出口：未激活闸门 → doRequest（withSign=true + 幂等键注入 context）
// → 信封解析（core.ParseEnvelope，成功返回 data 原文，业务失败返回 *apis.Error）。
// requestId 为空串表示本次调用不带幂等键（只读调用，如 catalog/query/rows）。
func (this *Client) planCall(ctx context.Context, method, path string, body []byte, requestId string) (json.RawMessage, error) {

	this.mu.RLock()
	token := this.state.ActivationToken
	status := this.state.Status
	this.mu.RUnlock()
	if token == "" || (!LicenceProtocol.PassThrough(status) && status != LicenceProtocol.StatusExpired) {
		return nil, ErrPlanNotActivated
	}
	_, raw, err := this.doRequest(withApisRequestID(ctx, requestId), method, path, body, true)
	if err != nil {
		return nil, err
	}
	return core.ParseEnvelope(raw)
}
