package runtime

import (
	"encoding/json"
	"errors"
	"net"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/inis-io/aide/licence/apis"
	starv1 "github.com/inis-io/aide/licence/proto/star/v1"
	LicenceProtocol "github.com/inis-io/aide/licence/protocol"
	"google.golang.org/grpc"
)

// TestStarContentDualPullRouteSnapshotPages - 正常多页快照：字段完整映射、第二页 token 传递、
// items 非 nil、只含卡片字段；同一套断言跑 HTTP httptest 与 gRPC bufconn。
func TestStarContentDualPullRouteSnapshotPages(t *testing.T) {
	runStarContentDual(t, func(t *testing.T, fake *starContentFake, client *Client) {
		first, err := client.Star.PullRouteSnapshot(t.Context(), StarPullRouteSnapshotInput{PageSize: 2, KnownDigest: "sha256:stale"})
		if err != nil {
			t.Fatalf("第一页 PullRouteSnapshot err=%v", err)
		}
		if first.ProjectNo != starRouteSnapshotProject || first.SnapshotDigest != starRouteSnapshotDigest ||
			first.Total != 5 || first.ItemCount != 3 || !first.Truncated || first.Unchanged ||
			first.NextPageToken != "route-page-2" || first.PulledAt != starRouteSnapshotPulledAt {
			t.Fatalf("第一页快照字段不符: %+v", first)
		}
		wantFirst := []StarContentItem{starRouteSnapshotItem("route-note-1", 9100), starRouteSnapshotItem("route-note-2", 8800)}
		if !reflect.DeepEqual(first.Items, wantFirst) {
			t.Fatalf("第一页 items 不符:\ngot=%+v\nwant=%+v", first.Items, wantFirst)
		}
		bodies := fake.callBodies("/api/v1/star/contents/route-snapshot")
		if len(bodies) != 1 || bodies[0]["pageToken"] != "" || !numEqual(bodies[0]["pageSize"], 2) || bodies[0]["knownDigest"] != "sha256:stale" {
			t.Fatalf("第一页请求参数不符: %+v", bodies)
		}

		second, err := client.Star.PullRouteSnapshot(t.Context(), StarPullRouteSnapshotInput{PageToken: first.NextPageToken, PageSize: 2, KnownDigest: "sha256:stale"})
		if err != nil {
			t.Fatalf("第二页 PullRouteSnapshot err=%v", err)
		}
		if second.ProjectNo != first.ProjectNo || second.SnapshotDigest != first.SnapshotDigest ||
			second.Total != first.Total || second.ItemCount != first.ItemCount || second.Truncated != first.Truncated ||
			second.Unchanged || second.NextPageToken != "" || second.PulledAt != first.PulledAt {
			t.Fatalf("第二页快照字段不符: %+v", second)
		}
		if len(second.Items) != 1 || !reflect.DeepEqual(second.Items[0], starRouteSnapshotItem("route-note-3", 8600)) {
			t.Fatalf("第二页 items 不符: %+v", second.Items)
		}
		if len(first.Items)+len(second.Items) != int(second.ItemCount) {
			t.Fatalf("各页 items 之和应等于 itemCount：%d+%d != %d", len(first.Items), len(second.Items), second.ItemCount)
		}
		bodies = fake.callBodies("/api/v1/star/contents/route-snapshot")
		if len(bodies) != 2 || bodies[1]["pageToken"] != "route-page-2" || !numEqual(bodies[1]["pageSize"], 2) || bodies[1]["knownDigest"] != "sha256:stale" {
			t.Fatalf("第二页请求参数不符: %+v", bodies)
		}
		// 快照只含卡片：正文、首屏评论与向量必须为空
		for _, item := range append(append([]StarContentItem{}, first.Items...), second.Items...) {
			if len(item.Content) != 0 || len(item.CommentsPreview) != 0 || len(item.Embedding) != 0 {
				t.Fatalf("路由快照条目不得携带正文/评论/向量: %+v", item)
			}
		}
	})
}

