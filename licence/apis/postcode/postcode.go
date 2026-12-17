// Package postcode - API 商城「邮政编码查询」能力子包（线网能力编码 cn-postcode）。
//
// 能力子包约定：每个能力一个子包，包内暴露 Resource（挂载在 apis.Client 的 Postcode 字段上）
// 与能力专属类型；共享件（Doer/Error/Receipt/信封解析/幂等键）一律来自 apis/core。
//
// 三个动作（单计量，每次计 1）：
//   - Lookup：按 6 位邮政编码反查对应的省市区县列表（同一邮编可能对应多个区县）；
//   - Adcode：按 6~12 位行政区划代码查询对应邮编（取前 6 位县级码检索，返回单个条目）；
//   - Search：按省/市/区县名称、拼音、邮编或行政代码关键词搜索（limit 默认 20 上限 100）。
package postcode

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"

	"github.com/inis-io/aide/licence/apis/core"
)

const (
	// lookupPath - 按邮编反查路径（protocol-matrix.yaml 的 Postcode.Lookup 行）。
	lookupPath = "/api/v1/apis/cn-postcode/lookup"
	// adcodePath - 按行政区划代码查邮编路径（protocol-matrix.yaml 的 Postcode.Adcode 行）。
	adcodePath = "/api/v1/apis/cn-postcode/adcode"
	// searchPath - 关键词搜索路径（protocol-matrix.yaml 的 Postcode.Search 行）。
	searchPath = "/api/v1/apis/cn-postcode/search"
)

// Entry - 行政区划与邮编对应条目。
type Entry struct {
	// Adcode - 6 位行政区划代码（县级）
	Adcode string `json:"adcode"`
	// Province - 省级名称
	Province string `json:"province"`
	// City - 地级市名称
	City string `json:"city"`
	// District - 区县名称
	District string `json:"district"`
	// Postcode - 6 位邮政编码
	Postcode string `json:"postcode"`
	// Pinyin - 区县拼音（空格分隔）
	Pinyin string `json:"pinyin,omitempty"`
}

// LookupResult - 按邮编反查结果。
type LookupResult struct {
	// Postcode - 查询的 6 位邮政编码
	Postcode string `json:"postcode"`
	// Regions - 对应的省市区县列表（按行政代码升序）
	Regions []Entry `json:"regions"`
}

// SearchInput - 关键词搜索入参。
type SearchInput struct {
	// Keyword - 关键词（省市区名称/拼音/邮编/行政代码，1~64 字）
	Keyword string `json:"keyword"`
	// Limit - 返回条数（1~100；0 = 服务端默认 20）
	Limit int `json:"limit"`
}

// SearchResult - 关键词搜索结果。
type SearchResult struct {
	// Keyword - 搜索关键词原样回显
	Keyword string `json:"keyword"`
	// Truncated - 是否还有更多匹配（命中数超过 limit）
	Truncated bool `json:"truncated"`
	// Entries - 匹配条目列表
	Entries []Entry `json:"entries"`
}

type lookupBody struct {
	Postcode string `json:"postcode"`
}

type adcodeBody struct {
	Adcode string `json:"adcode"`
}

// Resource - 邮政编码能力资源（由 apis 根包 Client 挂载为 lic.Apis.Postcode）。
type Resource struct {
	// doer - 宿主注入的已认证调用能力
	doer core.Doer
}

// New - 创建邮政编码能力资源（仅装配宿主调用能力，不发起网络请求）
func New(doer core.Doer) *Resource {
	return &Resource{doer: doer}
}

// Lookup - 按 6 位邮编反查地区列表（每次计 1）。
/**
 * @param ctx context.Context - 调用上下文
 * @param postcode string - 6 位邮政编码
 * @param requestId ...string - 可选调用级幂等键
 * @return LookupResult - 邮编与对应省市区县列表
 * @return core.Receipt - 计量回执
 * @return error - 业务拒绝为 *apis.Error（INVALID_ARGUMENT / NOT_FOUND / QUOTA_EXCEEDED 等）
 * @example：
 * 	res, receipt, err := lic.Apis.Postcode.Lookup(ctx, "100000")
 */
