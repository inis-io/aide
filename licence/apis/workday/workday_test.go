package workday

import (
	"context"
	"strings"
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

func TestWorkdayRequestsAndResponses(t *testing.T) {
	doer := &fakeDoer{}
	resource := New(doer)
	ctx := context.Background()
	receipt := `"receipt":{"requestId":"req_wd","chargeMode":"free_quota","cacheHit":false,"quantity":1,"amount":0,"quotaRemaining":9,"balanceAfter":0,"serverTime":1786000000000}`

	doer.response = []byte(`{"code":0,"msg":"ok","data":{"result":{"date":"2027-01-01","year":2027,"weekday":5,"isWorkday":false,"isHoliday":true,"isWeekend":false,"name":"元旦"},` + receipt + `}}`)
	result, gotReceipt, err := resource.Check(ctx, "2027-01-01", "req_wd")
	if err != nil {
		t.Fatalf("Check 失败：%v", err)
	}
	if doer.method != "POST" || doer.path != checkPath || doer.requestId != "req_wd" || string(doer.body) != `{"date":"2027-01-01"}` {
		t.Fatalf("Check 请求构造不符：%s %s %s %s", doer.method, doer.path, doer.body, doer.requestId)
	}
	if result.Year != 2027 || result.Weekday != 5 || result.IsWorkday || !result.IsHoliday || result.Name != "元旦" ||
		gotReceipt.RequestId != "req_wd" || gotReceipt.Quantity != 1 {
		t.Fatalf("Check 结果不符：%+v / %+v", result, gotReceipt)
	}

	doer.response = []byte(`{"code":0,"msg":"ok","data":{"result":{"date":"2027-01-01","resultDate":"2027-01-04"},` + receipt + `}}`)
	next, _, err := resource.Next(ctx, "2027-01-01", false)
	if err != nil || doer.path != nextPath || string(doer.body) != `{"date":"2027-01-01","includeSelf":false}` ||
		next.ResultDate != "2027-01-04" {
		t.Fatalf("Next 不符：%+v %s %v", next, doer.body, err)
	}

	doer.response = []byte(`{"code":0,"msg":"ok","data":{"result":{"date":"2027-01-01","days":5,"resultDate":"2027-01-08"},` + receipt + `}}`)
	added, _, err := resource.Add(ctx, "2027-01-01", 5)
	if err != nil || doer.path != addPath || string(doer.body) != `{"date":"2027-01-01","days":5}` ||
		added.Days != 5 || added.ResultDate != "2027-01-08" {
		t.Fatalf("Add 不符：%+v %s %v", added, doer.body, err)
	}

	doer.response = []byte(`{"code":0,"msg":"ok","data":{"result":{"startDate":"2027-01-01","endDate":"2027-01-31","days":31,"workdays":20,"restDays":11},` + receipt + `}}`)
	diff, gotReceipt, err := resource.Diff(ctx, "2027-01-01", "2027-01-31")
	if err != nil || doer.path != diffPath || string(doer.body) != `{"startDate":"2027-01-01","endDate":"2027-01-31"}` ||
		diff.Workdays != 20 || diff.RestDays != 11 || gotReceipt.Quantity != 1 {
		t.Fatalf("Diff 不符：%+v / %+v %s %v", diff, gotReceipt, doer.body, err)
	}
	if len(doer.requestId) != 36 || !strings.HasPrefix(doer.requestId, "req_") {
		t.Fatalf("缺省幂等键不符：%q", doer.requestId)
	}
}