// TestStarContentDualPullRouteSnapshotUnchanged - known_digest 命中：unchanged=true、items 非 nil 空数组、
// 无 next_page_token，其余快照自描述字段仍完整映射（用于刷新 pulled_at）。
func TestStarContentDualPullRouteSnapshotUnchanged(t *testing.T) {
	runStarContentDual(t, func(t *testing.T, fake *starContentFake, client *Client) {
		result, err := client.Star.PullRouteSnapshot(t.Context(), StarPullRouteSnapshotInput{KnownDigest: starRouteSnapshotDigest})
		if err != nil {
			t.Fatalf("unchanged PullRouteSnapshot err=%v", err)
		}
		if !result.Unchanged || result.NextPageToken != "" {
			t.Fatalf("unchanged 命中字段不符: %+v", result)
		}
		if result.Items == nil || len(result.Items) != 0 {
			t.Fatalf("unchanged 必须返回非 nil 空 items: %#v", result.Items)
		}
		if result.ProjectNo != starRouteSnapshotProject || result.SnapshotDigest != starRouteSnapshotDigest ||
			result.Total != 5 || result.ItemCount != 3 || !result.Truncated || result.PulledAt != starRouteSnapshotPulledAt+50000 {
			t.Fatalf("unchanged 快照字段不符: %+v", result)
		}
		body := fake.body("/api/v1/star/contents/route-snapshot")
		if body["knownDigest"] != starRouteSnapshotDigest {
			t.Fatalf("knownDigest 未原样上送: %+v", body)
		}
	})
}

// TestStarContentDualPullRouteSnapshotEmpty - 空快照：items 归一为非 nil 空数组（HTTP [] / gRPC 显式空列表）。
func TestStarContentDualPullRouteSnapshotEmpty(t *testing.T) {
	runStarContentDual(t, func(t *testing.T, fake *starContentFake, client *Client) {
		fake.setRouteSnapshotMode("empty")
		result, err := client.Star.PullRouteSnapshot(t.Context(), StarPullRouteSnapshotInput{PageSize: 500})
		if err != nil {
			t.Fatalf("空快照 PullRouteSnapshot err=%v", err)
		}
		if result.Items == nil || len(result.Items) != 0 {
			t.Fatalf("空快照 items 必须是非 nil 空数组: %#v", result.Items)
		}
		if result.Total != 0 || result.ItemCount != 0 || result.Truncated || result.Unchanged || result.NextPageToken != "" {
			t.Fatalf("空快照字段不符: %+v", result)
		}
		if result.ProjectNo != starRouteSnapshotProject || result.SnapshotDigest != "sha256:route-empty" || result.PulledAt != starRouteSnapshotPulledAt {
			t.Fatalf("空快照摘要字段不符: %+v", result)
		}
	})
}

// TestStarContentDualPullRouteSnapshotErrors - CONFLICT 与非法参数透传：双协议下归一为同一 *apis.Error
// （业务码 / 提示 / HTTP 等价状态码 / 明细一致），由调用方决定从第一页重试。
func TestStarContentDualPullRouteSnapshotErrors(t *testing.T) {
	runStarContentDual(t, func(t *testing.T, fake *starContentFake, client *Client) {
		const conflictMessage = "快照分页期间发生变化，请从第一页重试"
		fake.setFailure(apis.ErrorCodeConflict, conflictMessage, map[string]any{"reason": "SNAPSHOT_CHANGED"})
		_, err := client.Star.PullRouteSnapshot(t.Context(), StarPullRouteSnapshotInput{PageToken: "route-page-2", PageSize: 2})
		var apiErr *apis.Error
		if !errors.As(err, &apiErr) {
			t.Fatalf("CONFLICT 应归一为 *apis.Error，实际 %v", err)
		}
		if apiErr.Code != apis.ErrorCodeConflict || apiErr.Message != conflictMessage || apiErr.HTTPStatus != apis.HTTPStatusByCode(apis.ErrorCodeConflict) {
			t.Fatalf("CONFLICT 透传不符: %+v", apiErr)
		}
		if got := toString(apiErr.Detail["reason"]); got != "SNAPSHOT_CHANGED" {
			t.Fatalf("CONFLICT detail 透传不符: %+v", apiErr.Detail)
		}
		fake.setFailure("", "", nil)

		// pageSize 为负数：网关拒 INVALID_ARGUMENT，SDK 原样返回 *apis.Error（不做本地改写）
		_, err = client.Star.PullRouteSnapshot(t.Context(), StarPullRouteSnapshotInput{PageSize: -1})
		apiErr = nil
		if !errors.As(err, &apiErr) {
			t.Fatalf("INVALID_ARGUMENT 应归一为 *apis.Error，实际 %v", err)
		}
		if apiErr.Code != apis.ErrorCodeInvalidArgument || apiErr.HTTPStatus != apis.HTTPStatusByCode(apis.ErrorCodeInvalidArgument) {
			t.Fatalf("INVALID_ARGUMENT 透传不符: %+v", apiErr)
		}
	})
}

