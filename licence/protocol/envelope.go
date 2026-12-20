// 许可证签发与验签（平台契约镜像层的一部分）。
// 信封格式 v1 与签名规则需与平台侧保持一致，见 licen-hub docs/md/license-core/许可证运行面接口契约.md 第 6 节。
package protocol

import "encoding/json"

// Algorithm - 签名算法标识（固定 Ed25519）
const Algorithm = "Ed25519"

// EnvelopeVersion - 信封结构版本
const EnvelopeVersion = 1

const (
	BindingPolicySingle = "single"
	BindingPolicySeats  = "seats"
)

// Binding - 载荷绑定信息（实例/指纹/域名）
type Binding struct {
	Type  string `json:"type"`
	Value string `json:"value"`
}

// Payload - 许可证签发载荷
//
// 字段顺序即 JSON 序列化顺序，直接决定签名内容：
// 新增字段只允许追加到末尾，禁止插入或调整既有字段顺序，否则历史签名全部失效。
// userId/projectId/instanceId 使用业务编号（USR-/PRJ-/INS-），不暴露数据库自增 id。
// 四个期限字段为 RFC3339 字符串，空串表示不限制（validUntil 空 = 永久授权）。
// Entitlements 为统一权益表：键为项目模块编码，值为原生 bool / number（整数或小数），
// 由 encoding/json 解析进 any 后数值一律为 float64；整数配额超出 2^53 时有精度损失
// （配额场景不可及，不做补偿）。
type Payload struct {
	LicenseId        string         `json:"licenseId"`
	UserId           string         `json:"userId"`
	ProjectId        string         `json:"projectId"`
	InstanceId       string         `json:"instanceId"`
	Environment      string         `json:"environment"`
	ValidFrom        string         `json:"validFrom"`
	ValidUntil       string         `json:"validUntil"`
	MaintenanceUntil string         `json:"maintenanceUntil"`
	UpgradeUntil     string         `json:"upgradeUntil"`
	GraceDays        int            `json:"graceDays"`
	VersionRange     string         `json:"versionRange"`
	Entitlements     map[string]any `json:"entitlements"`
	Binding          *Binding       `json:"binding"`
	IssuedAt         string         `json:"issuedAt"`
	KeyVersion       string         `json:"keyVersion"`
	Nonce            string         `json:"nonce"`
	// BindingPolicy - 绑定策略：single（单机）或 seats（多机席位）
	BindingPolicy string `json:"bindingPolicy"`
	// SeatLimit - 席位上限；single 固定为 1，seats 至少为 2
	SeatLimit int `json:"seatLimit"`
	// Plan - 当前生效付费套餐快照（购买/升级/续费支付成功后由平台追加签发；
	// nil = 免费授权/无套餐。omitempty 保证存量载荷（无该字段）canonical 字节不变，golden 向量不受追加影响）
	Plan *PayloadPlan `json:"plan,omitempty"`
	// BasePlan - 项目免费标准版快照；套餐到期后由新 SDK 切换为该权益。
	BasePlan *PayloadBasePlan `json:"basePlan,omitempty"`
}

// PayloadPlan - 载荷套餐快照（字段顺序即签名内容，同样只许追加）
type PayloadPlan struct {
	// Code - 套餐编码
	Code string `json:"code"`
	// Name - 套餐名称
	Name string `json:"name"`
	// Billing - 计费周期（monthly / yearly / buyout）
	Billing string `json:"billing"`
	// Kind - 套餐类型（trial / subscription / buyout）
	Kind string `json:"kind,omitempty"`
	// ValidFrom - 当前连续付费周期起点
	ValidFrom string `json:"validFrom,omitempty"`
	// ValidUntil - 套餐到期时间（空串 = 不限期）
	ValidUntil string `json:"validUntil,omitempty"`
	// GraceDays - 套餐到期宽限天数
	GraceDays int `json:"graceDays,omitempty"`
}

// normalizePayload - 为历史无席位字段信封补齐 single/1 解释。
func normalizePayload(payload *Payload) {
	if payload.BindingPolicy == "" {
		payload.BindingPolicy = BindingPolicySingle
	}
	if payload.SeatLimit <= 0 {
		payload.SeatLimit = 1
	}
}

// Envelope - 签名信封（下发给客户端的完整许可证文件结构）
type Envelope struct {
	Version   int     `json:"version"`
	Algorithm string  `json:"algorithm"`
	Payload   Payload `json:"payload"`
	// Signature - 对 MarshalPayload(Payload) 字节的 Ed25519 签名（hex 编码）
	Signature string `json:"signature"`
}

// MarshalPayload - 序列化载荷为待签名字节
// 结构体字段顺序稳定，map 字段（entitlements）由 encoding/json 按键名排序，
// 同一载荷任意时刻序列化结果字节一致，验签方可复现。
func MarshalPayload(payload Payload) ([]byte, error) {
	return json.Marshal(payload)
}

// ParseEnvelope - 解析信封 JSON，同时返回载荷原始字节
// 验签必须基于载荷原文（而非重序列化）：平台只追加新字段时，
// 旧版 SDK 重序列化会丢失未知字段导致验签失败，原文验签天然兼容。
func ParseEnvelope(data []byte) (envelope Envelope, rawPayload []byte, err error) {

	var raw struct {
		Version   int             `json:"version"`
		Algorithm string          `json:"algorithm"`
		Payload   json.RawMessage `json:"payload"`
		Signature string          `json:"signature"`
	}
	if err = json.Unmarshal(data, &raw); err != nil {
		return Envelope{}, nil, err
	}
	if err = json.Unmarshal(raw.Payload, &envelope.Payload); err != nil {
		return Envelope{}, nil, err
	}
	normalizePayload(&envelope.Payload)
	envelope.Version = raw.Version
	envelope.Algorithm = raw.Algorithm
	envelope.Signature = raw.Signature
	return envelope, raw.Payload, nil
}
