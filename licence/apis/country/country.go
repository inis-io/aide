// Package country - API 商城「世界国家/地区基础数据」能力子包（线网能力编码 country-info）。
//
// 能力子包约定：每个能力一个子包，包内暴露 Resource（挂载在 apis.Client 的 Country 字段上）
// 与能力专属类型；共享件（Doer/Error/Receipt/信封解析/幂等键）一律来自 apis/core。
//
// 三个动作（单计量，每次计 1）：
//   - Lookup：按 ISO alpha-2 / alpha-3 / 三位数字代码查询单个国家/地区（大小写不敏感）；
//   - Search：按中英文名、本地名、别名、代码、首都、电话区号、货币或大洲关键词搜索；
//   - List：列出全部国家/地区，可按大洲代码或中文大洲名过滤。
package country

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"

	"github.com/inis-io/aide/licence/apis/core"
)

const (
	// lookupPath - 代码查询路径（protocol-matrix.yaml 的 Country.Lookup 行）。
	lookupPath = "/api/v1/apis/country-info/lookup"
	// searchPath - 关键词搜索路径（protocol-matrix.yaml 的 Country.Search 行）。
	searchPath = "/api/v1/apis/country-info/search"
	// listPath - 大洲列表路径（protocol-matrix.yaml 的 Country.List 行）。
	listPath = "/api/v1/apis/country-info/list"
)

// Country - 国家/地区基础信息。
type Country struct {
	// Alpha2 - ISO 3166-1 两位字母代码
	Alpha2 string `json:"alpha2"`
	// Alpha3 - ISO 3166-1 三位字母代码
	Alpha3 string `json:"alpha3"`
	// Numeric - ISO 3166-1 三位数字代码
	Numeric string `json:"numeric"`
	// Name - 英文名称
	Name string `json:"name"`
	// NameZh - 中文名称
	NameZh string `json:"nameZh"`
	// Native - 本地名称
	Native string `json:"native"`
	// Aliases - 常用别名（如 UAE / Macau）
	Aliases []string `json:"aliases,omitempty"`
	// Capital - 首都（部分偏远属地无首都为空串）
	Capital string `json:"capital"`
	// Continent - 大洲代码（AF/AN/AS/EU/NA/OC/SA）
	Continent string `json:"continent"`
	// ContinentName - 大洲中文名称
	ContinentName string `json:"continentName"`
	// PhoneCode - 国际电话区号（含 + 号，如 +86）
	PhoneCode string `json:"phoneCode"`
	// Currencies - 货币代码列表（ISO 4217）
	Currencies []string `json:"currencies"`
	// Languages - 官方语言代码列表（ISO 639-1）
	Languages []string `json:"languages"`
}

// SearchInput - 关键词搜索入参。
type SearchInput struct {
	// Keyword - 关键词（1~64 字）
	Keyword string `json:"keyword"`
	// Limit - 返回条数（1~100；0 = 服务端默认 20）
	Limit int `json:"limit"`
}

// SearchResult - 关键词搜索结果。
type SearchResult struct {
	// Keyword - 搜索关键词原样回显
	Keyword string `json:"keyword"`
	// Total - 命中总数
	Total int `json:"total"`
	// Truncated - 是否还有更多匹配（命中数超过 limit）
	Truncated bool `json:"truncated"`
	// Countries - 匹配条目列表（最多 limit 条）
	Countries []Country `json:"countries"`
}

// ListResult - 国家/地区列表结果。
type ListResult struct {
	// Continent - 过滤的大洲代码（未过滤为空串）
	Continent string `json:"continent"`
	// Total - 返回条目总数
	Total int `json:"total"`
	// Countries - 国家/地区列表（按 ISO 代码顺序）
	Countries []Country `json:"countries"`
}

type lookupBody struct {
	Code string `json:"code"`
}

type listBody struct {
	Continent string `json:"continent"`
}

// Resource - 国家/地区基础数据能力资源（由 apis 根包 Client 挂载为 lic.Apis.Country）。
type Resource struct {
	// doer - 宿主注入的已认证调用能力
	doer core.Doer
}

// New - 创建国家/地区基础数据能力资源（仅装配宿主调用能力，不发起网络请求）
func New(doer core.Doer) *Resource {
	return &Resource{doer: doer}
}

