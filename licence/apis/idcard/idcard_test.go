package idcard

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

func TestIDCardRequestsAndResponses(t *testing.T) {
	doer := &fakeDoer{}
	resource := New(doer)
	ctx := context.Background()
	receipt := `"receipt":{"requestId":"req_id","chargeMode":"free_quota","cacheHit":false,"quantity":1,"amount":0,"quotaRemaining":9,"balanceAfter":0,"serverTime":1786000000000}`

	doer.response = []byte(`{"code":0,"msg":"ok","data":{"result":{"masked":"340********0014","valid":true},` + receipt + `}}`)
	validation, gotReceipt, err := resource.Validate(ctx, "340102199001010014", "req_id")
	if err != nil || doer.path != validatePath || string(doer.body) != `{"idCard":"340102199001010014"}` ||
		!validation.Valid || validation.Masked != "340********0014" || gotReceipt.RequestId != "req_id" {
		t.Fatalf("Validate 不符：%+v %s %v", validation, doer.body, err)
	}

	doer.response = []byte(`{"code":0,"msg":"ok","data":{"result":{"masked":"340********0014","birthDate":"1990-01-01","age":36,"gender":"male","genderName":"男","sequenceCode":"001","checkCode":"4","regionCode":"340102","regionName":"瑶海区","regionPath":["安徽省","合肥市","瑶海区"]},` + receipt + `}}`)
	parsed, _, err := resource.Parse(ctx, "340102199001010014")
	if err != nil || doer.path != parsePath || parsed.BirthDate != "1990-01-01" || parsed.Gender != "male" ||
		parsed.GenderName != "男" || parsed.RegionName != "瑶海区" || len(parsed.RegionPath) != 3 {
		t.Fatalf("Parse 不符：%+v %v", parsed, err)
	}
}
