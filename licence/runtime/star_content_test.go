package runtime

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sync"
	"testing"
	"time"

	starv1 "github.com/inis-io/aide/licence/proto/star/v1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/test/bufconn"
)

var starContentCannedMeta = json.RawMessage(`{"title":"跨站帖子","originUrl":"https://peer.example.com/notes/9"}`)
var starContentCannedBody = json.RawMessage(`{"html":"<p>正文</p>"}`)
var starContentCannedComments = json.RawMessage(`[{"content":"首屏评论"}]`)

func starJSONEqual(t *testing.T, got any, want json.RawMessage) {
	t.Helper()
	raw, err := json.Marshal(got)
	if err != nil {
		t.Fatalf("JSON 比较序列化失败: %v", err)
	}
	var gotValue, wantValue any
	if err = json.Unmarshal(raw, &gotValue); err != nil {
		t.Fatalf("实际 JSON 非法: %v", err)
	}
	if err = json.Unmarshal(want, &wantValue); err != nil {
		t.Fatalf("期望 JSON 非法: %v", err)
	}
	if !reflect.DeepEqual(gotValue, wantValue) {
		t.Fatalf("JSON 语义不符: got=%s want=%s", raw, want)
	}
}

func assertStarContentItem(t *testing.T, got StarContentItem) {
	t.Helper()
	want := starContentCannedItem()
	meta, content, comments := got.Meta, got.Content, got.CommentsPreview
	got.Meta, want.Meta = nil, nil
	got.Content, want.Content = nil, nil
	got.CommentsPreview, want.CommentsPreview = nil, nil
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("内容字段不符:\ngot=%+v\nwant=%+v", got, want)
	}
	starJSONEqual(t, meta, starContentCannedMeta)
	starJSONEqual(t, content, starContentCannedBody)
	starJSONEqual(t, comments, starContentCannedComments)
}

func starContentCannedItem() StarContentItem {
	return StarContentItem{
		OriginInstanceId: "INS-PEER-0001", ContentType: StarContentTypeNote, RemoteContentId: "note-9",
		ContentHash: "sha256:abc", Percentile: 9500, Meta: starContentCannedMeta,
		Content: starContentCannedBody, CommentsPreview: starContentCannedComments,
		Embedding: []byte{1, 2, 3, 4}, PublishedAt: 1699999990000,
		AuthorKey: "author-7", ChannelKey: "channel-3", Category: "tech", Language: "zh",
		OriginUrl: "https://peer.example.com/notes/9", ScoreNet: 8600,
	}
}

type starContentFake struct {
	t        *testing.T
	mu       sync.Mutex
	requests map[string]map[string]any
}

func newStarContentFake(t *testing.T) *starContentFake {
	return &starContentFake{t: t, requests: map[string]map[string]any{}}
}

func (this *starContentFake) record(path string, body map[string]any) {
	this.mu.Lock()
	defer this.mu.Unlock()
	this.requests[path] = body
}

func (this *starContentFake) body(path string) map[string]any {
	this.mu.Lock()
	defer this.mu.Unlock()
	body, ok := this.requests[path]
	if !ok {
		this.t.Fatalf("假平台未收到 %s", path)
	}
	return body
}

func starContentMap(item StarContentItem) map[string]any {
	result := map[string]any{
		"originInstanceId": item.OriginInstanceId, "contentType": item.ContentType,
		"remoteContentId": item.RemoteContentId, "contentHash": item.ContentHash,
		"percentile": item.Percentile, "publishedAt": item.PublishedAt,
		"authorKey": item.AuthorKey, "channelKey": item.ChannelKey,
		"category": item.Category, "language": item.Language, "originUrl": item.OriginUrl,
		"scoreNet": item.ScoreNet,
	}
	if len(item.Meta) > 0 {
		result["meta"] = item.Meta
	}
	if len(item.Content) > 0 {
		result["content"] = item.Content
	}
	if len(item.CommentsPreview) > 0 {
		result["commentsPreview"] = item.CommentsPreview
	}
	if len(item.Embedding) > 0 {
		result["embedding"] = item.Embedding
	}
	return result
}

func starContentSuccess(writer http.ResponseWriter, data map[string]any) {
	writer.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(writer).Encode(map[string]any{"code": 0, "msg": "ok", "data": data})
}

