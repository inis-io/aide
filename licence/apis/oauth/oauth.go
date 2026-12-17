// Package oauth - API 商城「三方授权登录」能力子包（线网能力编码 oauth-login）。
//
// 能力子包约定：每个能力一个子包，包内暴露 Resource（挂载在 apis.Client 的 OAuth 字段上）
// 与能力专属类型；共享件（Doer/Error/Receipt/信封解析/幂等键）一律来自 apis/core。
//
// 三个动作（单计量，每次计 1）：
//   - Providers：列出平台支持/启用的第三方登录渠道（不含任何密钥）；
//   - Authorize：传入 provider、redirectUri、可选 state，返回第三方授权页地址与平台会话 state；
//   - Exchange：回调后客户后端用一次性 ticket 换取归一化用户资料。
//
// 浏览器回调地址为平台公开路由 GET /api/v1/apis/oauth/callback（无 SDK 方法）：
// 第三方授权完成后平台 302 跳回客户 redirectUri，在查询参数中附带 ticket 与原始 state；
// 客户后端拿到 ticket 后调用 Exchange。完整登录流程通常消耗 authorize + exchange 两次调用。
package oauth

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"

	"github.com/inis-io/aide/licence/apis/core"
)

const (
	// providersPath - 渠道列表路径（protocol-matrix.yaml 的 OAuth.Providers 行）。
	providersPath = "/api/v1/apis/oauth-login/providers"
	// authorizePath - 创建授权链接路径（protocol-matrix.yaml 的 OAuth.Authorize 行）。
	authorizePath = "/api/v1/apis/oauth-login/authorize"
	// exchangePath - 换取用户资料路径（protocol-matrix.yaml 的 OAuth.Exchange 行）。
	exchangePath = "/api/v1/apis/oauth-login/exchange"
)

// 渠道编码常量（与平台 adapter ID 一致）。
const (
	// ProviderQQ - QQ 互联
	ProviderQQ = "qq"
	// ProviderWechat - 微信开放平台网站应用
	ProviderWechat = "wechat"
	// ProviderBilibili - 哔哩哔哩
	ProviderBilibili = "bilibili"
	// ProviderDouyin - 抖音
	ProviderDouyin = "douyin"
	// ProviderAlipay - 支付宝
	ProviderAlipay = "alipay"
	// ProviderGitHub - GitHub
	ProviderGitHub = "github"
	// ProviderGoogle - Google
	ProviderGoogle = "google"
	// ProviderGitee - Gitee
	ProviderGitee = "gitee"
	// ProviderGitLab - GitLab
	ProviderGitLab = "gitlab"
	// ProviderWeibo - 微博
	ProviderWeibo = "weibo"
)

// ProviderInfo - 单个第三方登录渠道状态（不含任何密钥）。
type ProviderInfo struct {
	// Provider - 渠道编码
	Provider string `json:"provider"`
	// Name - 渠道中文名称
	Name string `json:"name"`
	// Enabled - 是否启用
	Enabled bool `json:"enabled"`
	// Configured - AppId 与密钥是否齐全
	Configured bool `json:"configured"`
	// Available - 是否可发起授权（Enabled && Configured）
	Available bool `json:"available"`
	// SupportsUnionId - 是否给出 unionId
	SupportsUnionId bool `json:"supportsUnionId"`
	// Scopes - 实际生效的授权 scope 列表
	Scopes []string `json:"scopes"`
}

// ProvidersResult - 渠道列表结果。
type ProvidersResult struct {
	// Providers - 渠道列表（固定顺序）
	Providers []ProviderInfo `json:"providers"`
}

// AuthorizeInput - 创建授权链接入参。
type AuthorizeInput struct {
	// Provider - 渠道编码（如 oauth.ProviderQQ）
	Provider string `json:"provider"`
	// RedirectUri - 客户回跳地址（http/https 绝对地址；http 仅允许本机开发地址）
	RedirectUri string `json:"redirectUri"`
	// State - 客户自定义状态（可选，≤512 字；回调原样透传）
	State string `json:"state,omitempty"`
}

// AuthorizeResult - 授权链接创建结果。
type AuthorizeResult struct {
	// AuthorizeUrl - 第三方授权页地址（引导浏览器跳转）
	AuthorizeUrl string `json:"authorizeUrl"`
	// State - 平台生成的登录会话 state
	State string `json:"state"`
	// ExpiresAt - 会话过期时间（毫秒时间戳）
	ExpiresAt int64 `json:"expiresAt"`
}

// Profile - 归一化第三方用户资料（不含 access_token/refresh_token）。
type Profile struct {
	// Provider - 平台编码
	Provider string `json:"provider"`
	// OpenId - 平台内用户唯一标识
	OpenId string `json:"openId"`
	// UnionId - 跨应用统一标识（可空）
	UnionId string `json:"unionId,omitempty"`
	// Nickname - 昵称
	Nickname string `json:"nickname"`
	// AvatarUrl - 头像地址
	AvatarUrl string `json:"avatarUrl"`
	// Gender - 性别：male / female / unknown
	Gender string `json:"gender"`
	// Province - 省份（可空）
	Province string `json:"province,omitempty"`
	// City - 城市（可空）
	City string `json:"city,omitempty"`
	// Country - 国家/地区（可空）
	Country string `json:"country,omitempty"`
	// Email - 邮箱（可空）
	Email string `json:"email,omitempty"`
}

type exchangeBody struct {
	Ticket string `json:"ticket"`
}

// Resource - 三方授权登录能力资源（由 apis 根包 Client 挂载为 lic.Apis.OAuth）。
type Resource struct {
	// doer - 宿主注入的已认证调用能力
	doer core.Doer
}

