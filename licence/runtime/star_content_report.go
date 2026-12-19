package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// StarSubmitContentReportInput - 内容级举报提交入参。
type StarSubmitContentReportInput struct {
	// OriginInstanceId - 内容来源实例
	OriginInstanceId string `json:"originInstanceId"`
	// ContentType - 内容类型：note / moment
	ContentType string `json:"contentType"`
	// RemoteContentId - 源站内容标识
	RemoteContentId string `json:"remoteContentId"`
	// Reason - 举报原因
	Reason string `json:"reason"`
	// Detail - 补充说明（可空）
	Detail string `json:"detail,omitempty"`
	// Evidence - 举报证据 JSON 原文（可空）
	Evidence json.RawMessage `json:"evidence,omitempty"`
	// RequestId - 当前举报实例内幂等键（本地举报号）
	RequestId string `json:"requestId"`
}

// StarContentReport - 当前实例可处理的举报及仲裁状态。
type StarContentReport struct {
	ReportNo         string          `json:"reportNo"`
	FromInstanceId   string          `json:"fromInstanceId"`
	OriginInstanceId string          `json:"originInstanceId"`
	ContentType      string          `json:"contentType"`
	RemoteContentId  string          `json:"remoteContentId"`
	Reason           string          `json:"reason"`
	Detail           string          `json:"detail"`
	Evidence         json.RawMessage `json:"evidence"`
	Outcome          string          `json:"outcome"`
	OutcomeAt        int64           `json:"outcomeAt"`
	CreateAt         int64           `json:"createAt"`
}

type starSubmitContentReportPayload struct {
	ReportNo string `json:"reportNo"`
}

type starPullContentReportsPayload struct {
	Items []StarContentReport `json:"items"`
}

// SubmitContentReport - 提交帖子/动态内容级举报，同一 RequestId 返回同一举报单。
func (this *StarService) SubmitContentReport(ctx context.Context, input StarSubmitContentReportInput) (string, error) {
	if strings.TrimSpace(input.OriginInstanceId) == "" || strings.TrimSpace(input.RemoteContentId) == "" || strings.TrimSpace(input.Reason) == "" {
		return "", errors.New("star: 举报来源、内容标识与原因不能为空")
	}
	if err := validStarContentType(input.ContentType); err != nil {
		return "", err
	}
	if strings.TrimSpace(input.RequestId) == "" || len(input.RequestId) > 64 {
		return "", errors.New("star: requestId 不能为空且不超过 64 字符")
	}
	if len(input.Detail) > 4000 || len(input.Evidence) > 65536 {
		return "", errors.New("star: 举报说明或证据超过长度上限")
	}
	if len(input.Evidence) > 0 && !json.Valid(input.Evidence) {
		return "", errors.New("star: 举报证据必须是合法 JSON")
	}
	body, err := json.Marshal(input)
	if err != nil {
		return "", err
	}
	data, err := this.call(ctx, "/api/v1/star/contents/report-submit", body, input.RequestId)
	if err != nil {
		return "", err
	}
	var payload starSubmitContentReportPayload
	if err = json.Unmarshal(data, &payload); err != nil {
		return "", fmt.Errorf("star: 举报提交响应解析失败：%w", err)
	}
	return payload.ReportNo, nil
}

// PullContentReports - 拉取当前实例作为举报方或源方的举报与仲裁状态。
func (this *StarService) PullContentReports(ctx context.Context) ([]StarContentReport, error) {
	data, err := this.call(ctx, "/api/v1/star/contents/report-pull", []byte(`{}`), "")
	if err != nil {
		return nil, err
	}
	var payload starPullContentReportsPayload
	if err = json.Unmarshal(data, &payload); err != nil {
		return nil, fmt.Errorf("star: 举报拉取响应解析失败：%w", err)
	}
	if payload.Items == nil {
		payload.Items = []StarContentReport{}
	}
	return payload.Items, nil
}
