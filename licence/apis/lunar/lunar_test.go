package lunar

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

func TestLunarRequestsAndResponses(t *testing.T) {
	doer := &fakeDoer{}
	resource := New(doer)
	ctx := context.Background()
	receipt := `"receipt":{"requestId":"req_lunar","chargeMode":"free_quota","cacheHit":false,"quantity":1,"amount":0,"quotaRemaining":9,"balanceAfter":0,"serverTime":1786000000000}`

	doer.response = []byte(`{"code":0,"msg":"ok","data":{"result":{"solar":{"date":"2026-02-17","year":2026,"month":2,"day":17,"weekday":2,"weekdayName":"周二"},"lunar":{"year":2026,"month":1,"day":1,"monthName":"正月","dayName":"初一","isLeapMonth":false,"yearGanZhi":"丙午","zodiac":"马","dayGanZhi":"甲子"}},` + receipt + `}}`)
	convert, gotReceipt, err := resource.Convert(ctx, ConvertInput{Date: "2026-02-17"}, "req_lunar")
	if err != nil || doer.path != convertPath || string(doer.body) != `{"date":"2026-02-17"}` ||
		convert.Solar.Date != "2026-02-17" || convert.Lunar.MonthName != "正月" || convert.Lunar.YearGanZhi != "丙午" ||
		gotReceipt.RequestId != "req_lunar" {
		t.Fatalf("Convert 不符：%+v %s %v", convert, doer.body, err)
	}

	doer.response = []byte(`{"code":0,"msg":"ok","data":{"result":{"solar":{"date":"2025-07-25","year":2025,"month":7,"day":25,"weekday":5,"weekdayName":"周五"},"lunar":{"year":2025,"month":6,"day":1,"monthName":"闰六月","dayName":"初一","isLeapMonth":true,"yearGanZhi":"乙巳","zodiac":"蛇","dayGanZhi":"乙未"}},` + receipt + `}}`)
	leap, _, err := resource.Convert(ctx, ConvertInput{LunarYear: 2025, LunarMonth: 6, LunarDay: 1, IsLeapMonth: true})
	if err != nil || string(doer.body) != `{"lunarYear":2025,"lunarMonth":6,"lunarDay":1,"isLeapMonth":true}` ||
		leap.Solar.Date != "2025-07-25" || !leap.Lunar.IsLeapMonth || leap.Lunar.MonthName != "闰六月" {
		t.Fatalf("Convert 闰月不符：%+v %s %v", leap, doer.body, err)
	}

	doer.response = []byte(`{"code":0,"msg":"ok","data":{"result":{"solar":{"date":"2025-02-03","year":2025,"month":2,"day":3,"weekday":1,"weekdayName":"周一"},"lunar":{"year":2025,"month":1,"day":6,"monthName":"正月","dayName":"初六","isLeapMonth":false,"yearGanZhi":"乙巳","zodiac":"蛇","dayGanZhi":"癸卯"},"solarTerm":"立春","lunarFestivals":["春节"]},` + receipt + `}}`)
	day, _, err := resource.Day(ctx, "2025-02-03")
	if err != nil || doer.path != dayPath || string(doer.body) != `{"date":"2025-02-03"}` ||
		day.SolarTerm != "立春" || len(day.LunarFestivals) != 1 || day.LunarFestivals[0] != "春节" {
		t.Fatalf("Day 不符：%+v %s %v", day, doer.body, err)
	}

	doer.response = []byte(`{"code":0,"msg":"ok","data":{"result":{"year":2025,"terms":[{"name":"小寒","date":"2025-01-05"},{"name":"立春","date":"2025-02-03"}]},` + receipt + `}}`)
	terms, _, err := resource.Terms(ctx, 2025)
	if err != nil || doer.path != termsPath || string(doer.body) != `{"year":2025}` ||
		terms.Year != 2025 || len(terms.Terms) != 2 || terms.Terms[1].Name != "立春" {
		t.Fatalf("Terms 不符：%+v %s %v", terms, doer.body, err)
	}
}
