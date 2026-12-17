// Package lunar - API 商城「农历与节气」能力子包（线网能力编码 cn-lunar）。
//
// 能力子包约定：每个能力一个子包，包内暴露 Resource（挂载在 apis.Client 的 Lunar 字段上）
// 与能力专属类型；共享件（Doer/Error/Receipt/信封解析/幂等键）一律来自 apis/core。
//
// 三个动作（单计量，每次计 1）：
//   - Convert：公历日期 ↔ 农历日期互转（传 Date 为公历转农历；传 LunarYear/LunarMonth/LunarDay/IsLeapMonth 为农历转公历）；
//   - Day：公历日期详情（农历年月日、干支、生肖、当日节气、农历/公历节日）；
//   - Terms：查询某公历年的二十四节气日期列表（按 小寒 → 冬至 顺序）。
package lunar

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"

	"github.com/inis-io/aide/licence/apis/core"
)

const (
	// convertPath - 公农历互转路径（protocol-matrix.yaml 的 Lunar.Convert 行）。
	convertPath = "/api/v1/apis/cn-lunar/convert"
	// dayPath - 单日详情路径（protocol-matrix.yaml 的 Lunar.Day 行）。
	dayPath = "/api/v1/apis/cn-lunar/day"
	// termsPath - 二十四节气路径（protocol-matrix.yaml 的 Lunar.Terms 行）。
	termsPath = "/api/v1/apis/cn-lunar/terms"
)

// SolarInfo - 公历日期信息。
type SolarInfo struct {
	// Date - 公历日期（YYYY-MM-DD）
	Date string `json:"date"`
	// Year - 公历年
	Year int `json:"year"`
	// Month - 公历月（1~12）
	Month int `json:"month"`
	// Day - 公历日（1~31）
	Day int `json:"day"`
	// Weekday - 星期（0=周日 … 6=周六）
	Weekday int `json:"weekday"`
	// WeekdayName - 星期名称（周日/周一/…）
	WeekdayName string `json:"weekdayName"`
}

// LunarInfo - 农历日期信息。
type LunarInfo struct {
	// Year - 农历年
	Year int `json:"year"`
	// Month - 农历月（1~12，闰月以 IsLeapMonth 标记）
	Month int `json:"month"`
	// Day - 农历日（1~30）
	Day int `json:"day"`
	// MonthName - 农历月名（正月/二月/…/闰X月）
	MonthName string `json:"monthName"`
	// DayName - 农历日名（初一/初二/…/三十）
	DayName string `json:"dayName"`
	// IsLeapMonth - 是否闰月
	IsLeapMonth bool `json:"isLeapMonth"`
	// YearGanZhi - 农历年干支（如 丙午）
	YearGanZhi string `json:"yearGanZhi"`
	// Zodiac - 生肖（鼠/牛/虎/…）
	Zodiac string `json:"zodiac"`
	// DayGanZhi - 日干支
	DayGanZhi string `json:"dayGanZhi"`
}

// ConvertInput - 公农历互转入参：传 Date 走公历转农历；Date 为空时按农历字段转公历。
type ConvertInput struct {
	// Date - 公历日期（YYYY-MM-DD；非空时优先走公历转农历）
	Date string `json:"date,omitempty"`
	// LunarYear - 农历年（公历转农历时忽略）
	LunarYear int `json:"lunarYear,omitempty"`
	// LunarMonth - 农历月（1~12）
	LunarMonth int `json:"lunarMonth,omitempty"`
	// LunarDay - 农历日（1~30）
	LunarDay int `json:"lunarDay,omitempty"`
	// IsLeapMonth - 是否闰月（农历转公历）
	IsLeapMonth bool `json:"isLeapMonth,omitempty"`
}

// ConvertResult - 公农历互转结果。
type ConvertResult struct {
	// Solar - 公历日期信息
	Solar SolarInfo `json:"solar"`
	// Lunar - 农历日期信息
	Lunar LunarInfo `json:"lunar"`
	// SolarTerm - 当日节气名称（非节气日为空）
	SolarTerm string `json:"solarTerm,omitempty"`
}

// DayResult - 单日详情。
type DayResult struct {
	// Solar - 公历日期信息
	Solar SolarInfo `json:"solar"`
	// Lunar - 农历日期信息
	Lunar LunarInfo `json:"lunar"`
	// SolarTerm - 当日节气名称（非节气日为空）
	SolarTerm string `json:"solarTerm,omitempty"`
	// LunarFestivals - 农历节日列表
	LunarFestivals []string `json:"lunarFestivals,omitempty"`
	// SolarFestivals - 公历节日列表
	SolarFestivals []string `json:"solarFestivals,omitempty"`
}

// SolarTermInfo - 单个节气项。
type SolarTermInfo struct {
	// Name - 节气名称
	Name string `json:"name"`
	// Date - 公历日期（YYYY-MM-DD）
	Date string `json:"date"`
}

// TermsResult - 某年二十四节气。
type TermsResult struct {
	// Year - 公历年
	Year int `json:"year"`
	// Terms - 二十四节气列表（按 小寒 → 冬至 顺序）
	Terms []SolarTermInfo `json:"terms"`
}

type dayBody struct {
	Date string `json:"date"`
}

type termsBody struct {
	Year int `json:"year"`
}

// Resource - 农历与节气能力资源（由 apis 根包 Client 挂载为 lic.Apis.Lunar）。
type Resource struct {
	// doer - 宿主注入的已认证调用能力
	doer core.Doer
}

