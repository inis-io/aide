package apis

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
)

// billsPath / billTakePath - 账单自助查询路径（protocol-matrix.yaml 的 Bills / BillTake 行；
// 只读，HTTP ↔ gRPC Bills / BillTake 一一对应）
const (
	billsPath    = "/api/v1/apis/bills"
	billTakePath = "/api/v1/apis/bills/take"
)

// BillsQuery - 账单分页查询入参：proto BillsRequest 的客户端可用子集
// （身份由许可证凭证推导，只能查自己，客户端不可指定归属）。全零值 = 服务端默认
// （page 1 / limit 10 / 不限条件）。
type BillsQuery struct {
	// Page - 页码（从 1 起；0 = 服务端默认 1）
	Page int
	// Limit - 每页条数（0 = 服务端默认 10；上限 1000）
	Limit int
	// Order - 排序（空 = 服务端默认 id desc；白名单裁决）
	Order string
	// BillType - 账单类型筛选：subscription / metered（空 = 不限）
	BillType string
	// Status - 状态筛选：settled / pending / overdue（空 = 不限）
	Status string
	// No - 账单编号精确筛选（空 = 不限）
	No string
	// CreateAt - 出账时间区间 [起, 止]（毫秒戳；0 或省略 = 不限，最多 2 个元素）
	CreateAt []int64
}

// Bill - 账单行：字段与 proto apis.v1.Bill 及平台 ApisBill 的 JSON 一一对应。
type Bill struct {
	// Id - 账单主键
	Id int64 `json:"id"`
	// BillNo - 账单编号（BILL-{年}-%06d）
	BillNo string `json:"billNo"`
	// UserId - 归属用户（运行面恒为凭证推导的本人）
	UserId int64 `json:"userId"`
	// BillType - 账单类型：subscription 订阅周期账单 / metered 按量结算账单
	BillType string `json:"billType"`
	// PeriodStart - 账期开始（毫秒戳）
	PeriodStart int64 `json:"periodStart"`
	// PeriodEnd - 账期结束（毫秒戳）
	PeriodEnd int64 `json:"periodEnd"`
	// SubId - 关联订阅 ID（按量月账单为 0）
	SubId int64 `json:"subId"`
	// OrderNo - 关联订单号（按量月账单为空）
	OrderNo string `json:"orderNo"`
	// TotalQuantity - 账期总调用量
	TotalQuantity int64 `json:"totalQuantity"`
	// TotalAmount - 账期总金额（万分）
	TotalAmount int64 `json:"totalAmount"`
	// Detail - 明细快照（JSON 原文，生成后不可变；解析用 Details()）
	Detail string `json:"detail"`
	// Status - 状态：settled 已结清 / pending 待支付 / overdue 逾期未付
	Status string `json:"status"`
	// CreateAt - 出账时间（毫秒戳）
	CreateAt int64 `json:"createAt"`
}

// BillDetailRow - 账单明细行（Detail 快照 JSON 数组元素，键名为平台落库原文）。
type BillDetailRow struct {
	// Capability - 能力编码
	Capability string `json:"capability"`
	// ChargeMode - 计费模式：free_quota / trial / subscription_quota / metered_balance
	ChargeMode string `json:"charge_mode"`
	// CacheHit - 是否命中平台缓存（折扣用量与正价分开列示）
	CacheHit bool `json:"cache_hit"`
	// Quantity - 该分组计量数
	Quantity int64 `json:"quantity"`
	// UnitPrice - 单价（万分/计量单位；额度内行无按次单价记 0，按量月账单以日聚合金额为准记 0）
	UnitPrice int64 `json:"unit_price"`
	// Amount - 该分组入账金额（万分；免费、体验与订阅额度内为 0）
	Amount int64 `json:"amount"`
}

// Details - 解析账单明细快照（账单只追加不可变，正常不会解析失败）。
/**
 * @return []BillDetailRow - 明细行（无明细时为空）
 * @return error - 快照 JSON 非法时返回解析错误
 */