func (this *starContentFake) serveHTTP(writer http.ResponseWriter, request *http.Request) {
	raw, _ := io.ReadAll(request.Body)
	var body map[string]any
	_ = json.Unmarshal(raw, &body)
	this.record(request.URL.Path, body)
	switch request.URL.Path {
	case "/api/v1/star/contents/push":
		items, _ := body["items"].([]any)
		starContentSuccess(writer, map[string]any{"accepted": len(items)})
	case "/api/v1/star/contents/pull":
		starContentSuccess(writer, map[string]any{"items": []map[string]any{starContentMap(starContentCannedItem())}, "nextPullAt": int64(1700000600000)})
	case "/api/v1/star/contents/fetch":
		starContentSuccess(writer, map[string]any{"item": starContentMap(starContentCannedItem())})
	case "/api/v1/star/contents/report-stats":
		items, _ := body["items"].([]any)
		starContentSuccess(writer, map[string]any{"accepted": len(items)})
	case "/api/v1/star/contents/report-submit":
		starContentSuccess(writer, map[string]any{"reportNo": "SCR-TEST-0001"})
	case "/api/v1/star/contents/report-pull":
		starContentSuccess(writer, map[string]any{"items": []map[string]any{{
			"reportNo": "SCR-TEST-0001", "fromInstanceId": "INS-STAR-0001", "originInstanceId": "INS-PEER-0001",
			"contentType": "moment", "remoteContentId": "moment-9", "reason": "spam", "detail": "垃圾广告",
			"evidence": json.RawMessage(`{"localReportId":7}`), "outcome": "upheld", "outcomeAt": int64(1700000003000), "createAt": int64(1700000000000),
		}}})
	default:
		writer.WriteHeader(http.StatusNotFound)
	}
}

type starContentFakeGRPC struct {
	starv1.UnimplementedStarContentServiceServer
	fake *starContentFake
}

func starContentProtoMap(item *starv1.StarContentItem) map[string]any {
	result := map[string]any{
		"originInstanceId": item.GetOriginInstanceId(), "contentType": item.GetContentType(),
		"remoteContentId": item.GetRemoteContentId(), "contentHash": item.GetContentHash(),
		"percentile": item.GetPercentile(), "publishedAt": item.GetPublishedAt(),
		"authorKey": item.GetAuthorKey(), "channelKey": item.GetChannelKey(),
		"category": item.GetCategory(), "language": item.GetLanguage(), "originUrl": item.GetOriginUrl(),
		"scoreNet": item.GetScoreNet(),
	}
	if len(item.GetMeta()) > 0 {
		result["meta"] = json.RawMessage(item.GetMeta())
	}
	if len(item.GetContent()) > 0 {
		result["content"] = json.RawMessage(item.GetContent())
	}
	if len(item.GetCommentsPreview()) > 0 {
		result["commentsPreview"] = json.RawMessage(item.GetCommentsPreview())
	}
	if len(item.GetEmbedding()) > 0 {
		result["embedding"] = base64.StdEncoding.EncodeToString(item.GetEmbedding())
	}
	return result
}

func starContentProto() *starv1.StarContentItem {
	return &starv1.StarContentItem{
		OriginInstanceId: "INS-PEER-0001", ContentType: "note", RemoteContentId: "note-9",
		ContentHash: "sha256:abc", Percentile: 9500, Meta: starContentCannedMeta,
		Content: starContentCannedBody, CommentsPreview: starContentCannedComments,
		Embedding: []byte{1, 2, 3, 4}, PublishedAt: 1699999990000,
		AuthorKey: "author-7", ChannelKey: "channel-3", Category: "tech", Language: "zh",
		OriginUrl: "https://peer.example.com/notes/9", ScoreNet: 8600,
	}
}

func (this *starContentFakeGRPC) PushContents(ctx context.Context, request *starv1.StarPushContentsRequest) (*starv1.StarPushContentsResponse, error) {
	items := make([]any, 0, len(request.GetItems()))
	for _, item := range request.GetItems() {
		items = append(items, starContentProtoMap(item))
	}
	this.fake.record("/api/v1/star/contents/push", map[string]any{"instanceId": request.GetInstanceId(), "contentType": request.GetContentType(), "items": items})
	return &starv1.StarPushContentsResponse{Ack: starAckOK(), Accepted: int32(len(items))}, nil
}

func (this *starContentFakeGRPC) PullGlobalContents(ctx context.Context, request *starv1.StarPullGlobalContentsRequest) (*starv1.StarPullGlobalContentsResponse, error) {
	this.fake.record("/api/v1/star/contents/pull", map[string]any{"topK": request.GetTopK(), "types": request.GetTypes(), "category": request.GetCategory(), "language": request.GetLanguage(), "noteRatio": request.GetNoteRatio()})
	return &starv1.StarPullGlobalContentsResponse{Ack: starAckOK(), Items: []*starv1.StarContentItem{starContentProto()}, NextPullAt: 1700000600000}, nil
}

func (this *starContentFakeGRPC) FetchContent(ctx context.Context, request *starv1.StarFetchContentRequest) (*starv1.StarFetchContentResponse, error) {
	this.fake.record("/api/v1/star/contents/fetch", map[string]any{"originInstanceId": request.GetOriginInstanceId(), "contentType": request.GetContentType(), "remoteContentId": request.GetRemoteContentId()})
	return &starv1.StarFetchContentResponse{Ack: starAckOK(), Item: starContentProto()}, nil
}

