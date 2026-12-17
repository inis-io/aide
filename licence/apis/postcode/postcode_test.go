package postcode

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

func TestPostcodeRequestsAndResponses(t *testing.T) {
	doer := &fakeDoer{}
	resource := New(doer)
	ctx := context.Background()
	receipt := `"receipt":{"requestId":"req_pc","chargeMode":"free_quota","cacheHit":false,"quantity":1,"amount":0,"quotaRemaining":9,"balanceAfter":0,"serverTime":1786000000000}`

	doer.response = []byte(`{"code":0,"msg":"ok","data":{"result":{"postcode":"230011","regions":[{"adcode":"340102","province":"安徽省","city":"合肥市","district":"瑶海区","postcode":"230011","pinyin":"yao hai"}]},` + receipt + `}}`)
	lookup, gotReceipt, err := resource.Lookup(ctx, "230011", "req_pc")
	if err != nil || doer.path != lookupPath || string(doer.body) != `{"postcode":"230011"}` ||
		lookup.Postcode != "230011" || len(lookup.Regions) != 1 || lookup.Regions[0].District != "瑶海区" ||
		gotReceipt.RequestId != "req_pc" {
		t.Fatalf("Lookup 不符：%+v %s %v", lookup, doer.body, err)
	}

	doer.response = []byte(`{"code":0,"msg":"ok","data":{"result":{"adcode":"340102","province":"安徽省","city":"合肥市","district":"瑶海区","postcode":"230011","pinyin":"yao hai"},` + receipt + `}}`)
	entry, _, err := resource.Adcode(ctx, "340102000000")
	if err != nil || doer.path != adcodePath || string(doer.body) != `{"adcode":"340102000000"}` ||
		entry.Adcode != "340102" || entry.Postcode != "230011" {
		t.Fatalf("Adcode 不符：%+v %s %v", entry, doer.body, err)
	}

	doer.response = []byte(`{"code":0,"msg":"ok","data":{"result":{"keyword":"yaohai","truncated":true,"entries":[{"adcode":"340102","province":"安徽省","city":"合肥市","district":"瑶海区","postcode":"230011","pinyin":"yao hai"}]},` + receipt + `}}`)
	search, _, err := resource.Search(ctx, SearchInput{Keyword: "yaohai", Limit: 1})
	if err != nil || doer.path != searchPath || string(doer.body) != `{"keyword":"yaohai","limit":1}` ||
		!search.Truncated || len(search.Entries) != 1 || search.Entries[0].Adcode != "340102" {
		t.Fatalf("Search 不符：%+v %s %v", search, doer.body, err)
	}
}
