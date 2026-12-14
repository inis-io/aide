// Package signin - API 商城「每日签到」账号维自助能力子包。
//
// 能力子包约定：每个能力一个子包，包内暴露 Resource（挂载在 apis.Client 的
// 同名字段上）与能力专属类型（本包为 Status / CheckInResult）；共享件（Doer/Error/
// 信封解析）一律来自 apis/core，不 import apis 根包（根包反向 import 子包做挂载，
// import 即成环）。新增能力的落点见 licen-hub docs/plan/apis/08 能力接入指南。
//
// 本能力属「账号维自助端点」新形态：不计量、不计费、无 Receipt，成功响应直出 data
// 本体（Status/CheckInResult 与 HTTP 响应逐字对齐），与 08 指南的「typed 响应固定
// {Result, Receipt}」形成显式例外（服务端在 04 运行面登记例外）。
package signin

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"

	"github.com/inis-io/aide/licence/apis/core"
)

// statusPath - 每日签到状态查询路径（protocol-matrix.yaml 的 SignInStatus 行；只读，HTTP ↔ gRPC 一一对应）。
const statusPath = "/api/v1/apis/signin/status"

// checkInPath - 每日签到路径（protocol-matrix.yaml 的 SignInCheckIn 行；账号维自助写，
// 服务端按自然日强制幂等，SDK 不下发调用级幂等键）。
const checkInPath = "/api/v1/apis/signin/check-in"

// Status - 签到状态（信封 data 本体；只读查询无计量回执，返回形态为 (Status, error)）。
// 积分口径与平台钱包模型一致：全部为万分之一积分（1 积分 = 10000，保留 4 位小数）。
// 周期口径为自然周（周一~周日，Asia/Shanghai）：周一 00:00 重置，周日签到且本周
// 全勤（Streak=7）追加周期加成。
type Status struct {
	// Enabled - 平台签到总开关
	Enabled bool `json:"enabled"`
	// TodaySigned - 今日是否已签到
	TodaySigned bool `json:"todaySigned"`
	// Streak - 本周内连续签到天数（周一恒为 1）
	Streak int `json:"streak"`
	// CycleTotal - 周期天数（自然周恒为 7）
	CycleTotal int `json:"cycleTotal"`
	// CycleDay - 今天星期几（1=周一 .. 7=周日）
	CycleDay int `json:"cycleDay"`
	// StreakBonusAt - 距周日加成还差几天（0 = 今日触发）
	StreakBonusAt int `json:"streakBonusAt"`
	// StreakBonusPoints - 周日全勤加成额（万分之一积分；0=平台未配置加成）
	StreakBonusPoints int64 `json:"streakBonusPoints"`
	// TodayPoints - 今日已得（已签）或今日可得预览（未签）
	TodayPoints int64 `json:"todayPoints"`
	// NextPoints - 明日可得预览
	NextPoints int64 `json:"nextPoints"`
	// TotalDays - 历史累计签到天数
	TotalDays int64 `json:"totalDays"`
	// TotalPoints - 历史累计获得积分
	TotalPoints int64 `json:"totalPoints"`
	// WeekDays - 本周七日明细（周一~周日；已签=实发，未签=预览）
	WeekDays []WeekDaySign `json:"weekDays"`
}

// WeekDaySign - 自然周单日签到明细（积分为万分之一积分记账单位）。
type WeekDaySign struct {
	// Day - 周几（1=周一 .. 7=周日）
	Day int `json:"day"`
	// Date - 日期（yyyy-MM-dd，Asia/Shanghai）
	Date string `json:"date"`
	// Signed - 当日是否已签到
	Signed bool `json:"signed"`
	// Points - 已签=当日实发；未签=当日可得预览
	Points int64 `json:"points"`
}

// CheckInResult - 签到回执（信封 data 本体；无计量 receipt，返回形态为 (CheckInResult, error)）。
type CheckInResult struct {
	// Signed - 本次是否新签（false = 当日已签的幂等回放）
	Signed bool `json:"signed"`
	// Reason - 回放原因："already"；新签为空串
	Reason string `json:"reason"`
	// Points - 本次实发（回放为当日已发值）
	Points int64 `json:"points"`
	// Streak - 签到后连签天数
	Streak int `json:"streak"`
	// PointsBalance - 入账后积分余额
	PointsBalance int64 `json:"pointsBalance"`
}

// Resource - 每日签到能力资源（由 apis 根包 Client 挂载为 lic.Apis.SignIn）。
type Resource struct {
	// doer - 宿主注入的已认证调用能力
	doer core.Doer
}

// New - 创建每日签到能力资源（仅装配宿主调用能力，不发起网络请求）
func New(doer core.Doer) *Resource {
	return &Resource{doer: doer}
}

// Status - 每日签到状态自助查询（只读；身份由凭证推导，只能查自己）。
/**
 * @param ctx context.Context - 调用上下文
 * @return Status - 签到状态（开关/今日已签/连签周期/积分预览与累计）
 * @return error - 业务拒绝为 *apis.Error，传输/网络错误原样返回
 * @example：
 * 	status, err := lic.Apis.SignIn.Status(ctx)
 * 	if err == nil {
 * 		fmt.Printf("连签 %d 天，今日签到可得 %d\n", status.Streak, status.TodayPoints)
 * 	}
 */
func (this *Resource) Status(ctx context.Context) (Status, error) {

	// 只读调用：不下发调用级幂等键（requestId 传空）
	raw, err := this.doer.Do(ctx, http.MethodGet, statusPath, nil, "")
	if err != nil {
		return Status{}, err
	}
	data, err := core.ParseEnvelope(raw)
	if err != nil {
		return Status{}, err
	}
	var status Status
	if err = json.Unmarshal(data, &status); err != nil {
		return Status{}, fmt.Errorf("apis: 签到状态响应解析失败：%w", err)
	}
	return status, nil
}

// CheckIn - 每日签到（账号维自助写：不计量、不计费、无计量回执，返回形态为 (CheckInResult, error)）。
//
// 幂等语义：服务端按自然日锚点强制幂等——当日重复签到返回 Signed=false、Reason="already"、
// Points 为当日已发值。故本方法**刻意不调用 core.ResolveRequestID**：服务端按日强制幂等，
// SDK 不下发调用级 X-Request-Id（这是本能力的明示例外，见 protocol-matrix.yaml CheckIn 行注记）。
/**
 * @param ctx context.Context - 调用上下文
 * @return CheckInResult - 签到回执（是否新签/回放原因/实发积分/连签天数/积分余额）
 * @return error - 业务拒绝为 *apis.Error（如 ErrorCodeInvalidState / ErrorCodeRateLimited），
 *                 传输/网络错误原样返回
 * @example：
 * 	result, err := lic.Apis.SignIn.CheckIn(ctx)
 * 	if err == nil && result.Signed {
 * 		fmt.Printf("签到成功 +%d 积分\n", result.Points)
 * 	}
 */
func (this *Resource) CheckIn(ctx context.Context) (CheckInResult, error) {

	// 刻意不生成调用级幂等键：服务端按自然日锚点强制幂等（本能力明示例外）
	raw, err := this.doer.Do(ctx, http.MethodPost, checkInPath, nil, "")
	if err != nil {
		return CheckInResult{}, err
	}
	data, err := core.ParseEnvelope(raw)
	if err != nil {
		return CheckInResult{}, err
	}
	var result CheckInResult
	if err = json.Unmarshal(data, &result); err != nil {
		return CheckInResult{}, fmt.Errorf("apis: 签到响应解析失败：%w", err)
	}
	return result, nil
}