func (this *starContentFakeGRPC) ReportContentStats(ctx context.Context, request *starv1.StarReportContentStatsRequest) (*starv1.StarReportContentStatsResponse, error) {
	items := make([]any, 0, len(request.GetItems()))
	for _, item := range request.GetItems() {
		items = append(items, map[string]any{
			"originInstanceId": item.GetOriginInstanceId(), "contentType": item.GetContentType(), "remoteContentId": item.GetRemoteContentId(),
			"periodHour": item.GetPeriodHour(), "activeUsers": item.GetActiveUsers(), "impressions": item.GetImpressions(), "clicks": item.GetClicks(),
			"detailViews": item.GetDetailViews(), "hides": item.GetHides(), "reports": item.GetReports(),
		})
	}
	this.fake.record("/api/v1/star/contents/report-stats", map[string]any{"reporterInstanceId": request.GetReporterInstanceId(), "items": items})
	return &starv1.StarReportContentStatsResponse{Ack: starAckOK(), Accepted: int32(len(items))}, nil
}

func (this *starContentFakeGRPC) SubmitContentReport(ctx context.Context, request *starv1.StarSubmitContentReportRequest) (*starv1.StarSubmitContentReportResponse, error) {
	this.fake.record("/api/v1/star/contents/report-submit", map[string]any{
		"originInstanceId": request.GetOriginInstanceId(), "contentType": request.GetContentType(), "remoteContentId": request.GetRemoteContentId(),
		"reason": request.GetReason(), "detail": request.GetDetail(), "evidence": json.RawMessage(request.GetEvidence()), "requestId": request.GetRequestId(),
	})
	return &starv1.StarSubmitContentReportResponse{Ack: starAckOK(), ReportNo: "SCR-TEST-0001"}, nil
}

func (this *starContentFakeGRPC) PullContentReports(ctx context.Context, request *starv1.StarPullContentReportsRequest) (*starv1.StarPullContentReportsResponse, error) {
	this.fake.record("/api/v1/star/contents/report-pull", map[string]any{})
	return &starv1.StarPullContentReportsResponse{Ack: starAckOK(), Items: []*starv1.StarContentReport{{
		ReportNo: "SCR-TEST-0001", FromInstanceId: "INS-STAR-0001", OriginInstanceId: "INS-PEER-0001",
		ContentType: "moment", RemoteContentId: "moment-9", Reason: "spam", Detail: "垃圾广告",
		Evidence: json.RawMessage(`{"localReportId":7}`), Outcome: "upheld", OutcomeAt: 1700000003000, CreateAt: 1700000000000,
	}}}, nil
}

func newStarContentHTTPClient(t *testing.T, fake *starContentFake) *Client {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(fake.serveHTTP))
	t.Cleanup(server.Close)
	client, err := New(Options{ServerURL: server.URL, LicenseNo: "LIC-2026-000123", InstanceNo: "INS-STAR-0001", Salt: "star-content-test", PublicKeys: map[string]string{"license-key-2026-01": "unused"}, StorageDir: t.TempDir(), Fingerprint: "star-content-test", HTTPTimeout: 2 * time.Second})
	if err != nil {
		t.Fatalf("New 失败: %v", err)
	}
	t.Cleanup(func() { _ = client.Close() })
	activateApisClient(t, client)
	return client
}

