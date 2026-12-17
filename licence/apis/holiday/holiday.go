// Package holiday - API 商城「法定节假日查询」能力子包（线网能力编码 cn-holiday）。
//
// 能力子包约定：每个能力一个子包，包内暴露 Resource（挂载在 apis.Client 的
// Holiday 字段上）与能力专属类型（本包为 CheckResult / YearResult / Period）；共享件
// （Doer/Error/Receipt/信封解析/幂等键）一律来自 apis/core，不 import apis 根包（根包反向
// import 子包做挂载，import 即成环）。新增能力的落点见 licen-hub docs/plan/apis/08 能力接入指南。
package holiday

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"

	"github.com/inis-io/aide/licence/apis/core"
)

const (
	// checkPath - 单日判定路径（protocol-matrix.yaml 的 Holiday.Check 行；HTTP ↔ gRPC HolidayCheck 一一对应）。
	// typed 方法内部不做额外逻辑：能力/动作/计量数由服务端固定（cn-holiday/check，每次计 1）。
	checkPath = "/api/v1/apis/cn-holiday/check"
	// yearPath - 整年安排路径（protocol-matrix.yaml 的 Holiday.Year 行；HTTP ↔ gRPC HolidayYear 一一对应）。
	// typed 方法内部不做额外逻辑：能力/动作/计量数由服务端固定（cn-holiday/year，每次计 1）。
	yearPath = "/api/v1/apis/cn-holiday/year"
)

// CheckResult - 单日判定结果：字段与 proto apis.v1.HolidayCheckResult 及 licen-hub holiday
// Provider 出参逐字对齐（HTTP data.result / gRPC HolidayCheckResponse.result 同形）。
type CheckResult struct {
	// Date - 查询日期（YYYY-MM-DD）
	Date string `json:"date"`
	// Year - 所属年份
	Year int `json:"year"`
	// Weekday - 星期（0=周日 … 6=周六）
	Weekday int `json:"weekday"`
	// IsHoliday - 是否法定节假日放假日（含与周末连休的放假区间）
	IsHoliday bool `json:"isHoliday"`
	// IsWorkday - 是否工作日（调休上班日与未调休的周一至周五为 true）
	IsWorkday bool `json:"isWorkday"`
	// Name - 节日名称（普通日期为空；调休上班日填对应节日名）
	Name string `json:"name"`
	// CacheHit - 是否命中年份索引缓存（计费折扣依据，与 Receipt.CacheHit 一致）
	CacheHit bool `json:"cacheHit"`
}

// Period - 一个放假/调休区间（含首尾自然日数）。
type Period struct {
	// Name - 节日名称
	Name string `json:"name"`
	// StartDate - 开始日期（YYYY-MM-DD）
	StartDate string `json:"startDate"`
	// EndDate - 结束日期（YYYY-MM-DD）
	EndDate string `json:"endDate"`
	// Days - 含首尾的自然日数
	Days int `json:"days"`
}

// YearResult - 整年安排：字段与 proto apis.v1.HolidayYearResult 及 licen-hub holiday
// Provider 出参逐字对齐（HTTP data.result / gRPC HolidayYearResponse.result 同形）。
type YearResult struct {
	// Year - 查询年份
	Year int `json:"year"`
	// Holidays - 放假区间（按开始日期升序）
	Holidays []Period `json:"holidays"`
	// Workdays - 调休上班日（通常为单日）
	Workdays []Period `json:"workdays"`
	// CacheHit - 是否命中年份索引缓存（计费折扣依据，与 Receipt.CacheHit 一致）
	CacheHit bool `json:"cacheHit"`
}

// checkBody - Check 请求体（能力/动作/计量数不进请求体）
type checkBody struct {
	Date string `json:"date"`
}

// yearBody - Year 请求体（能力/动作/计量数不进请求体）
type yearBody struct {
	Year int `json:"year"`
}

// Resource - 法定节假日查询能力资源（由 apis 根包 Client 挂载为 lic.Apis.Holiday）。
type Resource struct {
	// doer - 宿主注入的已认证调用能力
	doer core.Doer
}

