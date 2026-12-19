package runtime

import (
	"context"
	"encoding/json"
	"testing"
)

func TestStarContentReportDualLifecycle(t *testing.T) {
	runStarContentDual(t, func(t *testing.T, fake *starContentFake, client *Client) {
		reportNo, err := client.Star.SubmitContentReport(t.Context(), StarSubmitContentReportInput{
			OriginInstanceId: "INS-PEER-0001", ContentType: StarContentTypeMoment, RemoteContentId: "moment-9",
			Reason: "spam", Detail: "垃圾广告", Evidence: json.RawMessage(`{"localReportId":7}`), RequestId: "local-report-7",
		})
		if err != nil || reportNo != "SCR-TEST-0001" {
			t.Fatalf("SubmitContentReport reportNo=%q err=%v", reportNo, err)
		}
		body := fake.body("/api/v1/star/contents/report-submit")
		if body["originInstanceId"] != "INS-PEER-0001" || body["contentType"] != "moment" || body["remoteContentId"] != "moment-9" || body["reason"] != "spam" {
			t.Fatalf("举报定位字段不符: %+v", body)
		}
		starJSONEqual(t, body["evidence"], json.RawMessage(`{"localReportId":7}`))

		reports, err := client.Star.PullContentReports(t.Context())
		if err != nil || len(reports) != 1 {
			t.Fatalf("PullContentReports len=%d err=%v", len(reports), err)
		}
		row := reports[0]
		if row.ReportNo != reportNo || row.FromInstanceId != "INS-STAR-0001" || row.OriginInstanceId != "INS-PEER-0001" || row.ContentType != "moment" || row.Outcome != "upheld" {
			t.Fatalf("举报回传字段不符: %+v", row)
		}
		starJSONEqual(t, row.Evidence, json.RawMessage(`{"localReportId":7}`))
		if _, ok := fake.requests["/api/v1/star/contents/report-pull"]; !ok {
			t.Fatal("未调用举报拉取端点")
		}
	})
}

func TestStarContentReportValidation(t *testing.T) {
	client := &Client{options: Options{InstanceNo: "INS-STAR-0001"}}
	client.Star = &StarService{client: client}
	if _, err := client.Star.SubmitContentReport(context.Background(), StarSubmitContentReportInput{
		OriginInstanceId: "INS-PEER-0001", ContentType: "private", RemoteContentId: "1", Reason: "spam",
	}); err == nil {
		t.Fatal("非法内容类型必须在触网前拒绝")
	}
	if _, err := client.Star.SubmitContentReport(context.Background(), StarSubmitContentReportInput{
		OriginInstanceId: "INS-PEER-0001", ContentType: StarContentTypeMoment, RemoteContentId: "1", Reason: "spam",
		Evidence: json.RawMessage(`{`),
	}); err == nil {
		t.Fatal("非法证据 JSON 必须在触网前拒绝")
	}
}
