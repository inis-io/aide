// Package workday - API 商城「工作日计算」能力子包（线网能力编码 cn-workday）。
//
// 能力子包约定：每个能力一个子包，包内暴露 Resource（挂载在 apis.Client 的
// Workday 字段上）与能力专属类型；共享件（Doer/Error/Receipt/信封解析/幂等键）一律来自
// apis/core，不 import apis 根包（根包反向 import 子包做挂载，import 即成环）。
//
// 四个动作（单计量，每次计 1）：
//   - Check：判断指定日期是否工作日（调休上班日算工作日，法定放假日与普通周末算休息日）；
//   - Next：查询指定日期之后（或含当日）的下一个工作日；
//   - Add：从指定日期起向后（days>0）/向前（days<0）推算第 N 个工作日；
//   - Diff：统计两个日期之间（含首尾）的工作日与休息日天数。
//
// 节假日数据复用 cn-holiday 的年份索引与缺失年份自动补齐逻辑；缺失年份返回 *apis.Error
// （NOT_FOUND，不计量不收费）。本能力无平台缓存，CacheHit 恒 false。
package workday

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"

	"github.com/inis-io/aide/licence/apis/core"
)

const (
	// checkPath - 单日判定路径（protocol-matrix.yaml 的 Workday.Check 行）。
	checkPath = "/api/v1/apis/cn-workday/check"
	// nextPath - 下一个工作日路径（protocol-matrix.yaml 的 Workday.Next 行）。
	nextPath = "/api/v1/apis/cn-workday/next"
	// addPath - 工作日加减路径（protocol-matrix.yaml 的 Workday.Add 行）。
	addPath = "/api/v1/apis/cn-workday/add"
	// diffPath - 工作日区间统计路径（protocol-matrix.yaml 的 Workday.Diff 行）。
	diffPath = "/api/v1/apis/cn-workday/diff"
)

// CheckResult - 单日工作日判定结果（字段与 HTTP data.result / proto WorkdayCheckResult 一致）。
type CheckResult struct {
	// Date - 查询日期（YYYY-MM-DD）
	Date string `json:"date"`
	// Year - 所属年份
	Year int `json:"year"`
	// Weekday - 星期（0=周日 … 6=周六）
	Weekday int `json:"weekday"`
	// IsWorkday - 是否工作日（调休上班日与未调休的周一至周五为 true）
	IsWorkday bool `json:"isWorkday"`
	// IsHoliday - 是否法定节假日放假日（含与周末连休的放假区间）
	IsHoliday bool `json:"isHoliday"`
	// IsWeekend - 是否周六/周日（调休上班日仍为 true）
	IsWeekend bool `json:"isWeekend"`
	// Name - 节日名称（普通日期为空；调休上班日填对应节日名）
	Name string `json:"name"`
}

// NextResult - 下一个工作日查询结果。
type NextResult struct {
	// Date - 起始日期（YYYY-MM-DD）
	Date string `json:"date"`
	// ResultDate - 下一个工作日（YYYY-MM-DD）
	ResultDate string `json:"resultDate"`
}

// AddResult - 工作日加减结果。
type AddResult struct {
	// Date - 起始日期（YYYY-MM-DD）
	Date string `json:"date"`
	// Days - 工作日偏移（正数向后、负数向前）
	Days int `json:"days"`
	// ResultDate - 推算结果日期（YYYY-MM-DD）
	ResultDate string `json:"resultDate"`
}

// DiffResult - 工作日区间统计结果（含首尾两天）。
type DiffResult struct {
	// StartDate - 开始日期（YYYY-MM-DD）
	StartDate string `json:"startDate"`
	// EndDate - 结束日期（YYYY-MM-DD）
	EndDate string `json:"endDate"`
	// Days - 区间自然日总数（含首尾）
	Days int `json:"days"`
	// Workdays - 区间工作日数（含调休上班日）
	Workdays int `json:"workdays"`
	// RestDays - 区间休息日数
	RestDays int `json:"restDays"`
}

type checkBody struct {
	Date string `json:"date"`
}

type nextBody struct {
	Date        string `json:"date"`
	IncludeSelf bool   `json:"includeSelf"`
}

type addBody struct {
	Date string `json:"date"`
	Days int    `json:"days"`
}

type diffBody struct {
	StartDate string `json:"startDate"`
	EndDate   string `json:"endDate"`
}

// Resource - 工作日计算能力资源（由 apis 根包 Client 挂载为 lic.Apis.Workday）。
type Resource struct {
	// doer - 宿主注入的已认证调用能力
	doer core.Doer
}

// New - 创建工作日计算能力资源（仅装配宿主调用能力，不发起网络请求）
func New(doer core.Doer) *Resource {
	return &Resource{doer: doer}
}

