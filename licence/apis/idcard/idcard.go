// Package idcard - API 商城「身份证号校验解析」能力子包（线网能力编码 id-card）。
//
// 能力子包约定：每个能力一个子包，包内暴露 Resource（挂载在 apis.Client 的 IDCard 字段上）
// 与能力专属类型；共享件（Doer/Error/Receipt/信封解析/幂等键）一律来自 apis/core。
//
// 两个动作（单计量，每次计 1）：
//   - Validate：校验 18 位居民身份证号格式、出生日期与校验码（非法输入返回 valid=false + reason + 脱敏号）；
//   - Parse：校验通过后解析出生日期、性别、年龄与归属行政区划（结合 cn-region 数据，可选返回）；
//     校验失败返回 *apis.Error（INVALID_ARGUMENT，不计量不收费）。
//
// 隐私红线：响应只含脱敏号码（前 3 后 4），不返回完整身份证号。
package idcard

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"

	"github.com/inis-io/aide/licence/apis/core"
)

const (
	// validatePath - 校验路径（protocol-matrix.yaml 的 IDCard.Validate 行）。
	validatePath = "/api/v1/apis/id-card/validate"
	// parsePath - 解析路径（protocol-matrix.yaml 的 IDCard.Parse 行）。
	parsePath = "/api/v1/apis/id-card/parse"
)

// ValidateResult - 校验结果（仅返回脱敏号码）。
type ValidateResult struct {
	// Masked - 脱敏后的号码（前 3 位 + 8 个星号 + 后 4 位；非法长度时为空串）
	Masked string `json:"masked"`
	// Valid - 是否合法
	Valid bool `json:"valid"`
	// Reason - 非法原因（合法时为空串）
	Reason string `json:"reason,omitempty"`
}

// ParseResult - 解析结果（仅返回脱敏号码）。
type ParseResult struct {
	// Masked - 脱敏后的号码
	Masked string `json:"masked"`
	// BirthDate - 出生日期（YYYY-MM-DD）
	BirthDate string `json:"birthDate"`
	// Age - 周岁年龄（按当前日期计算）
	Age int `json:"age"`
	// Gender - 性别：male / female
	Gender string `json:"gender"`
	// GenderName - 性别名称：男 / 女
	GenderName string `json:"genderName"`
	// SequenceCode - 顺序码（第 15~17 位）
	SequenceCode string `json:"sequenceCode"`
	// CheckCode - 校验码（第 18 位）
	CheckCode string `json:"checkCode"`
	// RegionCode - 户籍所在行政区划代码（前 6 位）
	RegionCode string `json:"regionCode"`
	// RegionName - 行政区划名称（结合 cn-region 数据解析，未命中为空串）
	RegionName string `json:"regionName"`
	// RegionPath - 完整行政路径（省 → … → 县级，未命中为空数组）
	RegionPath []string `json:"regionPath"`
}

type idCardBody struct {
	IDCard string `json:"idCard"`
}

// Resource - 身份证号能力资源（由 apis 根包 Client 挂载为 lic.Apis.IDCard）。
type Resource struct {
	// doer - 宿主注入的已认证调用能力
	doer core.Doer
}

// New - 创建身份证号能力资源（仅装配宿主调用能力，不发起网络请求）
func New(doer core.Doer) *Resource {
	return &Resource{doer: doer}
}

// Validate - 校验 18 位居民身份证号（每次计 1）。非法格式或校验码返回 valid=false + reason（仍为成功结果）。
/**
 * @param ctx context.Context - 调用上下文
 * @param idCard string - 18 位居民身份证号（大小写不敏感，服务端转大写）
 * @param requestId ...string - 可选调用级幂等键
 * @return ValidateResult - masked / valid / reason
 * @return core.Receipt - 计量回执
 * @return error - 业务拒绝为 *apis.Error（INVALID_ARGUMENT / QUOTA_EXCEEDED 等）
 * @example：
 * 	res, receipt, err := lic.Apis.IDCard.Validate(ctx, "340102199001010015")
 */
func (this *Resource) Validate(ctx context.Context, idCard string, requestId ...string) (ValidateResult, core.Receipt, error) {

	body, err := json.Marshal(idCardBody{IDCard: idCard})
	if err != nil {
		return ValidateResult{}, core.Receipt{}, err
	}
	raw, err := this.doer.Do(ctx, http.MethodPost, validatePath, body, core.ResolveRequestID(requestId...))
	if err != nil {
		return ValidateResult{}, core.Receipt{}, err
	}
	data, err := core.ParseEnvelope(raw)
	if err != nil {
		return ValidateResult{}, core.Receipt{}, err
	}
	var payload struct {
		Result  ValidateResult `json:"result"`
		Receipt core.Receipt   `json:"receipt"`
	}
	if err = json.Unmarshal(data, &payload); err != nil {
		return ValidateResult{}, core.Receipt{}, fmt.Errorf("apis: 身份证号校验响应解析失败：%w", err)
	}
	return payload.Result, payload.Receipt, nil
}

// Parse - 解析 18 位居民身份证号（每次计 1）；校验失败返回 *apis.Error（INVALID_ARGUMENT）。
/**
 * @param ctx context.Context - 调用上下文
 * @param idCard string - 18 位居民身份证号
 * @param requestId ...string - 可选调用级幂等键
 * @return ParseResult - 出生日期 / 性别 / 年龄 / 户籍行政区划（脱敏号码）
 * @return core.Receipt - 计量回执
 * @return error - 业务拒绝为 *apis.Error（INVALID_ARGUMENT / QUOTA_EXCEEDED 等）
 * @example：
 * 	res, receipt, err := lic.Apis.IDCard.Parse(ctx, "340102199001010015")
 */
func (this *Resource) Parse(ctx context.Context, idCard string, requestId ...string) (ParseResult, core.Receipt, error) {

	body, err := json.Marshal(idCardBody{IDCard: idCard})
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
		return ParseResult{}, core.Receipt{}, fmt.Errorf("apis: 身份证号解析响应解析失败：%w", err)
	}
	return payload.Result, payload.Receipt, nil
}
