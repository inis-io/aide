package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

const (
	// StarContentTypeNote - 频道公开帖子
	StarContentTypeNote = "note"
	// StarContentTypeMoment - 个人公开动态
	StarContentTypeMoment = "moment"
)

// StarContentItem - 帖子/动态统一内容快照
type StarContentItem struct {
	// OriginInstanceId - 来源实例标识
	OriginInstanceId string `json:"originInstanceId,omitempty"`
	// ContentType - 内容类型：note / moment
	ContentType string `json:"contentType"`
	// RemoteContentId - 源站内容标识
	RemoteContentId string `json:"remoteContentId"`
	// ContentHash - 内容哈希
	ContentHash string `json:"contentHash"`
	// Percentile - 源站百分位（万分位 0~10000）
	Percentile int `json:"percentile"`
	// Meta - 卡片元数据 JSON 原文
	Meta json.RawMessage `json:"meta,omitempty"`
	// Content - 正文快照 JSON 原文
	Content json.RawMessage `json:"content,omitempty"`
	// CommentsPreview - 首屏评论快照 JSON 原文
	CommentsPreview json.RawMessage `json:"commentsPreview,omitempty"`
	// Embedding - float16 压缩向量（可空）
	Embedding []byte `json:"embedding,omitempty"`
	// PublishedAt - 发布时间（毫秒戳）
	PublishedAt int64 `json:"publishedAt"`
	// AuthorKey - 来源实例内作者匿名键
	AuthorKey string `json:"authorKey,omitempty"`
	// ChannelKey - 来源实例内频道匿名键
	ChannelKey string `json:"channelKey,omitempty"`
	// Category - 分类过滤标签
	Category string `json:"category,omitempty"`
	// Language - 语言过滤标签
	Language string `json:"language,omitempty"`
	// OriginUrl - 源站原文链接
	OriginUrl string `json:"originUrl"`
	// ScoreNet - 网关全网分（万分位，仅拉取返回）
	ScoreNet int64 `json:"scoreNet"`
}

// StarPushContentsInput - 全量候选快照上报入参
type StarPushContentsInput struct {
	// InstanceId - 来源实例（缺省取 Options.InstanceNo）
	InstanceId string
	// ContentType - 本批统一内容类型
	ContentType string
	// Items - 全量候选；空批 = 清空该实例该类型
	Items []StarContentItem
}

type starPushContentsBody struct {
	InstanceId  string            `json:"instanceId"`
	ContentType string            `json:"contentType"`
	Items       []StarContentItem `json:"items"`
}

type starContentAcceptedPayload struct {
	Accepted int `json:"accepted"`
}

// PushContents - 按实例与内容类型整批替换网关候选快照
func (this *StarService) PushContents(ctx context.Context, input StarPushContentsInput) (int, error) {
	instanceId, err := this.instanceId(input.InstanceId)
	if err != nil {
		return 0, err
	}
	if err = validStarContentType(input.ContentType); err != nil {
		return 0, err
	}
	for index := range input.Items {
		item := &input.Items[index]
		if strings.TrimSpace(item.RemoteContentId) == "" {
			return 0, errors.New("star: remoteContentId 不能为空")
		}
		if item.ContentType == "" {
			item.ContentType = input.ContentType
		}
		if item.ContentType != input.ContentType {
			return 0, errors.New("star: 快照条目 contentType 必须与批次一致")
		}
		if item.Percentile < 0 || item.Percentile > 10000 {
			return 0, errors.New("star: percentile 必须位于 0~10000")
		}
	}
	if input.Items == nil {
		input.Items = []StarContentItem{}
	}
	body, err := json.Marshal(starPushContentsBody{InstanceId: instanceId, ContentType: input.ContentType, Items: input.Items})
	if err != nil {
		return 0, err
	}
	data, err := this.call(ctx, "/api/v1/star/contents/push", body, "")
	if err != nil {
		return 0, err
	}
	var payload starContentAcceptedPayload
	if err = json.Unmarshal(data, &payload); err != nil {
		return 0, fmt.Errorf("star: 内容快照上报响应解析失败：%w", err)
	}
	return payload.Accepted, nil
}

// StarPullGlobalContentsInput - 全网候选拉取入参
type StarPullGlobalContentsInput struct {
	// TopK - 拉取条数上限（默认 20、上限 100）
	TopK int `json:"topK"`
	// Types - 内容类型；空 = note + moment
	Types []string `json:"types,omitempty"`
	// Category - 分类过滤
	Category string `json:"category,omitempty"`
	// Language - 语言过滤
	Language string `json:"language,omitempty"`
	// NoteRatio - 帖子配额（万分位，默认 7000）
	NoteRatio int `json:"noteRatio,omitempty"`
}

