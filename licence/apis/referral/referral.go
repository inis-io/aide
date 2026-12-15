// Package referral - API 商城「推广总览」账号维自助能力子包。
//
// 能力子包约定：每个能力一个子包，包内暴露 Resource（挂载在 apis.Client 的
// 同名字段上）与能力专属类型（本包为 Overview / Commission）；共享件（Doer/Error/
// 信封解析）一律来自 apis/core，不 import apis 根包（根包反向 import 子包做挂载，
// import 即成环）。新增能力的落点见 licen-hub docs/plan/apis/08 能力接入指南。
//
// 本能力属「账号维自助端点」新形态：不计量、不计费、无 Receipt，成功响应直出 data
// 本体（Overview 与 HTTP 响应逐字对齐），与 08 指南的「typed 响应固定 {Result, Receipt}」
// 形成显式例外（服务端在 04 运行面登记例外）。
package referral

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"

	"github.com/inis-io/aide/licence/apis/core"
)

// overviewPath - 推广总览查询路径（protocol-matrix.yaml 的 ReferralOverview 行；只读，HTTP ↔ gRPC 一一对应）。
const overviewPath = "/api/v1/apis/referral/overview"

// posterPath - 推广海报数据查询路径（protocol-matrix.yaml 的 ReferralPoster 行；只读，HTTP ↔ gRPC 一一对应）。
const posterPath = "/api/v1/apis/referral/poster"

// ensureCodePath - 自助建码路径（protocol-matrix.yaml 的 ReferralEnsureCode 行；幂等写，HTTP ↔ gRPC 一一对应）。
const ensureCodePath = "/api/v1/apis/referral/ensure-code"

// EnsureCodeResult - 自助建码结果（信封 data 本体；无计量回执，返回形态为 (EnsureCodeResult, error)）。
type EnsureCodeResult struct {
	// Code - 邀请码（已有 active 码按幂等返回，否则为新建码）
	Code string `json:"code"`
	// Created - 本次是否新建（false = 已有 active 码的幂等返回）
	Created bool `json:"created"`
}

// EnsureCode - 自助创建邀请码（幂等写；身份由凭证推导，只能为本人建码）。
// 已有 active 邀请码时直接返回该码（Created=false），不会重复创建；并发与重试由服务端
// 账号维并发锁 + 创建限流（10 次/10 分钟）+ 每人数量上限兜底，任何路径都不会刷出重复码。
/**
 * @param ctx context.Context - 调用上下文
 * @return EnsureCodeResult - 建码结果（邀请码 + 是否本次新建）
 * @return error - 业务拒绝为 *apis.Error（429 = 创建中/限流，409 = 已达每人上限），传输/网络错误原样返回
 * @example：
 * 	result, err := lic.Apis.Referral.EnsureCode(ctx)
 * 	if err == nil {
 * 		fmt.Printf("邀请码 %s（新建：%v）\n", result.Code, result.Created)
 * 	}
 */
func (this *Resource) EnsureCode(ctx context.Context) (EnsureCodeResult, error) {

	// 幂等写：不下发调用级幂等键（requestId 传空），幂等由服务端「已有 active 码直接返回」保证
	raw, err := this.doer.Do(ctx, http.MethodPost, ensureCodePath, nil, "")
	if err != nil {
		return EnsureCodeResult{}, err
	}
	data, err := core.ParseEnvelope(raw)
	if err != nil {
		return EnsureCodeResult{}, err
	}
	var result EnsureCodeResult
	if err = json.Unmarshal(data, &result); err != nil {
		return EnsureCodeResult{}, fmt.Errorf("apis: 自助建码响应解析失败：%w", err)
	}
	return result, nil
}

type Commission struct {
	// Amount - 累计返利金额（已入账，万分）
	Amount int64 `json:"amount"`
	// Points - 累计返利积分（已入账，万分之一积分）
	Points int64 `json:"points"`
}

// MarketingFirstInvite - 拉新双向奖摘要（记账单位：金额 1 元 = 10000，积分 1 积分 = 10000）
type MarketingFirstInvite struct {
	// InviterRewardType - 邀请人奖励资产：amount | points
	InviterRewardType string `json:"inviterRewardType"`
	// InviterValue - 邀请人固定额（记账单位）
	InviterValue int64 `json:"inviterValue"`
	// BuyerGiftType - 被邀请人首购礼资产：amount | points
	BuyerGiftType string `json:"buyerGiftType"`
	// BuyerGiftValue - 被邀请人首购礼固定额（记账单位）
	BuyerGiftValue int64 `json:"buyerGiftValue"`
	// StackReferral - 首单是否同时结算推广返利
	StackReferral bool `json:"stackReferral"`
}

