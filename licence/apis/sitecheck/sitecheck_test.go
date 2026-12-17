package sitecheck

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

func TestSiteCheckRequestsAndResponses(t *testing.T) {
	doer := &fakeDoer{response: []byte(`{"code":0,"msg":"ok","data":{"result":{"url":"https://example.com/","finalUrl":"https://www.example.com/","ok":true,"statusCode":200,"statusText":"OK","latencyMs":120,"redirects":["https://www.example.com/"],"contentType":"text/html","server":"cloudflare","contentLength":-1,"protocol":"HTTP/2.0","tls":{"enabled":true,"valid":true,"version":"TLS 1.3","issuer":"Test CA","subject":"example.com","expiresAt":"2027-02-22T23:53:08Z","daysRemaining":67}},"receipt":{"requestId":"req_site","chargeMode":"free_quota","cacheHit":false,"quantity":1,"amount":0,"quotaRemaining":9,"balanceAfter":0,"serverTime":1786000000000}}}`)}
	resource := New(doer)
	result, receipt, err := resource.Check(context.Background(), "https://example.com/", "req_site")
	if err != nil || doer.path != checkPath || string(doer.body) != `{"url":"https://example.com/"}` ||
		!result.OK || result.StatusCode != 200 || result.LatencyMs != 120 || len(result.Redirects) != 1 ||
		result.TLS == nil || !result.TLS.Valid || result.TLS.Version != "TLS 1.3" || result.TLS.DaysRemaining != 67 ||
		receipt.RequestId != "req_site" {
		t.Fatalf("Check 不符：%+v %+v %s %v", result, receipt, doer.body, err)
	}
}
