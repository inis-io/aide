package apis

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
)

// productsPath - API 产品目录与定价查询路径（protocol-matrix.yaml 的 Products 行；只读，HTTP ↔ gRPC Products 一一对应）
const productsPath = "/api/v1/apis/products"

// ProductPricing - 单个 API 产品的定价信息（平台 apis_products 定价字段的白名单投影）。
// 单位口径与平台钱包模型一致：MeteredPrice 为万分/计量单位（1 元 = 10000）；
// PointsPrice 为万分之一积分/计量单位（1 积分 = 10000，100 积分 = 1 元），
// 仅 PointsDeduct 且 MeteredPrice > 0 时非 0。
type ProductPricing struct {
	// ProductId - 产品 ID
	ProductId int64 `json:"productId"`
	// ProductNo - 产品编号（APD-年-%06d）
	ProductNo string `json:"productNo"`
	// Capability - 能力编码（如 ip-locate / oauth-login）
	Capability string `json:"capability"`
	// Name - 产品名称
	Name string `json:"name"`
	// Status - 产品状态：draft / on_sale / off_sale / archived
	Status string `json:"status"`
	// MeterUnit - 计量单位：call / token
	MeterUnit string `json:"meterUnit"`
	// MeteredPrice - 按量兜底单价（万分/计量单位，0 = 不提供按量计费）
	MeteredPrice int64 `json:"meteredPrice"`
	// PointsDeduct - 是否允许积分抵扣（100 积分 = 1 元，优先扣积分，不足回落余额）
	PointsDeduct bool `json:"pointsDeduct"`
	// PointsPrice - 按量积分单价（万分之一积分/计量单位；仅 PointsDeduct 且 MeteredPrice > 0 时非 0）
	PointsPrice int64 `json:"pointsPrice"`
	// FreeDailyQuota - 每日免费额度（计量单位，0 = 无）
	FreeDailyQuota int64 `json:"freeDailyQuota"`
	// FreeMonthlyQuota - 每月免费额度（计量单位，0 = 无）
	FreeMonthlyQuota int64 `json:"freeMonthlyQuota"`
	// TrialQuota - 一次性体验额度（计量单位，0 = 无）
	TrialQuota int64 `json:"trialQuota"`
	// CacheDiscount - 缓存命中折扣率（百分比，100 = 无折扣，0 = 缓存命中免费）
	CacheDiscount int `json:"cacheDiscount"`
}

// ProductsResult - API 产品目录与定价列表（全部产品，按平台 sort、id 升序）。
type ProductsResult struct {
	// Products - 产品定价列表（无产品时为空数组）
	Products []ProductPricing `json:"products"`
}

// Products - API 产品目录与定价自助查询（只读：不占闸门、不计量、不收费，故无计量回执；
// 身份由许可证或 sk-key 凭证推导，任何有效凭据都可读取平台全部 API 产品定价）。
/**
 * @param ctx context.Context - 调用上下文
 * @return ProductsResult - 全部 API 产品及其定价字段
 * @return error - 业务拒绝为 *apis.Error，传输/网络错误原样返回
 * @example：
 * 	res, err := lic.Apis.Products(ctx)
 * 	for _, item := range res.Products {
 * 		fmt.Println(item.Capability, item.MeteredPrice, item.PointsDeduct, item.PointsPrice)
 * 	}
 */
func (this *Client) Products(ctx context.Context) (ProductsResult, error) {

	// 只读调用：不下发调用级幂等键（requestId 传空）
	data, err := this.do(ctx, http.MethodGet, productsPath, nil, "")
	if err != nil {
		return ProductsResult{}, err
	}
	var result ProductsResult
	if err = json.Unmarshal(data, &result); err != nil {
		return ProductsResult{}, fmt.Errorf("apis: API 产品目录响应解析失败：%w", err)
	}
	if result.Products == nil {
		result.Products = []ProductPricing{}
	}
	return result, nil
}
