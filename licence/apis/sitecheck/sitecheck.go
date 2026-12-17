// Package sitecheck - API 商城「网站可用性与 TLS 检测」能力子包（线网能力编码 site-check）。
//
// 能力子包约定：每个能力一个子包，包内暴露 Resource（挂载在 apis.Client 的 SiteCheck 字段上）
// 与能力专属类型；共享件（Doer/Error/Receipt/信封解析/幂等键）一律来自 apis/core。
//
// 单动作（单计量，每次计 1）：
//   - Check：对公网 URL 发起 GET 请求（不下载正文），跟随最多 5 次重定向，返回可用性、状态码、
//     耗时、重定向链、响应头与 TLS 证书信息；目标不可达时返回 ok=false + error 作为有效检测结果。
//     仅允许公网 http/https 地址（私网地址返回 *apis.Error：INVALID_ARGUMENT）。
package sitecheck

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"

	"github.com/inis-io/aide/licence/apis/core"
)

// checkPath - 网站检测路径（protocol-matrix.yaml 的 SiteCheck.Check 行）。
const checkPath = "/api/v1/apis/site-check/check"

// TLSInfo - HTTPS 证书摘要信息。
type TLSInfo struct {
	// Enabled - 是否启用 TLS（https 成功握手时为 true）
	Enabled bool `json:"enabled"`
	// Valid - 证书链、域名与有效期是否校验通过
	Valid bool `json:"valid"`
	// Version - TLS 协议版本（如 TLS 1.3）
	Version string `json:"version,omitempty"`
	// Issuer - 证书签发者
	Issuer string `json:"issuer,omitempty"`
	// Subject - 证书主体
	Subject string `json:"subject,omitempty"`
	// ExpiresAt - 证书过期时间（RFC3339 UTC）
	ExpiresAt string `json:"expiresAt,omitempty"`
	// DaysRemaining - 距离过期的剩余天数
	DaysRemaining int `json:"daysRemaining,omitempty"`
}

// CheckResult - 网站检测结果。
type CheckResult struct {
	// URL - 请求的原始 URL
	URL string `json:"url"`
	// FinalURL - 跟随重定向后的最终 URL
	FinalURL string `json:"finalUrl"`
	// OK - 网站是否可用（最终状态码 200~399；网络不可达为 false）
	OK bool `json:"ok"`
	// StatusCode - HTTP 状态码（未发出请求或不可达为 0）
	StatusCode int `json:"statusCode"`
	// StatusText - HTTP 状态码标准文本
	StatusText string `json:"statusText,omitempty"`
	// LatencyMs - 收到响应头耗时（毫秒）
	LatencyMs int64 `json:"latencyMs"`
	// Redirects - 跟随的重定向地址链
	Redirects []string `json:"redirects"`
	// ContentType - 响应 Content-Type
	ContentType string `json:"contentType,omitempty"`
	// Server - 响应 Server 头
	Server string `json:"server,omitempty"`
	// ContentLength - 响应声明的正文长度（未知为 -1）
	ContentLength int64 `json:"contentLength"`
	// Protocol - 响应协议（如 HTTP/2.0）
	Protocol string `json:"protocol,omitempty"`
	// TLS - HTTPS 证书信息（http 目标为空）
	TLS *TLSInfo `json:"tls,omitempty"`
	// Error - 不可达/TLS 握手失败等错误描述（可用时为空）
	Error string `json:"error,omitempty"`
}

type checkBody struct {
	URL string `json:"url"`
}

// Resource - 网站可用性检测能力资源（由 apis 根包 Client 挂载为 lic.Apis.SiteCheck）。
type Resource struct {
	// doer - 宿主注入的已认证调用能力
	doer core.Doer
}

// New - 创建网站可用性检测能力资源（仅装配宿主调用能力，不发起网络请求）
func New(doer core.Doer) *Resource {
	return &Resource{doer: doer}
}

// Check - 检测公网网站可用性与 TLS 证书（每次计 1）。
// 目标不可达或 TLS 握手失败仍返回结果（ok=false + error）；SSRF 拦截返回 *apis.Error（INVALID_ARGUMENT）。
/**
 * @param ctx context.Context - 调用上下文
 * @param url string - 公网 http/https 绝对地址（最长 2048 字符）
 * @param requestId ...string - 可选调用级幂等键
 * @return CheckResult - 状态码 / 耗时 / 重定向链 / 响应头 / TLS 证书信息
 * @return core.Receipt - 计量回执
 * @return error - 业务拒绝为 *apis.Error（INVALID_ARGUMENT / QUOTA_EXCEEDED 等）
 * @example：
 * 	res, receipt, err := lic.Apis.SiteCheck.Check(ctx, "https://example.com/")
 * 	if err == nil && res.OK && res.TLS != nil {
 * 		fmt.Println(res.StatusCode, res.LatencyMs, res.TLS.Issuer, res.TLS.DaysRemaining)
 * 	}
 */
func (this *Resource) Check(ctx context.Context, url string, requestId ...string) (CheckResult, core.Receipt, error) {

	body, err := json.Marshal(checkBody{URL: url})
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
		return CheckResult{}, core.Receipt{}, fmt.Errorf("apis: 网站检测响应解析失败：%w", err)
	}
	return payload.Result, payload.Receipt, nil
}
