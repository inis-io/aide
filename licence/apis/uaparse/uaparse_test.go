package uaparse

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

func TestUAParseRequestsAndResponses(t *testing.T) {
	doer := &fakeDoer{response: []byte(`{"code":0,"msg":"ok","data":{"result":{"ua":"Mozilla/5.0 Chrome/126.0.0.0","browser":{"name":"Chrome","version":"126.0.0.0"},"os":{"name":"Windows","version":"10"},"engine":{"name":"AppleWebKit","version":"537.36"},"platform":"Windows","mobile":false,"bot":false},"receipt":{"requestId":"req_ua","chargeMode":"free_quota","cacheHit":false,"quantity":1,"amount":0,"quotaRemaining":9,"balanceAfter":0,"serverTime":1786000000000}}}`)}
	resource := New(doer)
	result, receipt, err := resource.Parse(context.Background(), "Mozilla/5.0 Chrome/126.0.0.0", "req_ua")
	if err != nil || doer.path != parsePath || string(doer.body) != `{"ua":"Mozilla/5.0 Chrome/126.0.0.0"}` ||
		result.Browser.Name != "Chrome" || result.OS.Name != "Windows" || result.Engine.Name != "AppleWebKit" ||
		result.Platform != "Windows" || result.Mobile || result.Bot || receipt.RequestId != "req_ua" {
		t.Fatalf("Parse 不符：%+v %+v %s %v", result, receipt, doer.body, err)
	}
}