func (this *Resource) Lookup(ctx context.Context, postcode string, requestId ...string) (LookupResult, core.Receipt, error) {

	body, err := json.Marshal(lookupBody{Postcode: postcode})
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
		return LookupResult{}, core.Receipt{}, fmt.Errorf("apis: 邮编反查响应解析失败：%w", err)
	}
	return payload.Result, payload.Receipt, nil
}

// Adcode - 按行政区划代码查询对应邮编（每次计 1，取前 6 位县级码检索）。
/**
 * @param ctx context.Context - 调用上下文
 * @param adcode string - 6~12 位行政区划代码
 * @param requestId ...string - 可选调用级幂等键
 * @return Entry - 命中的行政编码与邮编条目
 * @return core.Receipt - 计量回执
 * @return error - 业务拒绝为 *apis.Error（INVALID_ARGUMENT / NOT_FOUND / QUOTA_EXCEEDED 等）
 * @example：
 * 	res, receipt, err := lic.Apis.Postcode.Adcode(ctx, "110101")
 */
func (this *Resource) Adcode(ctx context.Context, adcode string, requestId ...string) (Entry, core.Receipt, error) {

	body, err := json.Marshal(adcodeBody{Adcode: adcode})
	if err != nil {
		return Entry{}, core.Receipt{}, err
	}
	raw, err := this.doer.Do(ctx, http.MethodPost, adcodePath, body, core.ResolveRequestID(requestId...))
	if err != nil {
		return Entry{}, core.Receipt{}, err
	}
	data, err := core.ParseEnvelope(raw)
	if err != nil {
		return Entry{}, core.Receipt{}, err
	}
	var payload struct {
		Result  Entry        `json:"result"`
		Receipt core.Receipt `json:"receipt"`
	}
	if err = json.Unmarshal(data, &payload); err != nil {
		return Entry{}, core.Receipt{}, fmt.Errorf("apis: 行政区划邮编响应解析失败：%w", err)
	}
	return payload.Result, payload.Receipt, nil
}

// Search - 按关键词搜索邮编条目（每次计 1）。
/**
 * @param ctx context.Context - 调用上下文
 * @param input SearchInput - keyword（1~64 字）与 limit（1~100，0 = 默认 20）
 * @param requestId ...string - 可选调用级幂等键
 * @return SearchResult - 关键词、截断标记与匹配条目列表
 * @return core.Receipt - 计量回执
 * @return error - 业务拒绝为 *apis.Error（INVALID_ARGUMENT / QUOTA_EXCEEDED 等）
 * @example：
 * 	res, receipt, err := lic.Apis.Postcode.Search(ctx, postcode.SearchInput{Keyword: "杭州", Limit: 10})
 */
func (this *Resource) Search(ctx context.Context, input SearchInput, requestId ...string) (SearchResult, core.Receipt, error) {

	body, err := json.Marshal(input)
	if err != nil {
		return SearchResult{}, core.Receipt{}, err
	}
	raw, err := this.doer.Do(ctx, http.MethodPost, searchPath, body, core.ResolveRequestID(requestId...))
	if err != nil {
		return SearchResult{}, core.Receipt{}, err
	}
	data, err := core.ParseEnvelope(raw)
	if err != nil {
		return SearchResult{}, core.Receipt{}, err
	}
	var payload struct {
		Result  SearchResult `json:"result"`
		Receipt core.Receipt `json:"receipt"`
	}
	if err = json.Unmarshal(data, &payload); err != nil {
		return SearchResult{}, core.Receipt{}, fmt.Errorf("apis: 邮编搜索响应解析失败：%w", err)
	}
	return payload.Result, payload.Receipt, nil
}