func (this Bill) Details() ([]BillDetailRow, error) {

	if this.Detail == "" || this.Detail == "null" {
		return []BillDetailRow{}, nil
	}
	var rows []BillDetailRow
	if err := json.Unmarshal([]byte(this.Detail), &rows); err != nil {
		return nil, fmt.Errorf("apis: 账单明细快照解析失败：%w", err)
	}
	return rows, nil
}

// BillsPage - 账单分页结果（信封 data.{records,count,page}）
type BillsPage struct {
	// Records - 账单行（无命中时为空）
	Records []Bill `json:"records"`
	// Count - 满足条件的总条数
	Count int64 `json:"count"`
	// Page - 服务端归一后的实际页码
	Page int `json:"page"`
}

// Bills - 账单分页自助查询（只读：不占闸门、不计量、不收费，故无计量回执；
// 身份由许可证凭证推导，只能查自己）。
/**
 * @param ctx context.Context - 调用上下文
 * @param query BillsQuery - 分页与筛选条件
 * @return BillsPage - 账单行 + 总条数 + 服务端归一的页码
 * @return error - 业务拒绝为 *apis.Error，传输/网络错误原样返回
 * @example：
 * 	page, err := lic.Apis.Bills(ctx, apis.BillsQuery{BillType: "metered", Limit: 20})
 */
func (this *Client) Bills(ctx context.Context, query BillsQuery) (BillsPage, error) {

	path := billsPath
	if values := billsQuery(query); len(values) > 0 {
		path += "?" + values.Encode()
	}
	// 只读调用：不下发调用级幂等键（requestId 传空）
	data, err := this.do(ctx, http.MethodGet, path, nil, "")
	if err != nil {
		return BillsPage{}, err
	}
	var page BillsPage
	if err = json.Unmarshal(data, &page); err != nil {
		return BillsPage{}, fmt.Errorf("apis: 账单分页响应解析失败：%w", err)
	}
	return page, nil
}

// BillTake - 账单详情自助查询（只读；按 id 取本人账单，非本人统一模糊 NotFound——
// 服务端不区分「不存在」与「不是本人」，防账单编号爆破）。
/**
 * @param ctx context.Context - 调用上下文
 * @param id int64 - 账单 ID（>0）
 * @return Bill - 账单行（含明细快照原文）
 * @return error - 业务拒绝为 *apis.Error，传输/网络错误原样返回
 * @example：
 * 	bill, err := lic.Apis.BillTake(ctx, 21)
 * 	rows, err := bill.Details()
 */
func (this *Client) BillTake(ctx context.Context, id int64) (Bill, error) {

	// 只读调用：不下发调用级幂等键（requestId 传空）
	data, err := this.do(ctx, http.MethodGet, billTakePath+"?id="+strconv.FormatInt(id, 10), nil, "")
	if err != nil {
		return Bill{}, err
	}
	var bill Bill
	if err = json.Unmarshal(data, &bill); err != nil {
		return Bill{}, fmt.Errorf("apis: 账单详情响应解析失败：%w", err)
	}
	return bill, nil
}

// billsQuery - 查询参数序列化：标量非零/非空才下发（与 usageQuery 同口径）；
// 数组按平台约定序列化为 createAt[]=v 重复键。
func billsQuery(query BillsQuery) url.Values {

	values := url.Values{}
	if query.Page > 0 {
		values.Set("page", strconv.Itoa(query.Page))
	}
	if query.Limit > 0 {
		values.Set("limit", strconv.Itoa(query.Limit))
	}
	if query.Order != "" {
		values.Set("order", query.Order)
	}
	if query.BillType != "" {
		values.Set("billType", query.BillType)
	}
	if query.Status != "" {
		values.Set("status", query.Status)
	}
	if query.No != "" {
		values.Set("no", query.No)
	}
	for _, at := range query.CreateAt {
		values.Add("createAt[]", strconv.FormatInt(at, 10))
	}
	return values
}