// MarketingLevelRate - 推广返利单层级比例（rate 为万分比，500 = 5%）
type MarketingLevelRate struct {
	// Level - 层级（1 起）
	Level int `json:"level"`
	// Rate - 万分比
	Rate int64 `json:"rate"`
}

// MarketingReferralScene - 推广返利单场景配置
type MarketingReferralScene struct {
	// MaxLevel - 最大结算层级
	MaxLevel int `json:"maxLevel"`
	// Levels - 各层级比例
	Levels []MarketingLevelRate `json:"levels"`
}

// MarketingReferral - 推广返利摘要（按订单类型分场景，仅含启用场景；rewardType：amount | points）
type MarketingReferral struct {
	// RewardType - 奖励资产：amount | points
	RewardType string `json:"rewardType"`
	// Purchase - 首购场景
	Purchase *MarketingReferralScene `json:"purchase,omitempty"`
	// Renew - 续费场景
	Renew *MarketingReferralScene `json:"renew,omitempty"`
	// Upgrade - 升级场景
	Upgrade *MarketingReferralScene `json:"upgrade,omitempty"`
}

// MarketingBuyerScene - 自购回馈单场景配置（mode=rate 看 rate；mode=fixed 看 value）
type MarketingBuyerScene struct {
	// Mode - rate（按实收比例）| fixed（固定额）
	Mode string `json:"mode"`
	// Rate - mode=rate 时的万分比
	Rate int64 `json:"rate"`
	// Value - mode=fixed 时的固定额（记账单位）
	Value int64 `json:"value"`
}

// MarketingBuyer - 自购回馈摘要（仅含启用场景；rewardType：amount | points）
type MarketingBuyer struct {
	// RewardType - 奖励资产：amount | points
	RewardType string `json:"rewardType"`
	// Purchase - 首购场景
	Purchase *MarketingBuyerScene `json:"purchase,omitempty"`
	// Renew - 续费场景
	Renew *MarketingBuyerScene `json:"renew,omitempty"`
	// Upgrade - 升级场景
	Upgrade *MarketingBuyerScene `json:"upgrade,omitempty"`
}

// MarketingGiftTier - 满额赠礼单档阶梯
type MarketingGiftTier struct {
	// Threshold - 实收门槛（金额记账单位）
	Threshold int64 `json:"threshold"`
	// Points - 赠送积分（积分记账单位）
	Points int64 `json:"points"`
}

// MarketingGift - 满额赠礼摘要
type MarketingGift struct {
	// Tiers - 阶梯表
	Tiers []MarketingGiftTier `json:"tiers"`
}

// MarketingSummary - 项目当前生效营销方案摘要（仅含启用玩法；无方案时不返回）
type MarketingSummary struct {
	// PlanName - 营销方案名称
	PlanName string `json:"planName"`
	// EndAt - 活动截止（毫秒，0 = 长期）
	EndAt int64 `json:"endAt"`
	// FirstInvite - 拉新双向奖（未启用为空）
	FirstInvite *MarketingFirstInvite `json:"firstInvite,omitempty"`
	// Referral - 推广返利（未启用为空）
	Referral *MarketingReferral `json:"referral,omitempty"`
	// Buyer - 自购回馈（未启用为空）
	Buyer *MarketingBuyer `json:"buyer,omitempty"`
	// Gift - 满额赠礼（未启用或无阶梯为空）
	Gift *MarketingGift `json:"gift,omitempty"`
}

// Overview - 推广总览（信封 data 本体；只读查询无计量回执，返回形态为 (Overview, error)）。
type Overview struct {
	// InviteCode - 本人首个可用邀请码；空 = 无码
	InviteCode string `json:"inviteCode"`
	// DirectCount - 直推人数
	DirectCount int64 `json:"directCount"`
	// TotalCount - 团队总人数（不含本人）
	TotalCount int64 `json:"totalCount"`
	// Commission - 累计返利（金额/积分，均万分口径）
	Commission Commission `json:"commission"`
	// Marketing - 项目营销方案摘要（可选；无方案/未启用/不在有效期为空）
	Marketing *MarketingSummary `json:"marketing,omitempty"`
}

// PosterProject - 海报品牌位项目信息（项目 Logo 暂未纳入项目模型，调用方可用项目名首字作字标）。
type PosterProject struct {
	// ProjectId - 项目 ID
	ProjectId int `json:"projectId"`
	// ProjectNo - 项目编号
	ProjectNo string `json:"projectNo"`
	// ProjectName - 项目名称
	ProjectName string `json:"projectName"`
}

// PosterGift - 被邀请人可享固定奖励（资产 + 记账单位）。
type PosterGift struct {
	// Asset - 奖励资产：amount | points
	Asset string `json:"asset"`
	// Value - 奖励数量（记账单位：金额 1 元=10000，积分 1 积分=10000）
	Value int64 `json:"value"`
}

