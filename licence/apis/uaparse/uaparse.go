// Package uaparse - API 商城「UA 解析」能力子包（线网能力编码 ua-parse）。
//
// 能力子包约定：每个能力一个子包，包内暴露 Resource（挂载在 apis.Client 的 UAParse 字段上）
// 与能力专属类型；共享件（Doer/Error/Receipt/信封解析/幂等键）一律来自 apis/core。
//
// 单动作（单计量，每次计 1）：
//   - Parse：解析 User-Agent 字符串，提取浏览器、操作系统、渲染引擎、平台、移动端标识与爬虫标识。
package uaparse

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"

	"github.com/inis-io/aide/licence/apis/core"
)

// parsePath - UA 解析路径（protocol-matrix.yaml 的 UAParse.Parse 行）。
const parsePath = "/api/v1/apis/ua-parse/parse"

// BrowserInfo - 浏览器信息。
type BrowserInfo struct {
	// Name - 浏览器名称（爬虫场景为爬虫名称）
	Name string `json:"name"`
	// Version - 浏览器版本
	Version string `json:"version"`
}

// OSInfo - 操作系统信息。
type OSInfo struct {
	// Name - 操作系统名称
	Name string `json:"name"`
	// Version - 操作系统版本
	Version string `json:"version"`
}

// EngineInfo - 渲染引擎信息。
type EngineInfo struct {
	// Name - 引擎名称
	Name string `json:"name"`
	// Version - 引擎版本
	Version string `json:"version"`
}

// ParseResult - UA 解析结果。
type ParseResult struct {
	// UA - 原始 UA 字符串（去除首尾空白）
	UA string `json:"ua"`
	// Browser - 浏览器信息
	Browser BrowserInfo `json:"browser"`
	// OS - 操作系统信息
	OS OSInfo `json:"os"`
	// Engine - 渲染引擎信息
	Engine EngineInfo `json:"engine"`
	// Platform - 平台/架构（如 Windows / Linux / Mac OS X）
	Platform string `json:"platform"`
	// Mobile - 是否移动设备
	Mobile bool `json:"mobile"`
	// Bot - 是否爬虫
	Bot bool `json:"bot"`
	// BotName - 爬虫名称（非爬虫为空）
	BotName string `json:"botName,omitempty"`
	// Model - 设备型号（可识别时返回）
	Model string `json:"model,omitempty"`
	// Localization - 本地化语言标识（可识别时返回）
	Localization string `json:"localization,omitempty"`
}

type parseBody struct {
	UA string `json:"ua"`
}

// Resource - UA 解析能力资源（由 apis 根包 Client 挂载为 lic.Apis.UAParse）。
type Resource struct {
	// doer - 宿主注入的已认证调用能力
	doer core.Doer
}

// New - 创建 UA 解析能力资源（仅装配宿主调用能力，不发起网络请求）
func New(doer core.Doer) *Resource {
	return &Resource{doer: doer}
}

// Parse - 解析 User-Agent 字符串（每次计 1）。
/**
 * @param ctx context.Context - 调用上下文
 * @param ua string - User-Agent 字符串（1~2048 字）
 * @param requestId ...string - 可选调用级幂等键
 * @return ParseResult - 浏览器 / 操作系统 / 引擎 / 平台 / 移动端 / 爬虫信息
 * @return core.Receipt - 计量回执
 * @return error - 业务拒绝为 *apis.Error（INVALID_ARGUMENT / QUOTA_EXCEEDED 等）
 * @example：
 * 	res, receipt, err := lic.Apis.UAParse.Parse(ctx, "Mozilla/5.0 (Windows NT 10.0; Win64; x64) Chrome/126.0.0.0")
 */
func (this *Resource) Parse(ctx context.Context, ua string, requestId ...string) (ParseResult, core.Receipt, error) {

	body, err := json.Marshal(parseBody{UA: ua})
	if err != nil {
		return ParseResult{}, core.Receipt{}, err
	}
	raw, err := this.doer.Do(ctx, http.MethodPost, parsePath, body, core.ResolveRequestID(requestId...))
	if err != nil {
		return ParseResult{}, core.Receipt{}, err
	}
	data, err := core.ParseEnvelope(raw)
	if err != nil {
		return ParseResult{}, core.Receipt{}, err
	}
	var payload struct {
		Result  ParseResult  `json:"result"`
		Receipt core.Receipt `json:"receipt"`
	}
	if err = json.Unmarshal(data, &payload); err != nil {
		return ParseResult{}, core.Receipt{}, fmt.Errorf("apis: UA 解析响应解析失败：%w", err)
	}
	return payload.Result, payload.Receipt, nil
}
