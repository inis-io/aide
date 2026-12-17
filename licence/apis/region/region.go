// Package region - API 商城「行政区划代码」能力子包（线网能力编码 cn-region）。
//
// 能力子包约定：每个能力一个子包，包内暴露 Resource（挂载在 apis.Client 的
// Region 字段上）与能力专属类型（本包为 Region / LookupResult / ChildrenResult /
// SearchInput / SearchResult）；共享件（Doer/Error/Receipt/信封解析/幂等键）一律来自
// apis/core，不 import apis 根包（根包反向 import 子包做挂载，import 即成环）。
//
// 本能力查询的是国家统计局 12 位统计用区划代码（省/市/县区/乡镇街道/村级 + 城乡分类），
// 三个动作：
//   - Lookup：按区划代码查详情 + 完整行政路径（省 → … → 自身）；
//   - Children：按上级代码查直接下级列表（parentCode 为空 = 全国省级列表）；
//   - Search：按名称或代码关键词搜索（可按层级过滤与限制条数）。
//
// 区划代码入参支持 2~12 位数字（省级 2 位、市级 4 位、县区 6 位、乡镇街道 9 位、村级 12 位），
// 服务端统一右侧补零到 12 位后检索，出参 code 恒为 12 位。
package region

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"

	"github.com/inis-io/aide/licence/apis/core"
)

// 层级常量（与 licen-hub RegionLevel* 及 proto RegionView.level 一致）。
const (
	// LevelProvince - 省级（2 位代码段）
	LevelProvince = 1
	// LevelCity - 地级市（4 位代码段）
	LevelCity = 2
	// LevelDistrict - 区/县（6 位代码段）
	LevelDistrict = 3
	// LevelTown - 乡镇/街道（9 位代码段）
	LevelTown = 4
	// LevelVillage - 村/社区（12 位代码段）
	LevelVillage = 5
)

const (
	// lookupPath - 按代码查询详情与路径（protocol-matrix.yaml 的 Region.Lookup 行）。
	lookupPath = "/api/v1/apis/cn-region/lookup"
	// childrenPath - 查询直接下级列表（protocol-matrix.yaml 的 Region.Children 行）。
	childrenPath = "/api/v1/apis/cn-region/children"
	// searchPath - 关键词搜索（protocol-matrix.yaml 的 Region.Search 行）。
	searchPath = "/api/v1/apis/cn-region/search"
)

// LevelName - 层级名称（与平台 RegionLevelName 一致；未知层级返回空串）。
func LevelName(level int) string {
	switch level {
	case LevelProvince:
		return "省级"
	case LevelCity:
		return "市级"
	case LevelDistrict:
		return "县区级"
	case LevelTown:
		return "乡镇街道级"
	case LevelVillage:
		return "村级"
	default:
		return ""
	}
}

// Region - 行政区划节点统一视图：字段与 proto apis.v1.RegionView 及 licen-hub region
// Provider 出参逐字对齐（HTTP data.result / gRPC Region*Response.result 同形）。
type Region struct {
	// Code - 12 位标准区划代码
	Code string `json:"code"`
	// Name - 区划名称
	Name string `json:"name"`
	// Level - 层级：1 省 / 2 市 / 3 县区 / 4 乡镇街道 / 5 村级
	Level int `json:"level"`
	// LevelName - 层级名称（省 / 市 / 县区 / 乡镇街道 / 村级）
	LevelName string `json:"levelName"`
	// ParentCode - 上级区划代码（省级为空串）
	ParentCode string `json:"parentCode"`
	// UrbanRuralCode - 城乡分类代码（村级，如 111 / 220；可为空）
	UrbanRuralCode string `json:"urbanRuralCode"`
	// UrbanRuralName - 城乡分类名称（如 主城区 / 村庄；可为空）
	UrbanRuralName string `json:"urbanRuralName"`
}

// LookupResult - 按代码查询详情结果：命中节点 + 完整行政路径（省 → … → 自身，按层级升序）。
type LookupResult struct {
	// Region - 命中的区划节点
	Region Region `json:"region"`
	// Path - 完整行政路径（缺失的中间级自动跳过）
	Path []Region `json:"path"`
}