// Lookup - 按 ISO 代码查询单个国家/地区（每次计 1）。
/**
 * @param ctx context.Context - 调用上下文
 * @param code string - ISO alpha-2 / alpha-3 / 三位数字代码（大小写不敏感，如 "CN" / "CHN" / "156"）
 * @param requestId ...string - 可选调用级幂等键
 * @return Country - 国家/地区基础信息
 * @return core.Receipt - 计量回执
 * @return error - 业务拒绝为 *apis.Error（INVALID_ARGUMENT / NOT_FOUND / QUOTA_EXCEEDED 等）
 * @example：
 * 	res, receipt, err := lic.Apis.Country.Lookup(ctx, "CN")
 */
func (this *Resource) Lookup(ctx context.Context, code string, requestId ...string) (Country, core.Receipt, error) {

	body, err := json.Marshal(lookupBody{Code: code})
	if err != nil {
		return Country{}, core.Receipt{}, err
	}
	raw, err := this.doer.Do(ctx, http.MethodPost, lookupPath, body, core.ResolveRequestID(requestId...))
	if err != nil {
		return Country{}, core.Receipt{}, err
	}
	data, err := core.ParseEnvelope(raw)
	if err != nil {
		return Country{}, core.Receipt{}, err
	}
	var payload struct {
		Result  Country      `json:"result"`
		Receipt core.Receipt `json:"receipt"`
	}
	if err = json.Unmarshal(data, &payload); err != nil {
		return Country{}, core.Receipt{}, fmt.Errorf("apis: 国家地区查询响应解析失败：%w", err)
	}
	return payload.Result, payload.Receipt, nil
}

// Search - 按中英文名、代码、首都、电话区号等关键词搜索国家/地区（每次计 1）。
/**
 * @param ctx context.Context - 调用上下文
 * @param input SearchInput - keyword（1~64 字）与 limit（1~100，0 = 默认 20）
 * @param requestId ...string - 可选调用级幂等键
 * @return SearchResult - 关键词、命中总数、截断标记与匹配列表
 * @return core.Receipt - 计量回执
 * @return error - 业务拒绝为 *apis.Error（INVALID_ARGUMENT / QUOTA_EXCEEDED 等）
 * @example：
 * 	res, receipt, err := lic.Apis.Country.Search(ctx, country.SearchInput{Keyword: "日本", Limit: 5})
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
		return SearchResult{}, core.Receipt{}, fmt.Errorf("apis: 国家地区搜索响应解析失败：%w", err)
	}
	return payload.Result, payload.Receipt, nil
}

// List - 列出全部国家/地区，可按大洲代码（AF/AN/AS/EU/NA/OC/SA）或中文大洲名过滤（每次计 1）。
/**
 * @param ctx context.Context - 调用上下文
 * @param continent string - 大洲代码或中文大洲名；空串 = 全部
 * @param requestId ...string - 可选调用级幂等键
 * @return ListResult - 大洲筛选代码、总数与列表
 * @return core.Receipt - 计量回执
 * @return error - 业务拒绝为 *apis.Error（INVALID_ARGUMENT / QUOTA_EXCEEDED 等）
 * @example：
 * 	res, receipt, err := lic.Apis.Country.List(ctx, "亚洲")
 */
func (this *Resource) List(ctx context.Context, continent string, requestId ...string) (ListResult, core.Receipt, error) {

	body, err := json.Marshal(listBody{Continent: continent})
	if err != nil {
		return ListResult{}, core.Receipt{}, err
	}
	raw, err := this.doer.Do(ctx, http.MethodPost, listPath, body, core.ResolveRequestID(requestId...))
	if err != nil {
		return ListResult{}, core.Receipt{}, err
	}
	data, err := core.ParseEnvelope(raw)
	if err != nil {
		return ListResult{}, core.Receipt{}, err
	}
	var payload struct {
		Result  ListResult   `json:"result"`
		Receipt core.Receipt `json:"receipt"`
	}
	if err = json.Unmarshal(data, &payload); err != nil {
		return ListResult{}, core.Receipt{}, fmt.Errorf("apis: 国家地区列表响应解析失败：%w", err)
	}
	return payload.Result, payload.Receipt, nil
}