// PosterBenefits - 海报展示的被邀请人侧权益（仅买家侧玩法，不含邀请人奖励/推广返利等代理侧字段）。
type PosterBenefits struct {
	// EndAt - 活动截止（毫秒，0 = 长期）
	EndAt int64 `json:"endAt"`
	// FirstPurchaseGift - 首购礼（未启用/无额为空）
	FirstPurchaseGift *PosterGift `json:"firstPurchaseGift,omitempty"`
	// BuyerRebate - 自购回馈（仅启用场景；未启用为空）
	BuyerRebate *MarketingBuyer `json:"buyerRebate,omitempty"`
	// GiftTiers - 满额赠礼阶梯（未启用/无阶梯为空）
	GiftTiers []MarketingGiftTier `json:"giftTiers,omitempty"`
}

// PosterView - 推广海报数据（信封 data 本体；只读查询无计量回执，不含任何 URL）。
// 调用方以 InviteCode 配合自身 hubEndpoint 自拼 /join/{base64url(code)} 邀请链接。
type PosterView struct {
	// InviteCode - 本人首个可用邀请码；空 = 无码（纯只读不建码）
	InviteCode string `json:"inviteCode"`
	// Project - 当前授权项目基础品牌信息
	Project PosterProject `json:"project"`
	// Benefits - 被邀请人侧权益（无可用方案/仅代理侧玩法为空）
	Benefits *PosterBenefits `json:"benefits,omitempty"`
}

// Resource - 推广总览能力资源（由 apis 根包 Client 挂载为 lic.Apis.Referral）。
type Resource struct {
	// doer - 宿主注入的已认证调用能力
	doer core.Doer
}

// New - 创建推广总览能力资源（仅装配宿主调用能力，不发起网络请求）
func New(doer core.Doer) *Resource {
	return &Resource{doer: doer}
}

// Overview - 推广总览自助查询（只读；邀请码/直推/团队/累计返利，身份由凭证推导，只能查自己）。
// 纯只读：平台不因此建码（无码时 InviteCode 为空串），调用方需展示邀请码应另行引导建码。
/**
 * @param ctx context.Context - 调用上下文
 * @return Overview - 推广总览（邀请码/直推人数/团队总人数/累计返利）
 * @return error - 业务拒绝为 *apis.Error，传输/网络错误原样返回
 * @example：
 * 	overview, err := lic.Apis.Referral.Overview(ctx)
 * 	if err == nil {
 * 		fmt.Printf("邀请码 %s，直推 %d 人\n", overview.InviteCode, overview.DirectCount)
 * 	}
 */
func (this *Resource) Overview(ctx context.Context) (Overview, error) {

	// 只读调用：不下发调用级幂等键（requestId 传空）
	raw, err := this.doer.Do(ctx, http.MethodGet, overviewPath, nil, "")
	if err != nil {
		return Overview{}, err
	}
	data, err := core.ParseEnvelope(raw)
	if err != nil {
		return Overview{}, err
	}
	var overview Overview
	if err = json.Unmarshal(data, &overview); err != nil {
		return Overview{}, fmt.Errorf("apis: 推广总览响应解析失败：%w", err)
	}
	return overview, nil
}

// Poster - 推广海报数据自助查询（只读；邀请码 + 当前项目品牌 + 被邀请人侧权益）。
// 纯只读：不惰性创建邀请码、不返回任何 URL；权益只含首购礼/自购回馈/满额赠礼，不含代理侧返利。
/**
 * @param ctx context.Context - 调用上下文
 * @return PosterView - 海报数据（邀请码、项目品牌、买家侧权益）
 * @return error - 业务拒绝为 *apis.Error，传输/网络错误原样返回
 * @example：
 * 	poster, err := lic.Apis.Referral.Poster(ctx)
 * 	if err == nil {
 * 		fmt.Printf("邀请码 %s，项目 %s\n", poster.InviteCode, poster.Project.ProjectName)
 * 	}
 */
func (this *Resource) Poster(ctx context.Context) (PosterView, error) {

	// 只读调用：不下发调用级幂等键（requestId 传空）
	raw, err := this.doer.Do(ctx, http.MethodGet, posterPath, nil, "")
	if err != nil {
		return PosterView{}, err
	}
	data, err := core.ParseEnvelope(raw)
	if err != nil {
		return PosterView{}, err
	}
	var poster PosterView
	if err = json.Unmarshal(data, &poster); err != nil {
		return PosterView{}, fmt.Errorf("apis: 推广海报数据响应解析失败：%w", err)
	}
	return poster, nil
}