// New - 创建农历与节气能力资源（仅装配宿主调用能力，不发起网络请求）
func New(doer core.Doer) *Resource {
	return &Resource{doer: doer}
}

// Convert - 公历与农历日期互转（每次计 1）。传 input.Date 为公历转农历；否则传农历字段转公历。
/**
 * @param ctx context.Context - 调用上下文
 * @param input ConvertInput - 公历日期或农历年月日（含闰月标记），二选一
 * @param requestId ...string - 可选调用级幂等键
 * @return ConvertResult - solar 公历信息 + lunar 农历信息 + solarTerm 当日节气
 * @return core.Receipt - 计量回执
 * @return error - 业务拒绝为 *apis.Error（INVALID_ARGUMENT / QUOTA_EXCEEDED 等）
 * @example：
 * 	res, receipt, err := lic.Apis.Lunar.Convert(ctx, lunar.ConvertInput{Date: "2026-02-17"})
 * 	res, receipt, err = lic.Apis.Lunar.Convert(ctx, lunar.ConvertInput{LunarYear: 2025, LunarMonth: 6, LunarDay: 1, IsLeapMonth: true})
 */
func (this *Resource) Convert(ctx context.Context, input ConvertInput, requestId ...string) (ConvertResult, core.Receipt, error) {

	body, err := json.Marshal(input)
	if err != nil {
		return ConvertResult{}, core.Receipt{}, err
	}
	raw, err := this.doer.Do(ctx, http.MethodPost, convertPath, body, core.ResolveRequestID(requestId...))
	if err != nil {
		return ConvertResult{}, core.Receipt{}, err
	}
	data, err := core.ParseEnvelope(raw)
	if err != nil {
		return ConvertResult{}, core.Receipt{}, err
	}
	var payload struct {
		Result  ConvertResult `json:"result"`
		Receipt core.Receipt  `json:"receipt"`
	}
	if err = json.Unmarshal(data, &payload); err != nil {
		return ConvertResult{}, core.Receipt{}, fmt.Errorf("apis: 公农历互转响应解析失败：%w", err)
	}
	return payload.Result, payload.Receipt, nil
}

// Day - 查询公历日期的农历详情与节日（每次计 1）。
/**
 * @param ctx context.Context - 调用上下文
 * @param date string - 公历日期（YYYY-MM-DD，1900 ~ 2100）
 * @param requestId ...string - 可选调用级幂等键
 * @return DayResult - 公历/农历信息、当日节气与农历/公历节日列表
 * @return core.Receipt - 计量回执
 * @return error - 业务拒绝为 *apis.Error（INVALID_ARGUMENT / QUOTA_EXCEEDED 等）
 * @example：
 * 	res, receipt, err := lic.Apis.Lunar.Day(ctx, "2025-02-03")
 */
func (this *Resource) Day(ctx context.Context, date string, requestId ...string) (DayResult, core.Receipt, error) {

	body, err := json.Marshal(dayBody{Date: date})
	if err != nil {
		return DayResult{}, core.Receipt{}, err
	}
	raw, err := this.doer.Do(ctx, http.MethodPost, dayPath, body, core.ResolveRequestID(requestId...))
	if err != nil {
		return DayResult{}, core.Receipt{}, err
	}
	data, err := core.ParseEnvelope(raw)
	if err != nil {
		return DayResult{}, core.Receipt{}, err
	}
	var payload struct {
		Result  DayResult    `json:"result"`
		Receipt core.Receipt `json:"receipt"`
	}
	if err = json.Unmarshal(data, &payload); err != nil {
		return DayResult{}, core.Receipt{}, fmt.Errorf("apis: 农历单日详情响应解析失败：%w", err)
	}
	return payload.Result, payload.Receipt, nil
}

// Terms - 查询某公历年的二十四节气日期列表（每次计 1）。
/**
 * @param ctx context.Context - 调用上下文
 * @param year int - 公历年（1900 ~ 2100）
 * @param requestId ...string - 可选调用级幂等键
 * @return TermsResult - 年份与 24 个节气（小寒 → 冬至）
 * @return core.Receipt - 计量回执
 * @return error - 业务拒绝为 *apis.Error（INVALID_ARGUMENT / QUOTA_EXCEEDED 等）
 * @example：
 * 	res, receipt, err := lic.Apis.Lunar.Terms(ctx, 2025)
 */
func (this *Resource) Terms(ctx context.Context, year int, requestId ...string) (TermsResult, core.Receipt, error) {

	body, err := json.Marshal(termsBody{Year: year})
	if err != nil {
		return TermsResult{}, core.Receipt{}, err
	}
	raw, err := this.doer.Do(ctx, http.MethodPost, termsPath, body, core.ResolveRequestID(requestId...))
	if err != nil {
		return TermsResult{}, core.Receipt{}, err
	}
	data, err := core.ParseEnvelope(raw)
	if err != nil {
		return TermsResult{}, core.Receipt{}, err
	}
	var payload struct {
		Result  TermsResult  `json:"result"`
		Receipt core.Receipt `json:"receipt"`
	}
	if err = json.Unmarshal(data, &payload); err != nil {
		return TermsResult{}, core.Receipt{}, fmt.Errorf("apis: 二十四节气响应解析失败：%w", err)
	}
	return payload.Result, payload.Receipt, nil
}