// StarPullGlobalContentsResult - 全网候选与建议下次拉取时间
type StarPullGlobalContentsResult struct {
	// Items - 已执行类型与多样性配额的候选
	Items []StarContentItem `json:"items"`
	// NextPullAt - 建议下次拉取时间（毫秒戳）
	NextPullAt int64 `json:"nextPullAt"`
}

// PullGlobalContents - 拉取排除本实例后的全网内容候选
func (this *StarService) PullGlobalContents(ctx context.Context, input StarPullGlobalContentsInput) (StarPullGlobalContentsResult, error) {
	for _, contentType := range input.Types {
		if err := validStarContentType(contentType); err != nil {
			return StarPullGlobalContentsResult{}, err
		}
	}
	if input.NoteRatio < 0 || input.NoteRatio > 10000 {
		return StarPullGlobalContentsResult{}, errors.New("star: noteRatio 必须位于 0~10000")
	}
	body, err := json.Marshal(input)
	if err != nil {
		return StarPullGlobalContentsResult{}, err
	}
	data, err := this.call(ctx, "/api/v1/star/contents/pull", body, "")
	if err != nil {
		return StarPullGlobalContentsResult{}, err
	}
	var result StarPullGlobalContentsResult
	if err = json.Unmarshal(data, &result); err != nil {
		return StarPullGlobalContentsResult{}, fmt.Errorf("star: 全网内容响应解析失败：%w", err)
	}
	return result, nil
}

// StarPullRouteSnapshotInput - 路由表快照分页拉取入参
type StarPullRouteSnapshotInput struct {
	// PageToken - 空 = 第一页；后续传上一页的 nextPageToken
	PageToken string `json:"pageToken"`
	// PageSize - 每页条数；0 = 网关默认（500），服务端可按字节预算缩小
	PageSize int `json:"pageSize"`
	// KnownDigest - 可选：本地已提交的 snapshotDigest；命中返回 unchanged=true
	KnownDigest string `json:"knownDigest"`
}

// StarPullRouteSnapshotResult - 路由表快照分页结果（snapshotDigest 跨页一致，收齐后由调用方复算）
type StarPullRouteSnapshotResult struct {
	// ProjectNo - 快照归属项目编号
	ProjectNo string `json:"projectNo"`
	// SnapshotDigest - 整个快照（跨页）的 sha256 hex
	SnapshotDigest string `json:"snapshotDigest"`
	// Total - 符合条件候选总数（配额前）
	Total int64 `json:"total"`
	// ItemCount - 本快照条数（配额后；= 各页 items 之和）
	ItemCount int32 `json:"itemCount"`
	// Truncated - total > itemCount
	Truncated bool `json:"truncated"`
	// Unchanged - knownDigest 命中（items 为空数组）
	Unchanged bool `json:"unchanged"`
	// Items - 本页路由快照条目（只含卡片；Content/CommentsPreview/Embedding 为空）
	Items []StarContentItem `json:"items"`
	// NextPageToken - 下一页游标；空 = 最后一页
	NextPageToken string `json:"nextPageToken"`
	// PulledAt - 网关生成快照的毫秒时间
	PulledAt int64 `json:"pulledAt"`
}

// PullRouteSnapshot - 拉取路由表自描述分页快照（只读，不带幂等键）；
// CONFLICT 表示分页期间快照变化，调用方应从第一页重新拉取。
func (this *StarService) PullRouteSnapshot(ctx context.Context, input StarPullRouteSnapshotInput) (StarPullRouteSnapshotResult, error) {
	body, err := json.Marshal(input)
	if err != nil {
		return StarPullRouteSnapshotResult{}, err
	}
	data, err := this.call(ctx, "/api/v1/star/contents/route-snapshot", body, "")
	if err != nil {
		return StarPullRouteSnapshotResult{}, err
	}
	var result StarPullRouteSnapshotResult
	if err = json.Unmarshal(data, &result); err != nil {
		return StarPullRouteSnapshotResult{}, fmt.Errorf("star: 路由快照响应解析失败：%w", err)
	}
	if result.Items == nil {
		result.Items = []StarContentItem{}
	}
	return result, nil
}

// StarFetchContentInput - 单条内容详情定位入参
type StarFetchContentInput struct {
	// OriginInstanceId - 来源实例标识
	OriginInstanceId string `json:"originInstanceId"`
	// ContentType - 内容类型
	ContentType string `json:"contentType"`
	// RemoteContentId - 源站内容标识
	RemoteContentId string `json:"remoteContentId"`
}