// ChildrenResult - 下级列表结果：上级节点（查询全国省级列表时为 nil）+ 下级层级 + 直接下级列表。
type ChildrenResult struct {
	// Parent - 上级区划节点（parentCode 为空查询全国省级列表时为 nil）
	Parent *Region `json:"parent"`
	// Level - 下级层级（以实际子节点为准；查询全国时为 1；直筒子市乡镇街道直属市级时为 4）
	Level int `json:"level"`
	// Regions - 直接下级区划列表（按区划代码升序）
	Regions []Region `json:"regions"`
}

// SearchInput - 关键词搜索入参（能力/动作/计量数由服务端固定，客户端只上送搜索条件）。
type SearchInput struct {
	// Keyword - 搜索关键词（名称或代码片段，1~64 字）
	Keyword string `json:"keyword"`
	// Level - 层级筛选（1~5；0 = 不限）
	Level int `json:"level"`
	// Limit - 返回条数（1~100；0 = 服务端默认 20）
	Limit int `json:"limit"`
}

// SearchResult - 关键词搜索结果：关键词/层级回显 + 截断标记 + 匹配区划列表。
type SearchResult struct {
	// Keyword - 搜索关键词原样回显
	Keyword string `json:"keyword"`
	// Level - 层级筛选（0 = 不限）
	Level int `json:"level"`
	// Truncated - 是否还有更多匹配（命中数超过 limit，仅返回前 limit 条）
	Truncated bool `json:"truncated"`
	// Regions - 匹配的区划列表（按层级、区划代码升序）
	Regions []Region `json:"regions"`
}

// lookupBody - Lookup 请求体（能力/动作/计量数不进请求体）
type lookupBody struct {
	Code string `json:"code"`
}

// childrenBody - Children 请求体（能力/动作/计量数不进请求体）
type childrenBody struct {
	ParentCode string `json:"parentCode"`
}

// Resource - 行政区划代码能力资源（由 apis 根包 Client 挂载为 lic.Apis.Region）。
type Resource struct {
	// doer - 宿主注入的已认证调用能力
	doer core.Doer
}

// New - 创建行政区划代码能力资源（仅装配宿主调用能力，不发起网络请求）
func New(doer core.Doer) *Resource {
	return &Resource{doer: doer}
}

// Lookup - 按区划代码查询详情与完整行政路径（每次计 1）。
// 服务端将 2~12 位代码右侧补零到 12 位后查询；不存在返回 *apis.Error（NOT_FOUND，不计量不收费）。
/**
 * @param ctx context.Context - 调用上下文
 * @param code string - 区划代码（2~12 位数字，如 "3309" / "330902" / "330902001001"）
 * @param requestId ...string - 可选调用级幂等键（缺省自动生成 req_ 前缀键；重试必须复用同一值）
 * @return LookupResult - 命中节点 + 完整行政路径（省 → … → 自身）
 * @return core.Receipt - 计量回执
 * @return error - 业务拒绝为 *apis.Error（如 ErrorCodeInvalidArgument / ErrorCodeNotFound / ErrorCodeQuotaExceeded）
 * @example：
 * 	res, receipt, err := lic.Apis.Region.Lookup(ctx, "330902")
 * 	if err == nil {
 * 		fmt.Println(res.Region.Name, len(res.Path), receipt.QuotaRemaining)
 * 	}
 */
func (this *Resource) Lookup(ctx context.Context, code string, requestId ...string) (LookupResult, core.Receipt, error) {

	body, err := json.Marshal(lookupBody{Code: code})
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
		return LookupResult{}, core.Receipt{}, fmt.Errorf("apis: 行政区划代码查询响应解析失败：%w", err)
	}
	return payload.Result, payload.Receipt, nil
}

