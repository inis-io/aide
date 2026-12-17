package country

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

func TestCountryRequestsAndResponses(t *testing.T) {
	doer := &fakeDoer{}
	resource := New(doer)
	ctx := context.Background()
	receipt := `"receipt":{"requestId":"req_country","chargeMode":"free_quota","cacheHit":false,"quantity":1,"amount":0,"quotaRemaining":9,"balanceAfter":0,"serverTime":1786000000000}`

	doer.response = []byte(`{"code":0,"msg":"ok","data":{"result":{"alpha2":"CN","alpha3":"CHN","numeric":"156","name":"China","nameZh":"中国","native":"中国","capital":"Beijing","continent":"AS","continentName":"亚洲","phoneCode":"+86","currencies":["CNY"],"languages":["zh"]},` + receipt + `}}`)
	country, gotReceipt, err := resource.Lookup(ctx, "CN", "req_country")
	if err != nil || doer.path != lookupPath || string(doer.body) != `{"code":"CN"}` ||
		country.Alpha2 != "CN" || country.NameZh != "中国" || country.PhoneCode != "+86" || country.Capital != "Beijing" ||
		gotReceipt.RequestId != "req_country" {
		t.Fatalf("Lookup 不符：%+v %s %v", country, doer.body, err)
	}

	doer.response = []byte(`{"code":0,"msg":"ok","data":{"result":{"keyword":"日本","total":1,"truncated":false,"countries":[{"alpha2":"JP","alpha3":"JPN","numeric":"392","name":"Japan","nameZh":"日本","native":"日本","capital":"Tokyo","continent":"AS","continentName":"亚洲","phoneCode":"+81","currencies":["JPY"],"languages":["ja"]}]},` + receipt + `}}`)
	search, _, err := resource.Search(ctx, SearchInput{Keyword: "日本", Limit: 5})
	if err != nil || doer.path != searchPath || string(doer.body) != `{"keyword":"日本","limit":5}` ||
		search.Total != 1 || len(search.Countries) != 1 || search.Countries[0].Alpha2 != "JP" {
		t.Fatalf("Search 不符：%+v %s %v", search, doer.body, err)
	}

	doer.response = []byte(`{"code":0,"msg":"ok","data":{"result":{"continent":"AS","total":1,"countries":[{"alpha2":"CN","alpha3":"CHN","numeric":"156","name":"China","nameZh":"中国","native":"中国","capital":"Beijing","continent":"AS","continentName":"亚洲","phoneCode":"+86","currencies":["CNY"],"languages":["zh"]}]},` + receipt + `}}`)
	list, _, err := resource.List(ctx, "亚洲")
	if err != nil || doer.path != listPath || string(doer.body) != `{"continent":"亚洲"}` ||
		list.Continent != "AS" || list.Total != 1 || len(list.Countries) != 1 || list.Countries[0].Alpha2 != "CN" {
		t.Fatalf("List 不符：%+v %s %v", list, doer.body, err)
	}
}