// New - 创建法定节假日查询能力资源（仅装配宿主调用能力，不发起网络请求）
func New(doer core.Doer) *Resource {
	return &Resource{doer: doer}
}

// Check - 法定节假日单日判定（每次计 1；按年份索引缓存命中按产品折扣计费）。
// 未收录年份由服务端自动联网 AI 补齐后返回；补齐失败返回 *apis.Error（NOT_FOUND，不计量不收费）。
/**
 * @param ctx context.Context - 调用上下文
 * @param date string - 查询日期（YYYY-MM-DD）
 * @param requestId ...string - 可选调用级幂等键（缺省自动生成 req_ 前缀键；重试必须复用同一值）
 * @return CheckResult - 单日判定结果（isHoliday / isWorkday / name / weekday 等）
 * @return core.Receipt - 计量回执
 * @return error - 业务拒绝为 *apis.Error（如 ErrorCodeInvalidArgument / ErrorCodeNotFound / ErrorCodeQuotaExceeded）
 * @example：
 * 	res, receipt, err := lic.Apis.Holiday.Check(ctx, "2027-01-01")
 * 	if err == nil {
 * 		fmt.Println(res.IsHoliday, res.Name, receipt.QuotaRemaining)
 * 	}
 */
func (this *Resource) Check(ctx context.Context, date string, requestId ...string) (CheckResult, core.Receipt, error) {

	body, err := json.Marshal(checkBody{Date: date})
	if err != nil {
		return CheckResult{}, core.Receipt{}, err
	}
	raw, err := this.doer.Do(ctx, http.MethodPost, checkPath, body, core.ResolveRequestID(requestId...))
	if err != nil {
		return CheckResult{}, core.Receipt{}, err
	}
	data, err := core.ParseEnvelope(raw)
	if err != nil {
		return CheckResult{}, core.Receipt{}, err
	}
	var payload struct {
		Result  CheckResult  `json:"result"`
		Receipt core.Receipt `json:"receipt"`
	}
	if err = json.Unmarshal(data, &payload); err != nil {
		return CheckResult{}, core.Receipt{}, fmt.Errorf("apis: 法定节假日单日判定响应解析失败：%w", err)
	}
	return payload.Result, payload.Receipt, nil
}

// Year - 法定节假日整年安排（每次计 1；按年份索引缓存命中按产品折扣计费）。
// 未收录年份由服务端自动联网 AI 补齐后返回；补齐失败返回 *apis.Error（NOT_FOUND，不计量不收费）。
/**
 * @param ctx context.Context - 调用上下文
 * @param year int - 查询年份（2000 ~ 2100）
 * @param requestId ...string - 可选调用级幂等键（缺省自动生成 req_ 前缀键；重试必须复用同一值）
 * @return YearResult - 整年安排（holidays 放假区间 + workdays 调休上班日）
 * @return core.Receipt - 计量回执
 * @return error - 业务拒绝为 *apis.Error（如 ErrorCodeInvalidArgument / ErrorCodeNotFound / ErrorCodeQuotaExceeded）
 * @example：
 * 	res, receipt, err := lic.Apis.Holiday.Year(ctx, 2027)
 * 	if err == nil {
 * 		fmt.Println(len(res.Holidays), len(res.Workdays), receipt.QuotaRemaining)
 * 	}
 */
func (this *Resource) Year(ctx context.Context, year int, requestId ...string) (YearResult, core.Receipt, error) {

	body, err := json.Marshal(yearBody{Year: year})
	if err != nil {
		return YearResult{}, core.Receipt{}, err
	}
	raw, err := this.doer.Do(ctx, http.MethodPost, yearPath, body, core.ResolveRequestID(requestId...))
	if err != nil {
		return YearResult{}, core.Receipt{}, err
	}
	data, err := core.ParseEnvelope(raw)
	if err != nil {
		return YearResult{}, core.Receipt{}, err
	}
	var payload struct {
		Result  YearResult   `json:"result"`
		Receipt core.Receipt `json:"receipt"`
	}
	if err = json.Unmarshal(data, &payload); err != nil {
		return YearResult{}, core.Receipt{}, fmt.Errorf("apis: 法定节假日整年安排响应解析失败：%w", err)
	}
	return payload.Result, payload.Receipt, nil
}
