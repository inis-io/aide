package protocol

import (
	"encoding/json"
	"errors"
)

// 主题授权清单（ThemeTicket）契约镜像（08 设计方案 §6.7 / 08-1 R4）。
//
// 与 licen-hub `app/common/sign/ticket.go` 逐字段、逐顺序对应：
// 字段顺序即 JSON 序列化顺序与签名字节序，新增字段只允许追加到末尾，
// 禁止插入、重排或改名（历史清单验签因此保持兼容）。
//
// 验签纪律：优先使用信封中 payload 的**原始字节**验签（不重新序列化），
// 避免未知字段或键序差异导致签名失配。

// ThemeTicketPackage - 主题包描述（package.signature 复用发布物 ArtifactPayload 签名）
type ThemeTicketPackage struct {
	FileName   string `json:"fileName"`
	Url        string `json:"url"`
	Size       int64  `json:"size"`
	Sha256     string `json:"sha256"`
	Signature  string `json:"signature"`
	KeyVersion string `json:"keyVersion"`
}

// ThemeTicketGrant - 站点权益
type ThemeTicketGrant struct {
	Mode      string `json:"mode"`
	Source    string `json:"source"`
	ExpiresAt int64  `json:"expiresAt"`
}

// ThemeTicketPolicy - 宿主策略
type ThemeTicketPolicy struct {
	Force bool `json:"force"`
}

// ThemeTicketPayload - 主题授权清单载荷
type ThemeTicketPayload struct {
	ProjectId        int                `json:"projectId"`
	LicenseNo        string             `json:"licenseNo"`
	InstanceId       int                `json:"instanceId"`
	ThemeNo          string             `json:"themeNo"`
	ThemeCode        string             `json:"themeCode"`
	Version          string             `json:"version"`
	Spec             string             `json:"spec"`
	HostRange        string             `json:"hostRange"`
	Package          ThemeTicketPackage `json:"package"`
	Grant            ThemeTicketGrant   `json:"grant"`
	Policy           ThemeTicketPolicy  `json:"policy"`
	ChangelogSummary string             `json:"changelogSummary"`
	IssuedAt         int64              `json:"issuedAt"`
	KeyVersion       string             `json:"keyVersion"`
	Nonce            string             `json:"nonce"`
}

// ThemeTicketEnvelope - 主题授权清单信封（payload 保留原始字节，验签基于原文）
type ThemeTicketEnvelope struct {
	Payload    json.RawMessage `json:"payload"`
	Signature  string          `json:"signature"`
	KeyVersion string          `json:"keyVersion"`
}

// ErrThemeTicketInvalid - 清单格式或验签失败（模糊错误，不区分具体原因）。
var ErrThemeTicketInvalid = errors.New("theme ticket: 清单格式不合法或签名校验失败")

// MarshalThemeTicketPayload - 序列化清单载荷为 canonical JSON 待签名字节。
func MarshalThemeTicketPayload(payload ThemeTicketPayload) ([]byte, error) {
	return json.Marshal(payload)
}

// ParseThemeTicket - 解析清单信封并保留 payload 原文（不重序列化）。
func ParseThemeTicket(envelopeRaw []byte) (*ThemeTicketEnvelope, *ThemeTicketPayload, error) {
	var envelope ThemeTicketEnvelope
	if err := json.Unmarshal(envelopeRaw, &envelope); err != nil {
		return nil, nil, ErrThemeTicketInvalid
	}
	if len(envelope.Payload) == 0 || envelope.Signature == "" {
		return nil, nil, ErrThemeTicketInvalid
	}
	var payload ThemeTicketPayload
	if err := json.Unmarshal(envelope.Payload, &payload); err != nil {
		return nil, nil, ErrThemeTicketInvalid
	}
	return &envelope, &payload, nil
}

// VerifyThemeTicket - 用 release-key 公钥验证清单信封：基于 payload 原文验签。
// 返回解析后的载荷（供宿主核对 licenseNo/hostRange/grant 等业务字段）。
func VerifyThemeTicket(envelopeRaw []byte, publicKeyHex string) (*ThemeTicketPayload, *ThemeTicketEnvelope, error) {
	envelope, payload, err := ParseThemeTicket(envelopeRaw)
	if err != nil {
		return nil, nil, err
	}
	if publicKeyHex == "" {
		return nil, nil, ErrThemeTicketInvalid
	}
	if !VerifyPayload(envelope.Payload, envelope.Signature, publicKeyHex) {
		return nil, nil, ErrThemeTicketInvalid
	}
	return payload, envelope, nil
}