type starFetchContentPayload struct {
	Item StarContentItem `json:"item"`
}

// FetchContent - 从网关读取单条正文与首屏评论快照
func (this *StarService) FetchContent(ctx context.Context, input StarFetchContentInput) (StarContentItem, error) {
	if strings.TrimSpace(input.OriginInstanceId) == "" || strings.TrimSpace(input.RemoteContentId) == "" {
		return StarContentItem{}, errors.New("star: 来源实例与源站内容标识不能为空")
	}
	if err := validStarContentType(input.ContentType); err != nil {
		return StarContentItem{}, err
	}
	body, err := json.Marshal(input)
	if err != nil {
		return StarContentItem{}, err
	}
	data, err := this.call(ctx, "/api/v1/star/contents/fetch", body, "")
	if err != nil {
		return StarContentItem{}, err
	}
	var payload starFetchContentPayload
	if err = json.Unmarshal(data, &payload); err != nil {
		return StarContentItem{}, fmt.Errorf("star: 内容详情响应解析失败：%w", err)
	}
	return payload.Item, nil
}

// StarContentStat - 内容级小时聚合反馈（不含用户 ID/IP）
type StarContentStat struct {
	// OriginInstanceId - 来源实例标识
	OriginInstanceId string `json:"originInstanceId"`
	// ContentType - 内容类型
	ContentType string `json:"contentType"`
	// RemoteContentId - 源站内容标识
	RemoteContentId string `json:"remoteContentId"`
	// PeriodHour - 小时起点毫秒戳
	PeriodHour int64 `json:"periodHour"`
	// ActiveUsers - 上报实例活跃用户聚合数（不含用户标识）
	ActiveUsers int64 `json:"activeUsers"`
	// Impressions - 卡片曝光
	Impressions int64 `json:"impressions"`
	// Clicks - 查看原文
	Clicks int64 `json:"clicks"`
	// DetailViews - 详情打开
	DetailViews int64 `json:"detailViews"`
	// Hides - 本地隐藏
	Hides int64 `json:"hides"`
	// Reports - 举报计数
	Reports int64 `json:"reports"`
}

// StarReportContentStatsInput - 聚合反馈批量上报入参
type StarReportContentStatsInput struct {
	// ReporterInstanceId - 上报实例（缺省取 Options.InstanceNo）
	ReporterInstanceId string
	// Items - 同上报实例 + 内容 + 小时整行覆盖
	Items []StarContentStat
}

type starReportContentStatsBody struct {
	ReporterInstanceId string            `json:"reporterInstanceId"`
	Items              []StarContentStat `json:"items"`
}

// ReportContentStats - 批量上报内容级小时聚合反馈
func (this *StarService) ReportContentStats(ctx context.Context, input StarReportContentStatsInput) (int, error) {
	instanceId, err := this.instanceId(input.ReporterInstanceId)
	if err != nil {
		return 0, err
	}
	for _, item := range input.Items {
		if strings.TrimSpace(item.OriginInstanceId) == "" || strings.TrimSpace(item.RemoteContentId) == "" {
			return 0, errors.New("star: 反馈的来源实例与源站内容标识不能为空")
		}
		if err = validStarContentType(item.ContentType); err != nil {
			return 0, err
		}
		if item.PeriodHour <= 0 {
			return 0, errors.New("star: periodHour 必须为小时起点毫秒戳")
		}
		if item.ActiveUsers < 0 || item.Impressions < 0 || item.Clicks < 0 || item.DetailViews < 0 || item.Hides < 0 || item.Reports < 0 {
			return 0, errors.New("star: 聚合反馈计数不得为负数")
		}
	}
	if input.Items == nil {
		input.Items = []StarContentStat{}
	}
	body, err := json.Marshal(starReportContentStatsBody{ReporterInstanceId: instanceId, Items: input.Items})
	if err != nil {
		return 0, err
	}
	data, err := this.call(ctx, "/api/v1/star/contents/report-stats", body, "")
	if err != nil {
		return 0, err
	}
	var payload starContentAcceptedPayload
	if err = json.Unmarshal(data, &payload); err != nil {
		return 0, fmt.Errorf("star: 聚合反馈响应解析失败：%w", err)
	}
	return payload.Accepted, nil
}

func validStarContentType(contentType string) error {
	switch contentType {
	case StarContentTypeNote, StarContentTypeMoment:
		return nil
	default:
		return errors.New("star: contentType 必须为 note / moment")
	}
}