// TestStarContentDualPullRouteSnapshotNotActivated - 未激活闸门：无 token 或非放行状态在双协议下
// 都本地闸住且不发任何请求。
func TestStarContentDualPullRouteSnapshotNotActivated(t *testing.T) {
	runStarContentDual(t, func(t *testing.T, fake *starContentFake, client *Client) {
		client.mu.Lock()
		client.state.ActivationToken = ""
		client.mu.Unlock()
		if _, err := client.Star.PullRouteSnapshot(t.Context(), StarPullRouteSnapshotInput{}); !errors.Is(err, ErrStarNotActivated) {
			t.Fatalf("无 token 应返回 ErrStarNotActivated，实际 %v", err)
		}
		client.mu.Lock()
		client.state.ActivationToken = "token"
		client.state.Status = LicenceProtocol.StatusExpired
		client.mu.Unlock()
		if _, err := client.Star.PullRouteSnapshot(t.Context(), StarPullRouteSnapshotInput{}); !errors.Is(err, ErrStarNotActivated) {
			t.Fatalf("状态 %s 应返回 ErrStarNotActivated，实际 %v", LicenceProtocol.StatusExpired, err)
		}
		if fake.requestCount() != 0 {
			t.Fatalf("未激活闸门不得发出任何请求，实际 %d 次", fake.requestCount())
		}
	})
}

// TestStarContentDualPullRouteSnapshotLargeMessage - 大消息双协议：5 MiB 单条 meta（> gRPC 默认 4 MiB 收包上限、
// < 单页 8 MiB 预算）走真实 NewGRPCConn（默认 16 MiB recv）与 proto→map→JSON→struct 全链路。
func TestStarContentDualPullRouteSnapshotLargeMessage(t *testing.T) {
	const largeMetaBytes = 5 << 20
	assertResult := func(t *testing.T, client *Client) {
		t.Helper()
		result, err := client.Star.PullRouteSnapshot(t.Context(), StarPullRouteSnapshotInput{PageSize: 500})
		if err != nil {
			t.Fatalf("大快照 PullRouteSnapshot err=%v", err)
		}
		if len(result.Items) != 1 || result.SnapshotDigest != "sha256:route-large" || result.Total != 1 || result.ItemCount != 1 || result.Truncated {
			t.Fatalf("大快照字段不符: %+v", result)
		}
		meta := result.Items[0].Meta
		wantLen := len(`{"title":"大快照","summary":""}`) + largeMetaBytes
		if len(meta) != wantLen || !json.Valid(meta) || !strings.Contains(string(meta), strings.Repeat("x", 1024)) {
			t.Fatalf("大快照 meta 长度或内容不符: len=%d want=%d", len(meta), wantLen)
		}
		if len(result.Items[0].Content) != 0 || len(result.Items[0].CommentsPreview) != 0 || len(result.Items[0].Embedding) != 0 {
			t.Fatal("大快照条目不得携带正文/评论/向量")
		}
		if result.Items[0].RemoteContentId != "route-large-1" || result.Items[0].ScoreNet != 9000 {
			t.Fatalf("大快照条目字段不符: %+v", result.Items[0])
		}
	}
	t.Run("http", func(t *testing.T) {
		fake := newStarContentFake(t)
		fake.setRouteSnapshotMode("large")
		fake.setRouteSnapshotLargeMeta(largeMetaBytes)
		assertResult(t, newStarContentHTTPClient(t, fake))
	})
	t.Run("grpc", func(t *testing.T) {
		fake := newStarContentFake(t)
		fake.setRouteSnapshotMode("large")
		fake.setRouteSnapshotLargeMeta(largeMetaBytes)
		assertResult(t, newStarContentLargeGRPCClient(t, fake))
	})
}

// newStarContentLargeGRPCClient - 真实 NewGRPCConn 的 gRPC 客户端：走 16 MiB 默认收包配置，
// 服务端同口径放宽到 16 MiB（bufconn 默认 4 MiB 会误伤大消息用例，故用本机回环 TCP）。
func newStarContentLargeGRPCClient(t *testing.T, fake *starContentFake) *Client {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("本地回环监听失败: %v", err)
	}
	server := grpc.NewServer(grpc.MaxRecvMsgSize(16<<20), grpc.MaxSendMsgSize(16<<20))
	starv1.RegisterStarContentServiceServer(server, &starContentFakeGRPC{fake: fake})
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(server.Stop)
	client, err := New(Options{
		ServerURL: "grpc://" + listener.Addr().String(), Transport: TransportGRPC,
		GRPC:      GRPCOptions{AllowInsecure: true},
		LicenseNo: "LIC-2026-000123", InstanceNo: "INS-STAR-0001", Salt: "star-content-test",
		PublicKeys: map[string]string{"license-key-2026-01": "unused"}, StorageDir: t.TempDir(),
		Fingerprint: "star-content-test", HTTPTimeout: 5 * time.Second,
	})
	if err != nil {
		t.Fatalf("New(gRPC) 失败: %v", err)
	}
	t.Cleanup(func() { _ = client.Close() })
	activateApisClient(t, client)
	return client
}