// Check - 判断指定日期是否工作日（每次计 1）。
/**
 * @param ctx context.Context - 调用上下文
 * @param date string - 查询日期（YYYY-MM-DD，2000 ~ 2100）
 * @param requestId ...string - 可选调用级幂等键（缺省自动生成 req_ 前缀键；重试必须复用同一值）
 * @return CheckResult - 单日判定结果（isWorkday / isHoliday / isWeekend / name 等）
 * @return core.Receipt - 计量回执
 * @return error - 业务拒绝为 *apis.Error（INVALID_ARGUMENT / NOT_FOUND / QUOTA_EXCEEDED 等）
 * @example：
 * 	res, receipt, err := lic.Apis.Workday.Check(ctx, "2027-01-01")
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
		return CheckResult{}, core.Receipt{}, fmt.Errorf("apis: 工作日单日判定响应解析失败：%w", err)
	}
	return payload.Result, payload.Receipt, nil
}

// Next - 查询下一个工作日（每次计 1）。
/**
 * @param ctx context.Context - 调用上下文
 * @param date string - 起始日期（YYYY-MM-DD）
 * @param includeSelf bool - true = 当日为工作日时返回当日；false = 从次日开始查找
 * @param requestId ...string - 可选调用级幂等键
 * @return NextResult - date 起始日期 + resultDate 下一个工作日
 * @return core.Receipt - 计量回执
 * @return error - 业务拒绝为 *apis.Error
 * @example：
 * 	res, receipt, err := lic.Apis.Workday.Next(ctx, "2027-01-01", false)
 */
func (this *Resource) Next(ctx context.Context, date string, includeSelf bool, requestId ...string) (NextResult, core.Receipt, error) {

	body, err := json.Marshal(nextBody{Date: date, IncludeSelf: includeSelf})
	if err != nil {
		return NextResult{}, core.Receipt{}, err
	}
	raw, err := this.doer.Do(ctx, http.MethodPost, nextPath, body, core.ResolveRequestID(requestId...))
	if err != nil {
		return NextResult{}, core.Receipt{}, err
	}
	data, err := core.ParseEnvelope(raw)
	if err != nil {
		return NextResult{}, core.Receipt{}, err
	}
	var payload struct {
		Result  NextResult   `json:"result"`
		Receipt core.Receipt `json:"receipt"`
	}
	if err = json.Unmarshal(data, &payload); err != nil {
		return NextResult{}, core.Receipt{}, fmt.Errorf("apis: 下一个工作日响应解析失败：%w", err)
	}
	return payload.Result, payload.Receipt, nil
}

// Add - 工作日加减推算（每次计 1）。days 正数向后、负数向前，范围 -3660 ~ 3660。
/**
 * @param ctx context.Context - 调用上下文
 * @param date string - 起始日期（YYYY-MM-DD）
 * @param days int - 工作日偏移（正数向后、负数向前）
 * @param requestId ...string - 可选调用级幂等键
 * @return AddResult - 起始日期 / 偏移天数 / 推算结果日期
 * @return core.Receipt - 计量回执
 * @return error - 业务拒绝为 *apis.Error
 * @example：
 * 	res, receipt, err := lic.Apis.Workday.Add(ctx, "2027-01-01", 5)
 */
func (this *Resource) Add(ctx context.Context, date string, days int, requestId ...string) (AddResult, core.Receipt, error) {

	body, err := json.Marshal(addBody{Date: date, Days: days})
	if err != nil {
		return AddResult{}, core.Receipt{}, err
	}
	raw, err := this.doer.Do(ctx, http.MethodPost, addPath, body, core.ResolveRequestID(requestId...))
	if err != nil {
		return AddResult{}, core.Receipt{}, err
	}
	data, err := core.ParseEnvelope(raw)
	if err != nil {
		return AddResult{}, core.Receipt{}, err
	}
	var payload struct {
		Result  AddResult    `json:"result"`
		Receipt core.Receipt `json:"receipt"`
	}
	if err = json.Unmarshal(data, &payload); err != nil {
		return AddResult{}, core.Receipt{}, fmt.Errorf("apis: 工作日加减响应解析失败：%w", err)
	}
	return payload.Result, payload.Receipt, nil
}

// Diff - 统计两个日期之间（含首尾）的工作日与休息日天数（每次计 1）。
/**
 * @param ctx context.Context - 调用上下文
 * @param startDate string - 开始日期（YYYY-MM-DD）
 * @param endDate string - 结束日期（YYYY-MM-DD，须不早于 startDate，跨度 ≤ 3660 天）
 * @param requestId ...string - 可选调用级幂等键
 * @return DiffResult - 自然日数 / 工作日数 / 休息日数
 * @return core.Receipt - 计量回执
 * @return error - 业务拒绝为 *apis.Error
 * @example：
 * 	res, receipt, err := lic.Apis.Workday.Diff(ctx, "2027-01-01", "2027-01-31")
 */
func (this *Resource) Diff(ctx context.Context, startDate, endDate string, requestId ...string) (DiffResult, core.Receipt, error) {

	body, err := json.Marshal(diffBody{StartDate: startDate, EndDate: endDate})
	if err != nil {
		return DiffResult{}, core.Receipt{}, err
	}
	raw, err := this.doer.Do(ctx, http.MethodPost, diffPath, body, core.ResolveRequestID(requestId...))
	if err != nil {
		return DiffResult{}, core.Receipt{}, err
	}
	data, err := core.ParseEnvelope(raw)
	if err != nil {
		return DiffResult{}, core.Receipt{}, err
	}
	var payload struct {
		Result  DiffResult   `json:"result"`
		Receipt core.Receipt `json:"receipt"`
	}
	if err = json.Unmarshal(data, &payload); err != nil {
		return DiffResult{}, core.Receipt{}, fmt.Errorf("apis: 工作日区间统计响应解析失败：%w", err)
	}
	return payload.Result, payload.Receipt, nil
}