func newStarContentGRPCClient(t *testing.T, fake *starContentFake) *Client {
	t.Helper()
	listener := bufconn.Listen(1 << 20)
	server := grpc.NewServer()
	starv1.RegisterStarContentServiceServer(server, &starContentFakeGRPC{fake: fake})
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(server.Stop)
	conn, err := grpc.NewClient("passthrough:///bufnet", grpc.WithTransportCredentials(insecure.NewCredentials()), grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) { return listener.Dial() }))
	if err != nil {
		t.Fatalf("bufconn 建连失败: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	client := &Client{options: Options{HTTPTimeout: 2 * time.Second, InstanceNo: "INS-STAR-0001"}}
	activateApisClient(t, client)
	client.transport = &grpcRuntimeTransport{client: client, conn: conn, starContent: starv1.NewStarContentServiceClient(conn)}
	client.Star = &StarService{client: client}
	return client
}

func runStarContentDual(t *testing.T, run func(t *testing.T, fake *starContentFake, client *Client)) {
	t.Helper()
	t.Run("http", func(t *testing.T) { fake := newStarContentFake(t); run(t, fake, newStarContentHTTPClient(t, fake)) })
	t.Run("grpc", func(t *testing.T) { fake := newStarContentFake(t); run(t, fake, newStarContentGRPCClient(t, fake)) })
}

func TestStarContentDualPushContents(t *testing.T) {
	runStarContentDual(t, func(t *testing.T, fake *starContentFake, client *Client) {
		item := starContentCannedItem()
		item.OriginInstanceId = ""
		accepted, err := client.Star.PushContents(t.Context(), StarPushContentsInput{ContentType: StarContentTypeNote, Items: []StarContentItem{item}})
		if err != nil || accepted != 1 {
			t.Fatalf("PushContents accepted=%d err=%v", accepted, err)
		}
		body := fake.body("/api/v1/star/contents/push")
		if body["instanceId"] != "INS-STAR-0001" || body["contentType"] != "note" {
			t.Fatalf("快照定位字段不符: %+v", body)
		}
		items, _ := body["items"].([]any)
		row, _ := items[0].(map[string]any)
		if row["remoteContentId"] != "note-9" || row["contentHash"] != "sha256:abc" || row["authorKey"] != "author-7" {
			t.Fatalf("快照条目字段不符: %+v", row)
		}
		starJSONEqual(t, row["meta"], starContentCannedMeta)
	})
}

func TestStarContentDualPullGlobalContents(t *testing.T) {
	runStarContentDual(t, func(t *testing.T, fake *starContentFake, client *Client) {
		result, err := client.Star.PullGlobalContents(t.Context(), StarPullGlobalContentsInput{TopK: 20, Types: []string{StarContentTypeNote, StarContentTypeMoment}, Category: "tech", Language: "zh", NoteRatio: 7000})
		if err != nil || len(result.Items) != 1 || result.NextPullAt != 1700000600000 {
			t.Fatalf("PullGlobalContents result=%+v err=%v", result, err)
		}
		assertStarContentItem(t, result.Items[0])
		body := fake.body("/api/v1/star/contents/pull")
		if !numEqual(body["topK"], 20) || !numEqual(body["noteRatio"], 7000) || body["category"] != "tech" || body["language"] != "zh" {
			t.Fatalf("拉取参数不符: %+v", body)
		}
	})
}

func TestStarContentDualFetchContent(t *testing.T) {
	runStarContentDual(t, func(t *testing.T, fake *starContentFake, client *Client) {
		item, err := client.Star.FetchContent(t.Context(), StarFetchContentInput{OriginInstanceId: "INS-PEER-0001", ContentType: StarContentTypeNote, RemoteContentId: "note-9"})
		if err != nil {
			t.Fatalf("FetchContent err=%v", err)
		}
		assertStarContentItem(t, item)
		body := fake.body("/api/v1/star/contents/fetch")
		if body["originInstanceId"] != "INS-PEER-0001" || body["contentType"] != "note" || body["remoteContentId"] != "note-9" {
			t.Fatalf("详情定位字段不符: %+v", body)
		}
	})
}

func TestStarContentDualReportStats(t *testing.T) {
	runStarContentDual(t, func(t *testing.T, fake *starContentFake, client *Client) {
		accepted, err := client.Star.ReportContentStats(t.Context(), StarReportContentStatsInput{Items: []StarContentStat{{
			OriginInstanceId: "INS-PEER-0001", ContentType: StarContentTypeMoment, RemoteContentId: "moment-3", PeriodHour: 1700000000000,
			ActiveUsers: 100, Impressions: 100, Clicks: 8, DetailViews: 12, Hides: 1, Reports: 0,
		}}})
		if err != nil || accepted != 1 {
			t.Fatalf("ReportContentStats accepted=%d err=%v", accepted, err)
		}
		body := fake.body("/api/v1/star/contents/report-stats")
		if body["reporterInstanceId"] != "INS-STAR-0001" {
			t.Fatalf("上报实例缺省值不符: %+v", body)
		}
		items, _ := body["items"].([]any)
		row, _ := items[0].(map[string]any)
		if row["contentType"] != "moment" || !numEqual(row["activeUsers"], 100) || !numEqual(row["impressions"], 100) || !numEqual(row["detailViews"], 12) {
			t.Fatalf("聚合反馈字段不符: %+v", row)
		}
	})
}

func TestStarContentTypeValidation(t *testing.T) {
	client := &Client{options: Options{InstanceNo: "INS-STAR-0001"}}
	client.Star = &StarService{client: client}
	if _, err := client.Star.PushContents(context.Background(), StarPushContentsInput{ContentType: "private"}); err == nil {
		t.Fatal("非法内容类型必须在触网前拒绝")
	}
	if _, err := client.Star.FetchContent(context.Background(), StarFetchContentInput{ContentType: StarContentTypeNote}); err == nil {
		t.Fatal("详情定位字段不完整必须在触网前拒绝")
	}
}
