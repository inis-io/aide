package protocol

import (
	"encoding/hex"
	"encoding/json"
	"testing"
)

// TestThemeTicketSignVerify - 清单载荷签发/验签往返与篡改拒绝（原文验签语义）。
func TestThemeTicketSignVerify(t *testing.T) {
	seed, publicKey, err := GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	payload := ThemeTicketPayload{
		ProjectId: 7, LicenseNo: "LIC-2026-000001", InstanceId: 3,
		ThemeNo: "THM-2026-000001", ThemeCode: "aurora", Version: "1.2.0",
		Spec: "spa-v1", HostRange: ">=5.0.0 <6.0.0",
		Package: ThemeTicketPackage{
			FileName: "aurora-1.2.0.zip", Url: "/api/v1/themes/download?versionNo=THV-2026-000001",
			Size: 1024, Sha256: "abc", Signature: "sig", KeyVersion: "release-key-2026-02",
		},
		Grant:    ThemeTicketGrant{Mode: "full", Source: "free"},
		Policy:   ThemeTicketPolicy{Force: false},
		IssuedAt: 1, KeyVersion: "release-key-2026-02", Nonce: "N1",
	}
	raw, err := MarshalThemeTicketPayload(payload)
	if err != nil {
		t.Fatal(err)
	}
	signature, err := SignPayload(raw, seed)
	if err != nil {
		t.Fatal(err)
	}
	envelopeRaw, err := json.Marshal(ThemeTicketEnvelope{
		Payload: raw, Signature: signature, KeyVersion: "release-key-2026-02",
	})
	if err != nil {
		t.Fatal(err)
	}

	parsed, _, err := VerifyThemeTicket(envelopeRaw, hex.EncodeToString(publicKey))
	if err != nil {
		t.Fatalf("验签应通过：%v", err)
	}
	if parsed.ThemeCode != "aurora" || parsed.Grant.Mode != "full" || parsed.Package.Sha256 != "abc" {
		t.Fatalf("载荷字段解析不一致：%+v", parsed)
	}

	// 篡改载荷（version 改名）→ 必须拒绝
	var tampered map[string]any
	_ = json.Unmarshal(raw, &tampered)
	tampered["version"] = "9.9.9"
	tamperedRaw, _ := json.Marshal(tampered)
	badEnvelope, _ := json.Marshal(ThemeTicketEnvelope{Payload: tamperedRaw, Signature: signature})
	if _, _, err := VerifyThemeTicket(badEnvelope, hex.EncodeToString(publicKey)); err == nil {
		t.Fatal("篡改载荷后验签必须失败")
	}

	// 空公钥/坏信封 → 同一模糊错误
	if _, _, err := VerifyThemeTicket(envelopeRaw, ""); err != ErrThemeTicketInvalid {
		t.Fatalf("空公钥应返回 ErrThemeTicketInvalid，实际 %v", err)
	}
	if _, _, err := VerifyThemeTicket([]byte("{"), hex.EncodeToString(publicKey)); err != ErrThemeTicketInvalid {
		t.Fatalf("坏信封应返回 ErrThemeTicketInvalid，实际 %v", err)
	}
}