// Children - 按上级区划代码查询直接下级列表（每次计 1）。
// parentCode 为空查询全国省级列表；上级不存在返回 *apis.Error（NOT_FOUND，不计量不收费）。
/**
 * @param ctx context.Context - 调用上下文
 * @param parentCode string - 上级区划代码（2~12 位数字；空串 = 全国省级列表）
 * @param requestId ...string - 可选调用级幂等键（缺省自动生成 req_ 前缀键；重试必须复用同一值）
 * @return ChildrenResult - 上级节点 + 下级层级 + 直接下级列表
 * @return core.Receipt - 计量回执
 * @return error - 业务拒绝为 *apis.Error（如 ErrorCodeInvalidArgument / ErrorCodeNotFound / ErrorCodeQuotaExceeded）
 * @example：
 * 	res, receipt, err := lic.Apis.Region.Children(ctx, "3309")
 * 	if err == nil {
 * 		fmt.Println(res.Level, len(res.Regions), receipt.QuotaRemaining)
 * 	}
 */
func (this *Resource) Children(ctx context.Context, parentCode string, requestId ...string) (ChildrenResult, core.Receipt, error) {

	body, err := json.Marshal(childrenBody{ParentCode: parentCode})
	if err != nil {
		return ChildrenResult{}, core.Receipt{}, err
	}
	raw, err := this.doer.Do(ctx, http.MethodPost, childrenPath, body, core.ResolveRequestID(requestId...))
	if err != nil {
		return ChildrenResult{}, core.Receipt{}, err
	}
	data, err := core.ParseEnvelope(raw)
	if err != nil {
		return ChildrenResult{}, core.Receipt{}, err
	}
	var payload struct {
		Result  ChildrenResult `json:"result"`
		Receipt core.Receipt   `json:"receipt"`
	}
	if err = json.Unmarshal(data, &payload); err != nil {
		return ChildrenResult{}, core.Receipt{}, fmt.Errorf("apis: 行政区划下级列表响应解析失败：%w", err)
	}
	return payload.Result, payload.Receipt, nil
}

// Provinces - 查询全国省级行政区划列表（等价于 Children 传空 parentCode，每次计 1）。
// 返回结果 Parent 为 nil、Level 为 1，Regions 为省级列表（按区划代码升序）。
/**
 * @param ctx context.Context - 调用上下文
 * @param requestId ...string - 可选调用级幂等键（缺省自动生成 req_ 前缀键；重试必须复用同一值）
 * @return ChildrenResult - 全国省级列表（Parent=nil，Level=1）
 * @return core.Receipt - 计量回执
 * @return error - 业务拒绝为 *apis.Error（如 ErrorCodeQuotaExceeded）
 * @example：
 * 	res, _, err := lic.Apis.Region.Provinces(ctx)
 * 	if err == nil {
 * 		fmt.Println(len(res.Regions))
 * 	}
 */
func (this *Resource) Provinces(ctx context.Context, requestId ...string) (ChildrenResult, core.Receipt, error) {

	return this.Children(ctx, "", requestId...)
}

// Search - 行政区划关键词搜索（名称或代码模糊匹配，可按层级过滤与限制条数，每次计 1）。
// 命中数超过 limit 时 Truncated 为 true，Regions 仅返回前 limit 条（按层级、区划代码升序）。
/**
 * @param ctx context.Context - 调用上下文
 * @param input SearchInput - 关键词/层级筛选/返回条数（Level=0 不限，Limit=0 服务端默认 20）
 * @param requestId ...string - 可选调用级幂等键（缺省自动生成 req_ 前缀键；重试必须复用同一值）
 * @return SearchResult - 关键词/层级回显 + 截断标记 + 匹配区划列表
 * @return core.Receipt - 计量回执
 * @return error - 业务拒绝为 *apis.Error（如 ErrorCodeInvalidArgument / ErrorCodeQuotaExceeded）
 * @example：
 * 	res, receipt, err := lic.Apis.Region.Search(ctx, licenRegion.SearchInput{
 * 		Keyword: "舟山", Level: licenRegion.LevelCity, Limit: 20,
 * 	})
 * 	if err == nil {
 * 		fmt.Println(len(res.Regions), res.Truncated, receipt.QuotaRemaining)
 * 	}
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
		return SearchResult{}, core.Receipt{}, fmt.Errorf("apis: 行政区划搜索响应解析失败：%w", err)
	}
	return payload.Result, payload.Receipt, nil
}