// New - 创建三方授权登录能力资源（仅装配宿主调用能力，不发起网络请求）
func New(doer core.Doer) *Resource {
	return &Resource{doer: doer}
}

// Providers - 查询平台支持的第三方登录渠道与可用状态（每次计 1）。
/**
 * @param ctx context.Context - 调用上下文
 * @param requestId ...string - 可选调用级幂等键
 * @return ProvidersResult - 渠道列表（provider/name/enabled/configured/available/supportsUnionId/scopes）
 * @return core.Receipt - 计量回执
 * @return error - 业务拒绝为 *apis.Error（INVALID_ARGUMENT / QUOTA_EXCEEDED 等）
 * @example：
 * 	res, receipt, err := lic.Apis.OAuth.Providers(ctx)
 */
func (this *Resource) Providers(ctx context.Context, requestId ...string) (ProvidersResult, core.Receipt, error) {

	raw, err := this.doer.Do(ctx, http.MethodPost, providersPath, []byte("{}"), core.ResolveRequestID(requestId...))
	if err != nil {
		return ProvidersResult{}, core.Receipt{}, err
	}
	data, err := core.ParseEnvelope(raw)
	if err != nil {
		return ProvidersResult{}, core.Receipt{}, err
	}
	var payload struct {
		Result  ProvidersResult `json:"result"`
		Receipt core.Receipt    `json:"receipt"`
	}
	if err = json.Unmarshal(data, &payload); err != nil {
		return ProvidersResult{}, core.Receipt{}, fmt.Errorf("apis: 三方授权登录渠道响应解析失败：%w", err)
	}
	return payload.Result, payload.Receipt, nil
}

// Authorize - 创建三方授权链接与一次性登录会话（每次计 1）。
// 客户将用户浏览器引导至 res.AuthorizeUrl；第三方授权完成后平台回调并 302 跳回 input.RedirectUri，
// 在查询参数附带 ticket（以及原样回传的 input.State）；客户后端再调用 Exchange 换取资料。
/**
 * @param ctx context.Context - 调用上下文
 * @param input AuthorizeInput - Provider 渠道编码、RedirectUri 客户回跳地址、State 可选自定义状态
 * @param requestId ...string - 可选调用级幂等键
 * @return AuthorizeResult - authorizeUrl / state / expiresAt
 * @return core.Receipt - 计量回执
 * @return error - 业务拒绝为 *apis.Error（INVALID_ARGUMENT / QUOTA_EXCEEDED 等）
 * @example：
 * 	res, receipt, err := lic.Apis.OAuth.Authorize(ctx, oauth.AuthorizeInput{
 * 		Provider: oauth.ProviderQQ, RedirectUri: "https://app.example.com/auth/callback", State: "csrf-token",
 * 	})
 */
func (this *Resource) Authorize(ctx context.Context, input AuthorizeInput, requestId ...string) (AuthorizeResult, core.Receipt, error) {

	body, err := json.Marshal(input)
	if err != nil {
		return AuthorizeResult{}, core.Receipt{}, err
	}
	raw, err := this.doer.Do(ctx, http.MethodPost, authorizePath, body, core.ResolveRequestID(requestId...))
	if err != nil {
		return AuthorizeResult{}, core.Receipt{}, err
	}
	data, err := core.ParseEnvelope(raw)
	if err != nil {
		return AuthorizeResult{}, core.Receipt{}, err
	}
	var payload struct {
		Result  AuthorizeResult `json:"result"`
		Receipt core.Receipt    `json:"receipt"`
	}
	if err = json.Unmarshal(data, &payload); err != nil {
		return AuthorizeResult{}, core.Receipt{}, fmt.Errorf("apis: 三方授权登录链接响应解析失败：%w", err)
	}
	return payload.Result, payload.Receipt, nil
}

// Exchange - 消费一次性 ticket 换取归一化第三方用户资料（每次计 1）。
// 票据绑定 authorize 调用者用户、5 分钟有效、只能消费一次；无效/过期/已消费/跨用户统一返回 NOT_FOUND。
/**
 * @param ctx context.Context - 调用上下文
 * @param ticket string - 回调跳转地址附带的一次性票据
 * @param requestId ...string - 可选调用级幂等键
 * @return Profile - 归一化用户资料（provider/openId/unionId/nickname/avatarUrl/gender/province/city/country/email）
 * @return core.Receipt - 计量回执
 * @return error - 业务拒绝为 *apis.Error（INVALID_ARGUMENT / NOT_FOUND / QUOTA_EXCEEDED 等）
 * @example：
 * 	profile, receipt, err := lic.Apis.OAuth.Exchange(ctx, ticket)
 */
func (this *Resource) Exchange(ctx context.Context, ticket string, requestId ...string) (Profile, core.Receipt, error) {

	body, err := json.Marshal(exchangeBody{Ticket: ticket})
	if err != nil {
		return Profile{}, core.Receipt{}, err
	}
	raw, err := this.doer.Do(ctx, http.MethodPost, exchangePath, body, core.ResolveRequestID(requestId...))
	if err != nil {
		return Profile{}, core.Receipt{}, err
	}
	data, err := core.ParseEnvelope(raw)
	if err != nil {
		return Profile{}, core.Receipt{}, err
	}
	var payload struct {
		Result  Profile      `json:"result"`
		Receipt core.Receipt `json:"receipt"`
	}
	if err = json.Unmarshal(data, &payload); err != nil {
		return Profile{}, core.Receipt{}, fmt.Errorf("apis: 三方授权登录资料响应解析失败：%w", err)
	}
	return payload.Result, payload.Receipt, nil
}
