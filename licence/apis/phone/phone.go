// Package phone - API 商城「手机号归属地」能力子包（线网能力编码 phone-locate）。
//
// 能力子包约定：每个能力一个子包，包内暴露 Resource（挂载在 apis.Client 的 Phone 字段上）
// 与能力专属类型；共享件（Doer/Error/Receipt/信封解析/幂等键）一律来自 apis/core。
//
// 单动作（单计量，每次计 1）：
//   - Lookup：查询 7 位号段或 11 位中国大陆手机号的归属省份、城市、邮编、区号与运营商；
//     支持 +86/86 前缀与空格、连字符；响应仅返回脱敏号码。
package phone

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"

	"github.com/inis-io/aide/licence/apis/core"
)

// lookupPath - 手机号归属地查询路径（protocol-matrix.yaml 的 Phone.Lookup 行）。
const lookupPath = "/api/v1/apis/phone-locate/lookup"

// LookupResult - 手机号归属地查询结果（仅返回脱敏号码）。
type LookupResult struct {
	// PhoneMasked - 脱敏后的查询号码（11 位保留前 3 后 4；7 位仅保留前 3）
	PhoneMasked string `json:"phoneMasked"`
	// Prefix - 命中查询的 7 位号段
	Prefix string `json:"prefix"`
	// Province - 归属省份
	Province string `json:"province"`
	// City - 归属城市
	City string `json:"city"`
	// ZipCode - 归属地邮政编码
	ZipCode string `json:"zipCode"`
	// AreaCode - 归属地区号
	AreaCode string `json:"areaCode"`
	// Carrier - 运营商名称（含虚拟运营商与中国广电）
	Carrier string `json:"carrier"`
	// CarrierCode - 运营商编码（1 移动 / 2 联通 / 3 电信 / 4~6 虚拟运营商 / 7 广电 / 0 未知）
	CarrierCode int `json:"carrierCode"`
}

type lookupBody struct {
	Phone string `json:"phone"`
}

// Resource - 手机号归属地能力资源（由 apis 根包 Client 挂载为 lic.Apis.Phone）。
type Resource struct {
	// doer - 宿主注入的已认证调用能力
	doer core.Doer
}

// New - 创建手机号归属地能力资源（仅装配宿主调用能力，不发起网络请求）
func New(doer core.Doer) *Resource {
	return &Resource{doer: doer}
}

// Lookup - 查询手机号归属地与运营商（每次计 1）。
/**
 * @param ctx context.Context - 调用上下文
 * @param phone string - 7 位号段或 11 位中国大陆手机号（可带 +86/86/0086 前缀与空格、连字符）
 * @param requestId ...string - 可选调用级幂等键
 * @return LookupResult - 脱敏号码 / 号段 / 省市 / 邮编 / 区号 / 运营商
 * @return core.Receipt - 计量回执
 * @return error - 业务拒绝为 *apis.Error（INVALID_ARGUMENT / NOT_FOUND / QUOTA_EXCEEDED 等）
 * @example：
 * 	res, receipt, err := lic.Apis.Phone.Lookup(ctx, "13800138000")
 */
func (this *Resource) Lookup(ctx context.Context, phone string, requestId ...string) (LookupResult, core.Receipt, error) {

	body, err := json.Marshal(lookupBody{Phone: phone})
	if err != nil {
		return LookupResult{}, core.Receipt{}, err
	}
	raw, err := this.doer.Do(ctx, http.MethodPost, lookupPath, body, core.ResolveRequestID(requestId...))
	if err != nil {
		return LookupResult{}, core.Receipt{}, err
	}
	data, err := core.ParseEnvelope(raw)
	if err != nil {
		return LookupResult{}, core.Receipt{}, err
	}
	var payload struct {
		Result  LookupResult `json:"result"`
		Receipt core.Receipt `json:"receipt"`
	}
	if err = json.Unmarshal(data, &payload); err != nil {
		return LookupResult{}, core.Receipt{}, fmt.Errorf("apis: 手机号归属地响应解析失败：%w", err)
	}
	return payload.Result, payload.Receipt, nil
}
