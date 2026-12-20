package runtime

import (
	"encoding/json"

	starv1 "github.com/inis-io/aide/licence/proto/star/v1"
)

func starContentItemProto(item StarContentItem) *starv1.StarContentItem {
	return &starv1.StarContentItem{
		OriginInstanceId: item.OriginInstanceId, ContentType: item.ContentType, RemoteContentId: item.RemoteContentId,
		ContentHash: item.ContentHash, Percentile: int32(item.Percentile), Meta: item.Meta,
		Content: item.Content, CommentsPreview: item.CommentsPreview, Embedding: item.Embedding,
		PublishedAt: item.PublishedAt, AuthorKey: item.AuthorKey, ChannelKey: item.ChannelKey,
		Category: item.Category, Language: item.Language, OriginUrl: item.OriginUrl, ScoreNet: item.ScoreNet,
	}
}

func starContentItemMap(item *starv1.StarContentItem) map[string]any {
	row := map[string]any{
		"originInstanceId": item.GetOriginInstanceId(), "contentType": item.GetContentType(),
		"remoteContentId": item.GetRemoteContentId(), "contentHash": item.GetContentHash(),
		"percentile": item.GetPercentile(), "publishedAt": item.GetPublishedAt(),
		"authorKey": item.GetAuthorKey(), "channelKey": item.GetChannelKey(),
		"category": item.GetCategory(), "language": item.GetLanguage(),
		"originUrl": item.GetOriginUrl(), "scoreNet": item.GetScoreNet(),
	}
	if len(item.GetMeta()) > 0 {
		row["meta"] = json.RawMessage(item.GetMeta())
	}
	if len(item.GetContent()) > 0 {
		row["content"] = json.RawMessage(item.GetContent())
	}
	if len(item.GetCommentsPreview()) > 0 {
		row["commentsPreview"] = json.RawMessage(item.GetCommentsPreview())
	}
	if len(item.GetEmbedding()) > 0 {
		row["embedding"] = item.GetEmbedding()
	}
	return row
}

// starRouteSnapshotMap - 路由快照响应 proto → 信封 data：gRPC 逐字段转换会静默丢未列出字段，
// 故白名单显式列出全部字段（items 为空也必须回 []，不能缺键）。
func starRouteSnapshotMap(response *starv1.PullRouteSnapshotResponse) map[string]any {
	items := make([]map[string]any, 0, len(response.GetItems()))
	for _, item := range response.GetItems() {
		items = append(items, starContentItemMap(item))
	}
	return map[string]any{
		"projectNo": response.GetProjectNo(), "snapshotDigest": response.GetSnapshotDigest(),
		"total": response.GetTotal(), "itemCount": response.GetItemCount(),
		"truncated": response.GetTruncated(), "unchanged": response.GetUnchanged(),
		"items": items, "nextPageToken": response.GetNextPageToken(), "pulledAt": response.GetPulledAt(),
	}
}

func starContentReportMap(item *starv1.StarContentReport) map[string]any {
	row := map[string]any{
		"reportNo": item.GetReportNo(), "fromInstanceId": item.GetFromInstanceId(), "originInstanceId": item.GetOriginInstanceId(),
		"contentType": item.GetContentType(), "remoteContentId": item.GetRemoteContentId(), "reason": item.GetReason(),
		"detail": item.GetDetail(), "outcome": item.GetOutcome(), "outcomeAt": item.GetOutcomeAt(), "createAt": item.GetCreateAt(),
	}
	if len(item.GetEvidence()) > 0 {
		row["evidence"] = json.RawMessage(item.GetEvidence())
	}
	return row
}
