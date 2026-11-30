package runtime

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/inis-io/aide/licence/apis"
	suggestionv1 "github.com/inis-io/aide/licence/proto/suggestion/v1"
	LicenceProtocol "github.com/inis-io/aide/licence/protocol"

	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"
)

// 建议反馈运行面 SDK 双协议同组用例（07-1 §5.4）：同一断言分别跑 HTTP（httptest）与
// gRPC（bufconn）。覆盖：Create（幂等键透传）/ ListGroups / UploadImage（multipart 与
// client-streaming）/ 业务错误码归一（STATUS_LOCKED → *apis.Error）/ 未激活闸门。
// 假平台不复用 SDK 业务类型（服务端视角自声明字段），避免客户端字段漂移自我掩盖。

const (
	sgtCannedNo   = "SGT-2026-000901"
	sgtCannedFile = "SGF-202601-00000001"
)

// sgtImageBytes - 罐头图片字节（>=512 字节，覆盖 MIME 嗅探窗口；假平台不校验 MIME）
func sgtImageBytes() []byte {
	data := make([]byte, 1024)
	for index := range data {
		data[index] = byte(index)
	}
	return data
}

// sgtFakeState - 假平台失败态开关（双协议共用）。
type sgtFakeState struct {
	failVote bool
}

// newSgtHTTPClient - HTTP 侧客户端：httptest 假平台 + 直接注入激活态（凭证密码学由运行面
// 既有用例覆盖，本组用例聚焦建议域传输绑定与会话语义）。
func newSgtHTTPClient(t *testing.T, state *sgtFakeState) *Client {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v1/suggestions/create", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "method", http.StatusMethodNotAllowed)
			return
		}
		if r.Header.Get("X-License-Token") == "" || r.Header.Get("X-License-Sign") == "" {
			http.Error(w, "missing credential", http.StatusUnauthorized)
			return
		}
		if r.Header.Get("X-Request-Id") == "" {
			http.Error(w, "missing request id", http.StatusBadRequest)
			return
		}
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body["title"] == "" || body["authorKey"] == "" {
			http.Error(w, "bad body", http.StatusBadRequest)
			return
		}
		_, _ = w.Write([]byte(`{"code":0,"msg":"ok","data":{"suggestionNo":"` + sgtCannedNo + `","status":"pending"}}`))
	})
	mux.HandleFunc("/api/v1/suggestions/groups/list", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"code":0,"msg":"ok","data":{"groups":[{"groupId":1,"name":"通用","description":"","sort":0,"isDefault":true}]}}`))
	})
	mux.HandleFunc("/api/v1/suggestions/vote", func(w http.ResponseWriter, r *http.Request) {
		if state.failVote {
			w.WriteHeader(http.StatusConflict)
			_, _ = w.Write([]byte(`{"code":"STATUS_LOCKED","msg":"终态建议不可投票！"}`))
			return
		}
		_, _ = w.Write([]byte(`{"code":0,"msg":"ok","data":{"likes":1,"dislikes":0,"myVote":1}}`))
	})
	mux.HandleFunc("/api/v1/suggestions/uploads", func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/form-data") {
			http.Error(w, "content type", http.StatusBadRequest)
			return
		}
		file, _, err := r.FormFile("file")
		if err != nil {
			http.Error(w, "missing file", http.StatusBadRequest)
			return
		}
		defer file.Close()
		data, _ := io.ReadAll(file)
		if !bytes.Equal(data, sgtImageBytes()) {
			http.Error(w, "file mismatch", http.StatusBadRequest)
			return
		}
		_, _ = w.Write([]byte(`{"code":0,"msg":"ok","data":{"fileNo":"` + sgtCannedFile + `","url":"https://cdn.example.com/sgf.png"}}`))
	})
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	client, err := New(Options{
		ServerURL: server.URL, LicenseNo: "LIC-2026-000123", InstanceNo: "INS-SGT-0001",
		Salt: "sgt-test-salt", Version: "1.2.3",
		PublicKeys: map[string]string{"license-key-2026-01": "unused"},
		StorageDir: t.TempDir(), Fingerprint: "sgt-test-fingerprint", HTTPTimeout: 2 * time.Second,
	})
	if err != nil {
		t.Fatalf("New 失败: %v", err)
	}
	t.Cleanup(func() { _ = client.Close() })
	activateSgtTestClient(t, client)
	return client
}

// newSgtGRPCClient - gRPC 侧客户端：bufconn 假服务端（进程内，禁止联网测试）。
func newSgtGRPCClient(t *testing.T, state *sgtFakeState) *Client {
	t.Helper()
	listener := bufconn.Listen(1 << 20)
	server := grpc.NewServer()
	suggestionv1.RegisterSuggestionRuntimeServiceServer(server, &sgtFakeGRPCServer{t: t, state: state})
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(server.Stop)
	conn, err := grpc.NewClient("passthrough:///bufnet", grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) { return listener.Dial() }))
	if err != nil {
		t.Fatalf("bufconn 建连失败: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	client := &Client{options: Options{HTTPTimeout: 2 * time.Second, InstanceNo: "INS-SGT-0001", Version: "1.2.3"}}
	activateSgtTestClient(t, client)
	client.transport = &grpcRuntimeTransport{
		client: client, conn: conn,
		suggestion: suggestionv1.NewSuggestionRuntimeServiceClient(conn),
	}
	client.Suggestion = &SuggestionService{client: client}
	return client
}

// activateSgtTestClient - 直接注入激活态（token + Ed25519 种子 + 放行状态）。
func activateSgtTestClient(t *testing.T, client *Client) {
	t.Helper()
	seed := make([]byte, ed25519.SeedSize)
	if _, err := rand.Read(seed); err != nil {
		t.Fatalf("生成客户端种子失败: %v", err)
	}
	client.mu.Lock()
	client.state.ActivationToken = "sgt-test-token"
	client.state.ClientSeed = hex.EncodeToString(seed)
	client.state.Status = LicenceProtocol.StatusValid
	client.mu.Unlock()
}

// runSgtDual - 双协议同组用例：同一断言分别以 HTTP 与 gRPC 客户端执行。
func runSgtDual(t *testing.T, run func(t *testing.T, client *Client, state *sgtFakeState)) {
	t.Helper()
	t.Run("http", func(t *testing.T) {
		state := &sgtFakeState{}
		run(t, newSgtHTTPClient(t, state), state)
	})
	t.Run("grpc", func(t *testing.T) {
		state := &sgtFakeState{}
		run(t, newSgtGRPCClient(t, state), state)
	})
}

// TestSuggestionDualRuntimeCalls - 双协议同组断言：创建/分组/上传/业务码归一。
func TestSuggestionDualRuntimeCalls(t *testing.T) {
	runSgtDual(t, func(t *testing.T, client *Client, state *sgtFakeState) {
		ctx := context.Background()
		created, err := client.Suggestion.Create(ctx, SuggestionCreateInput{
			Title: "增加暗色模式", Content: "希望支持暗色主题", AuthorKey: "user-key-1", Nickname: "小明",
		})
		if err != nil {
			t.Fatalf("Create 失败: %v", err)
		}
		if created.SuggestionNo != sgtCannedNo || created.Status != "pending" {
			t.Fatalf("Create 响应不符: %+v", created)
		}

		groups, err := client.Suggestion.ListGroups(ctx, SuggestionListInput{})
		if err != nil || len(groups) != 1 || !groups[0].IsDefault || groups[0].Name != "通用" {
			t.Fatalf("ListGroups 响应不符: %+v（err=%v）", groups, err)
		}

		uploaded, err := client.Suggestion.UploadImage(ctx, SuggestionUploadInput{
			Name: "cover.png", Size: int64(len(sgtImageBytes())), AuthorKey: "user-key-1",
			Nickname: "小明", Reader: bytes.NewReader(sgtImageBytes()),
		})
		if err != nil {
			t.Fatalf("UploadImage 失败: %v", err)
		}
		if uploaded.FileNo != sgtCannedFile || uploaded.Url == "" {
			t.Fatalf("UploadImage 响应不符: %+v", uploaded)
		}

		vote, err := client.Suggestion.Vote(ctx, SuggestionVoteInput{SuggestionNo: sgtCannedNo, AuthorKey: "user-key-2", Value: 1})
		if err != nil || vote.Likes != 1 || vote.MyVote != 1 {
			t.Fatalf("Vote 响应不符: %+v（err=%v）", vote, err)
		}

		// 业务错误码归一：HTTP 信封 code 与 gRPC ErrorInfo.Reason 双协议同义
		state.failVote = true
		_, err = client.Suggestion.Vote(ctx, SuggestionVoteInput{SuggestionNo: sgtCannedNo, AuthorKey: "user-key-2", Value: -1})
		var bizErr *apis.Error
		if !errors.As(err, &bizErr) || bizErr.Code != "STATUS_LOCKED" {
			t.Fatalf("业务错误码归一失败: %v", err)
		}
	})
}

// TestSuggestionNotActivatedGate - 未激活闸门：不发请求直接返回 ErrSuggestionNotActivated。
func TestSuggestionNotActivatedGate(t *testing.T) {
	client := &Client{options: Options{HTTPTimeout: time.Second}}
	client.Suggestion = &SuggestionService{client: client}
	if _, err := client.Suggestion.Create(context.Background(), SuggestionCreateInput{Title: "t", Content: "c", AuthorKey: "k", Nickname: "n"}); !errors.Is(err, ErrSuggestionNotActivated) {
		t.Fatalf("Create 未激活闸门失败: %v", err)
	}
	if _, err := client.Suggestion.UploadImage(context.Background(), SuggestionUploadInput{Name: "a.png", Size: 1, Reader: strings.NewReader("x")}); !errors.Is(err, ErrSuggestionNotActivated) {
		t.Fatalf("UploadImage 未激活闸门失败: %v", err)
	}
}

// sgtFakeGRPCServer - 建议运行面假 gRPC 服务端（bufconn）。
type sgtFakeGRPCServer struct {
	suggestionv1.UnimplementedSuggestionRuntimeServiceServer
	t     *testing.T
	state *sgtFakeState
}

func (s *sgtFakeGRPCServer) Create(ctx context.Context, request *suggestionv1.SgtCreateRequest) (*suggestionv1.SgtCreateResponse, error) {
	if request.GetTitle() == "" || request.GetAuthorKey() == "" {
		return nil, status.Error(codes.InvalidArgument, "bad request")
	}
	values := metadata.ValueFromIncomingContext(ctx, "x-request-id")
	if len(values) == 0 || strings.TrimSpace(values[0]) == "" {
		return nil, status.Error(codes.InvalidArgument, "missing request id")
	}
	return &suggestionv1.SgtCreateResponse{SuggestionNo: sgtCannedNo, Status: "pending"}, nil
}

func (s *sgtFakeGRPCServer) ListGroups(ctx context.Context, request *suggestionv1.SgtListGroupsRequest) (*suggestionv1.SgtListGroupsResponse, error) {
	return &suggestionv1.SgtListGroupsResponse{Groups: []*suggestionv1.SgtGroup{
		{GroupId: 1, Name: "通用", IsDefault: true},
	}}, nil
}

func (s *sgtFakeGRPCServer) Vote(ctx context.Context, request *suggestionv1.SgtVoteRequest) (*suggestionv1.SgtVoteResponse, error) {
	if s.state.failVote {
		st := status.New(codes.FailedPrecondition, "终态建议不可投票！")
		detailed, err := st.WithDetails(&errdetails.ErrorInfo{Reason: "STATUS_LOCKED"})
		if err != nil {
			return nil, st.Err()
		}
		return nil, detailed.Err()
	}
	return &suggestionv1.SgtVoteResponse{Likes: 1, Dislikes: 0, MyVote: request.GetValue()}, nil
}

func (s *sgtFakeGRPCServer) UploadImage(stream suggestionv1.SuggestionRuntimeService_UploadImageServer) error {
	var buffer bytes.Buffer
	for {
		message, err := stream.Recv()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		if chunk := message.GetChunk(); len(chunk) > 0 {
			buffer.Write(chunk)
		}
	}
	if !bytes.Equal(buffer.Bytes(), sgtImageBytes()) {
		return status.Error(codes.InvalidArgument, "file mismatch")
	}
	return stream.SendAndClose(&suggestionv1.SgtUploadImageResponse{FileNo: sgtCannedFile, Url: "https://cdn.example.com/sgf.png"})
}
