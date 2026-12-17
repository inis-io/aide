package oauth

import (
	"context"
	"encoding/json"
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

func TestOAuthRequestsAndResponses(t *testing.T) {
	doer := &fakeDoer{}
	resource := New(doer)
	ctx := context.Background()
	receipt := `"receipt":{"requestId":"req_oauth","chargeMode":"free_quota","cacheHit":false,"quantity":1,"amount":0,"quotaRemaining":9,"balanceAfter":0,"serverTime":1786000000000}`

	doer.response = []byte(`{"code":0,"msg":"ok","data":{"result":{"providers":[{"provider":"qq","name":"QQ","enabled":true,"configured":true,"available":true,"supportsUnionId":true,"scopes":["get_user_info"]}]},` + receipt + `}}`)
	providers, gotReceipt, err := resource.Providers(ctx, "req_oauth")
	if err != nil || doer.method != "POST" || doer.path != providersPath || string(doer.body) != "{}" ||
		len(providers.Providers) != 1 || providers.Providers[0].Provider != ProviderQQ ||
		!providers.Providers[0].Available || gotReceipt.RequestId != "req_oauth" {
		t.Fatalf("Providers 不符：%+v %+v %s %v", providers, gotReceipt, doer.body, err)
	}

	doer.response = []byte(`{"code":0,"msg":"ok","data":{"result":{"authorizeUrl":"https://graph.qq.com/oauth2.0/authorize?state=st1","state":"st1","expiresAt":1786000000000},` + receipt + `}}`)
	auth, _, err := resource.Authorize(ctx, AuthorizeInput{
		Provider: ProviderQQ, RedirectUri: "https://app.example.com/cb", State: "customer-state",
	}, "req_oauth")
	if err != nil || doer.path != authorizePath || auth.State != "st1" || auth.ExpiresAt != 1786000000000 {
		t.Fatalf("Authorize 不符：%+v %s %v", auth, doer.body, err)
	}
	var authBody map[string]any
	if err = json.Unmarshal(doer.body, &authBody); err != nil || authBody["provider"] != "qq" ||
		authBody["redirectUri"] != "https://app.example.com/cb" || authBody["state"] != "customer-state" {
		t.Fatalf("Authorize 请求体不符：%s / %v", doer.body, err)
	}

	doer.response = []byte(`{"code":0,"msg":"ok","data":{"result":{"provider":"qq","openId":"QQ-OPENID","unionId":"QQ-UNION","nickname":"测试用户","avatarUrl":"http://avatar","gender":"male","province":"浙江","city":"杭州"},` + receipt + `}}`)
	profile, _, err := resource.Exchange(ctx, "ticket-1234567890abcdef", "req_oauth")
	if err != nil || doer.path != exchangePath || profile.Provider != "qq" || profile.OpenId != "QQ-OPENID" ||
		profile.UnionId != "QQ-UNION" || profile.Nickname != "测试用户" || profile.Gender != "male" {
		t.Fatalf("Exchange 不符：%+v %s %v", profile, doer.body, err)
	}
	if string(doer.body) != `{"ticket":"ticket-1234567890abcdef"}` {
		t.Fatalf("Exchange 请求体不符：%s", doer.body)
	}
}
