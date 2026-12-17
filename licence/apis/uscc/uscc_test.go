package uscc

import (
	"context"
	"testing"
)

type fakeDoer struct {
	calls     int
	method    string
	path      string
	body      []byte
	requestId string
	response  []byte
	err       error
}

func (this *fakeDoer) Do(ctx context.Context, method string, path string, body []byte, requestId string) ([]byte, error) {
	this.calls++
	this.method, this.path, this.body, this.requestId = method, path, body, requestId
	if this.err != nil {
		return nil, this.err
	}
	return this.response, nil
}

func TestUSCCRequestsAndResponses(t *testing.T) {
	doer := &fakeDoer{}
	resource := New(doer)
	ctx := context.Background()
	receipt := `"receipt":{"requestId":"req_uscc","chargeMode":"free_quota","cacheHit":false,"quantity":1,"amount":0,"quotaRemaining":9,"balanceAfter":0,"serverTime":1786000000000}`

	doer.response = []byte(`{"code":0,"msg":"ok","data":{"result":{"code":"91340102MA2ABCDE1T","valid":true},` + receipt + `}}`)
	validation, gotReceipt, err := resource.Validate(ctx, "91340102MA2ABCDE1T", "req_uscc")
	if err != nil || doer.path != validatePath || string(doer.body) != `{"code":"91340102MA2ABCDE1T"}` ||
		!validation.Valid || validation.Code != "91340102MA2ABCDE1T" || gotReceipt.RequestId != "req_uscc" {
		t.Fatalf("Validate 不符：%+v %s %v", validation, doer.body, err)
	}

	doer.response = []byte(`{"code":0,"msg":"ok","data":{"result":{"code":"91340102MA2ABCDE1T","registrationAuthority":"9","registrationAuthorityName":"工商","entityType":"1","entityTypeName":"企业","administrativeDivisionCode":"340102","administrativeDivision":"瑶海区","regionPath":["安徽省","合肥市","瑶海区"],"organizationCode":"MA2ABCDE1","checkCode":"T"},` + receipt + `}}`)
	parsed, _, err := resource.Parse(ctx, "91340102MA2ABCDE1T")
	if err != nil || doer.path != parsePath || parsed.RegistrationAuthority != "9" ||
		parsed.RegistrationAuthorityName != "工商" || parsed.EntityTypeName != "企业" ||
		len(parsed.RegionPath) != 3 || parsed.OrganizationCode != "MA2ABCDE1" || parsed.CheckCode != "T" {
		t.Fatalf("Parse 不符：%+v %v", parsed, err)
	}
}
