package phone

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

func TestPhoneRequestsAndResponses(t *testing.T) {
	doer := &fakeDoer{response: []byte(`{"code":0,"msg":"ok","data":{"result":{"phoneMasked":"138****8000","prefix":"1380013","province":"北京","city":"北京","zipCode":"100000","areaCode":"010","carrier":"中国移动","carrierCode":1},"receipt":{"requestId":"req_phone","chargeMode":"free_quota","cacheHit":false,"quantity":1,"amount":0,"quotaRemaining":9,"balanceAfter":0,"serverTime":1786000000000}}}`)}
	resource := New(doer)
	result, receipt, err := resource.Lookup(context.Background(), "+86 138-0013-8000", "req_phone")
	if err != nil || doer.path != lookupPath || string(doer.body) != `{"phone":"+86 138-0013-8000"}` ||
		result.PhoneMasked != "138****8000" || result.Prefix != "1380013" || result.Province != "北京" ||
		result.Carrier != "中国移动" || result.CarrierCode != 1 || receipt.RequestId != "req_phone" {
		t.Fatalf("Lookup 不符：%+v %+v %s %v", result, receipt, doer.body, err)
	}
}
