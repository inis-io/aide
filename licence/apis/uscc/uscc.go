// Package uscc - API 商城「统一社会信用代码校验解析」能力子包（线网能力编码 uscc-validate）。
//
// 能力子包约定：每个能力一个子包，包内暴露 Resource（挂载在 apis.Client 的 USCC 字段上）
// 与能力专属类型；共享件（Doer/Error/Receipt/信封解析/幂等键）一律来自 apis/core。
//
// 两个动作（单计量，每次计 1）：
//   - Validate：校验 18 位统一社会信用代码格式与校验码（非法输入返回 valid=false + reason）；
//   - Parse：校验通过后解析登记管理部门、机构类别、行政区划（结合 cn-region 数据返回行政路径）、
//     组织机构代码与校验码；校验失败返回 *apis.Error（INVALID_ARGUMENT，不计量不收费）。
package uscc

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"

	"github.com/inis-io/aide/licence/apis/core"
)

const (
	// validatePath - 校验路径（protocol-matrix.yaml 的 USCC.Validate 行）。
	validatePath = "/api/v1/apis/uscc-validate/validate"
	// parsePath - 解析路径（protocol-matrix.yaml 的 USCC.Parse 行）。
	parsePath = "/api/v1/apis/uscc-validate/parse"
)

// ValidateResult - 校验结果。
type ValidateResult struct {
	// Code - 归一化后的代码（去空白并转大写）
	Code string `json:"code"`
	// Valid - 是否合法
	Valid bool `json:"valid"`
	// Reason - 非法原因（合法时为空串）
	Reason string `json:"reason,omitempty"`
}

// ParseResult - 解析结果。
type ParseResult struct {
	// Code - 归一化后的 18 位统一社会信用代码
	Code string `json:"code"`
	// RegistrationAuthority - 登记管理部门代码（第 1 位）
	RegistrationAuthority string `json:"registrationAuthority"`
	// RegistrationAuthorityName - 登记管理部门名称
	RegistrationAuthorityName string `json:"registrationAuthorityName"`
	// EntityType - 机构类别代码（第 2 位）
	EntityType string `json:"entityType"`
	// EntityTypeName - 机构类别名称（未收录组合为空串）
	EntityTypeName string `json:"entityTypeName,omitempty"`
	// AdministrativeDivisionCode - 行政区划代码（第 3~8 位，6 位县级码）
	AdministrativeDivisionCode string `json:"administrativeDivisionCode"`
	// AdministrativeDivision - 行政区划名称（结合 cn-region 数据解析，未命中为空串）
	AdministrativeDivision string `json:"administrativeDivision"`
	// RegionPath - 完整行政路径（省 → … → 县级，未命中为空数组）
	RegionPath []string `json:"regionPath"`
	// OrganizationCode - 组织机构代码（第 9~17 位，9 位）
	OrganizationCode string `json:"organizationCode"`
	// CheckCode - 校验码（第 18 位）
	CheckCode string `json:"checkCode"`
}

type codeBody struct {
	Code string `json:"code"`
}

// Resource - 统一社会信用代码能力资源（由 apis 根包 Client 挂载为 lic.Apis.USCC）。
type Resource struct {
	// doer - 宿主注入的已认证调用能力
	doer core.Doer
}

// New - 创建统一社会信用代码能力资源（仅装配宿主调用能力，不发起网络请求）
func New(doer core.Doer) *Resource {
	return &Resource{doer: doer}
}

// Validate - 校验 18 位统一社会信用代码（每次计 1）。非法格式或校验码返回 valid=false + reason（仍为成功结果）。
/**
 * @param ctx context.Context - 调用上下文
 * @param code string - 18 位统一社会信用代码（大小写不敏感，服务端去空白并转大写）
 * @param requestId ...string - 可选调用级幂等键
 * @return ValidateResult - code / valid / reason
 * @return core.Receipt - 计量回执
 * @return error - 业务拒绝为 *apis.Error（INVALID_ARGUMENT / QUOTA_EXCEEDED 等）
 * @example：
 * 	res, receipt, err := lic.Apis.USCC.Validate(ctx, "91340102MA2ABCDE1T")
 */
func (this *Resource) Validate(ctx context.Context, code string, requestId ...string) (ValidateResult, core.Receipt, error) {

	body, err := json.Marshal(codeBody{Code: code})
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
		return ValidateResult{}, core.Receipt{}, fmt.Errorf("apis: 统一社会信用代码校验响应解析失败：%w", err)
	}
	return payload.Result, payload.Receipt, nil
}

// Parse - 解析统一社会信用代码（每次计 1）；校验失败返回 *apis.Error（INVALID_ARGUMENT）。
/**
 * @param ctx context.Context - 调用上下文
 * @param code string - 18 位统一社会信用代码
 * @param requestId ...string - 可选调用级幂等键
 * @return ParseResult - 登记管理部门 / 机构类别 / 行政区划与路径 / 组织机构代码 / 校验码
 * @return core.Receipt - 计量回执
 * @return error - 业务拒绝为 *apis.Error（INVALID_ARGUMENT / QUOTA_EXCEEDED 等）
 * @example：
 * 	res, receipt, err := lic.Apis.USCC.Parse(ctx, "91340102MA2ABCDE1T")
 */
func (this *Resource) Parse(ctx context.Context, code string, requestId ...string) (ParseResult, core.Receipt, error) {

	body, err := json.Marshal(codeBody{Code: code})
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
		return ParseResult{}, core.Receipt{}, fmt.Errorf("apis: 统一社会信用代码解析响应解析失败：%w", err)
	}
	return payload.Result, payload.Receipt, nil
}
