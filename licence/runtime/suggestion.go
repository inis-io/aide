package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/inis-io/aide/licence/apis/core"
	LicenceProtocol "github.com/inis-io/aide/licence/protocol"
)

// 本文件承载项目建议收集体系（Suggestion Hub）运行面的 SDK 公开方法（13 条，设计方案 §6.1）。
//
// 契约权威源：licen-hub docs/plan/07-项目建议收集体系设计方案.md §6；
// proto 见 proto/suggestion/v1/suggestion.proto（package licenhub.suggestion.v1），
// 映射清单见 proto/suggestion/v1/protocol-matrix.yaml。业务语义只写一份：公开方法 → call →
// 根 Client doRequest（withSign=true，activation-sign-v1 凭证族）→ 传输层 switch 双侧 case
// （HTTP 直发 / gRPC 映射为同形信封），与 star_directory.go 同一范式。
//
// 错误归一：建议运行面与星链/API 商城共用同一信封形态（{code:0,msg,data} / {code:"业务码",msg,detail}）
// 与同一业务码集合，统一经 apis/core.ParseEnvelope 解析。
//
// 幂等键：写操作幂等键 = 客户端 x-request-id（Create/CreateComment/UploadImage 由调用方生成或
// 由本层缺省生成），经 apis/core.ResolveRequestID 归一，传输层透传 X-Request-Id / metadata x-request-id
// （不进签名 canonical）；服务端按 (instance_id, request_id) 回执去重。

// ErrSuggestionNotActivated - 建议反馈未激活闸门：根 Client 未完成激活（无 activation token）
// 或授权状态非放行态时，client.Suggestion.* 直接返回本错误（不发请求）；服务端凭证校验仍是最终边界。
var ErrSuggestionNotActivated = errors.New("suggestion: 许可证未激活或授权状态不可用")

// SuggestionService - 建议反馈运行面挂载点（lic.Suggestion.Create(...) 形态，与 lic.Star 同风格）。
type SuggestionService struct {
	// client - 宿主根 Client
	client *Client
}

// ---------------- 类型（JSON camelCase，与 HTTP 信封 / proto 双协议同形） ----------------

// SuggestionGroup - 项目分组。
type SuggestionGroup struct {
	GroupId     int    `json:"groupId"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Sort        int    `json:"sort"`
	IsDefault   bool   `json:"isDefault"`
}

// SuggestionTodoRef - 建议关联待办摘要。
type SuggestionTodoRef struct {
	TodoNo      string `json:"todoNo"`
	Title       string `json:"title"`
	Status      string `json:"status"`
	Progress    int    `json:"progress"`
	PlanVersion string `json:"planVersion"`
}

// SuggestionItem - 建议列表条目。
type SuggestionItem struct {
	SuggestionNo string             `json:"suggestionNo"`
	GroupId      int                `json:"groupId"`
	Title        string             `json:"title"`
	Summary      string             `json:"summary"`
	CoverImage   string             `json:"coverImage"`
	Status       string             `json:"status"`
	Todo         *SuggestionTodoRef `json:"todo,omitempty"`
	Likes        int                `json:"likes"`
	Dislikes     int                `json:"dislikes"`
	Comments     int                `json:"comments"`
	Views        int64              `json:"views"`
	HotScore     int64              `json:"hotScore"`
	IsPinned     bool               `json:"isPinned"`
	AuthorName   string             `json:"authorName"`
	AuthorAvatar string             `json:"authorAvatar"`
	CreateAt     int64              `json:"createAt"`
	MyVote       int                `json:"myVote"`
	HiddenReason string             `json:"hiddenReason,omitempty"`
}

// SuggestionImage - 建议附件（mime 区分图片/视频；存量数据空值按图片处理）。
type SuggestionImage struct {
	FileNo string `json:"fileNo"`
	Url    string `json:"url"`
	Name   string `json:"name"`
	Size   int64  `json:"size"`
	Mime   string `json:"mime,omitempty"`
}

// SuggestionStatusLog - 处置历史条目。
type SuggestionStatusLog struct {
	FromStatus   string `json:"fromStatus"`
	ToStatus     string `json:"toStatus"`
	Remark       string `json:"remark"`
	OperatorView string `json:"operatorView"`
	CreateAt     int64  `json:"createAt"`
}

// SuggestionDetail - 建议详情。
type SuggestionDetail struct {
	SuggestionNo string                `json:"suggestionNo"`
	GroupId      int                   `json:"groupId"`
	Title        string                `json:"title"`
	Content      string                `json:"content"`
	Images       []SuggestionImage     `json:"images"`
	Status       string                `json:"status"`
	Todo         *SuggestionTodoRef    `json:"todo,omitempty"`
	Likes        int                   `json:"likes"`
	Dislikes     int                   `json:"dislikes"`
	Comments     int                   `json:"comments"`
	Views        int64                 `json:"views"`
	HotScore     int64                 `json:"hotScore"`
	IsPinned     bool                  `json:"isPinned"`
	AuthorName   string                `json:"authorName"`
	AuthorAvatar string                `json:"authorAvatar"`
	CreateAt     int64                 `json:"createAt"`
	MyVote       int                   `json:"myVote"`
	StatusLogs   []SuggestionStatusLog `json:"statusLogs"`
	HiddenReason string                `json:"hiddenReason,omitempty"`
	IsEditable   bool                  `json:"isEditable"`
}

// SuggestionList - 建议分页结果。
type SuggestionList struct {
	Items []SuggestionItem `json:"items"`
	Page  int              `json:"page"`
	Limit int              `json:"limit"`
	Total int64            `json:"total"`
}

// SuggestionComment - 评论/回复（两层模型）。
type SuggestionComment struct {
	CommentNo       string              `json:"commentNo"`
	RootCommentNo   string              `json:"rootCommentNo"`
	ParentCommentNo string              `json:"parentCommentNo"`
	AuthorType      string              `json:"authorType"`
	AuthorName      string              `json:"authorName"`
	AuthorAvatar    string              `json:"authorAvatar"`
	Official        bool                `json:"official"`
	Content         string              `json:"content"`
	IsDeleted       bool                `json:"isDeleted"`
	CreateAt        int64               `json:"createAt"`
	Replies         []SuggestionComment `json:"replies,omitempty"`
	ReplyCount      int                 `json:"replyCount"`
}

// SuggestionCommentList - 评论分页结果。
type SuggestionCommentList struct {
	Comments []SuggestionComment `json:"comments"`
	Page     int                 `json:"page"`
	Limit    int                 `json:"limit"`
	Total    int64               `json:"total"`
}

// SuggestionVoteResult - 投票结果。
type SuggestionVoteResult struct {
	Likes    int `json:"likes"`
	Dislikes int `json:"dislikes"`
	MyVote   int `json:"myVote"`
}

// SuggestionRoadmapSuggestion - 路线图关联建议摘要。
type SuggestionRoadmapSuggestion struct {
	SuggestionNo string `json:"suggestionNo"`
	Title        string `json:"title"`
	Status       string `json:"status"`
	Likes        int    `json:"likes"`
	Dislikes     int    `json:"dislikes"`
}

// SuggestionRoadmapTodo - 路线图待办卡片。
type SuggestionRoadmapTodo struct {
	TodoNo      string                        `json:"todoNo"`
	Title       string                        `json:"title"`
	Note        string                        `json:"note"`
	Progress    int                           `json:"progress"`
	Priority    string                        `json:"priority"`
	Status      string                        `json:"status"`
	PlanVersion string                        `json:"planVersion"`
	Deadline    int64                         `json:"deadline"`
	DoneAt      int64                         `json:"doneAt"`
	Suggestions []SuggestionRoadmapSuggestion `json:"suggestions"`
}

// SuggestionRoadmap - 公开路线图（todos/adopted/done/shipped 四段）。
type SuggestionRoadmap struct {
	Todos        []SuggestionRoadmapTodo `json:"todos"`
	Adopted      []SuggestionItem        `json:"adopted"`
	Done         []SuggestionRoadmapTodo `json:"done"`
	Shipped      []SuggestionItem        `json:"shipped"`
	AdoptedTotal int64                   `json:"adoptedTotal"`
	ShippedTotal int64                   `json:"shippedTotal"`
	DoneTotal    int64                   `json:"doneTotal"`
}

// ---------------- 入参 ----------------

// SuggestionCreateInput - 提建议入参。
type SuggestionCreateInput struct {
	GroupId      int      `json:"groupId"`
	Title        string   `json:"title"`
	Content      string   `json:"content"`
	ImageFileNos []string `json:"imageFileNos,omitempty"`
	AuthorKey    string   `json:"authorKey"`
	Nickname     string   `json:"nickname"`
	Avatar       string   `json:"avatar,omitempty"`
}

// SuggestionCreateResult - 提建议结果。
type SuggestionCreateResult struct {
	SuggestionNo string `json:"suggestionNo"`
	Status       string `json:"status"`
}

// SuggestionUpdateInput - 作者编辑入参（ImageFileNos 非 nil 时全量重绑，空数组 = 清空）。
type SuggestionUpdateInput struct {
	SuggestionNo string   `json:"suggestionNo"`
	Title        string   `json:"title"`
	Content      string   `json:"content"`
	ImageFileNos []string `json:"imageFileNos,omitempty"`
	AuthorKey    string   `json:"authorKey"`
}

// SuggestionListInput - 建议分页入参。
type SuggestionListInput struct {
	GroupId   int    `json:"groupId,omitempty"`
	Status    string `json:"status,omitempty"`
	Sort      string `json:"sort,omitempty"`
	Keyword   string `json:"keyword,omitempty"`
	Page      int    `json:"page,omitempty"`
	Limit     int    `json:"limit,omitempty"`
	AuthorKey string `json:"authorKey,omitempty"`
}

// SuggestionCommentInput - 发表评论入参。
type SuggestionCommentInput struct {
	SuggestionNo    string `json:"suggestionNo"`
	Content         string `json:"content"`
	ParentCommentNo string `json:"parentCommentNo,omitempty"`
	AuthorKey       string `json:"authorKey"`
	Nickname        string `json:"nickname"`
	Avatar          string `json:"avatar,omitempty"`
}

// SuggestionCommentResult - 发表评论结果。
type SuggestionCommentResult struct {
	CommentNo string `json:"commentNo"`
}

// SuggestionVoteInput - 投票入参（Value：1 赞 / -1 踩 / 0 取消）。
type SuggestionVoteInput struct {
	SuggestionNo string `json:"suggestionNo"`
	AuthorKey    string `json:"authorKey"`
	Value        int    `json:"value"`
}

// SuggestionMyListInput - 我的建议入参。
type SuggestionMyListInput struct {
	AuthorKey string `json:"authorKey"`
	Page      int    `json:"page,omitempty"`
	Limit     int    `json:"limit,omitempty"`
}

// SuggestionRoadmapInput - 公开路线图入参（已完成段分页）。
type SuggestionRoadmapInput struct {
	DonePage  int `json:"donePage,omitempty"`
	DoneLimit int `json:"doneLimit,omitempty"`
}

// SuggestionUploadInput - 附件上传入参（Size 必填：gRPC 首帧元数据与本地预校验共用）。
type SuggestionUploadInput struct {
	Name      string
	Size      int64
	AuthorKey string
	Nickname  string
	Reader    io.Reader
}

// SuggestionUploadResult - 图片上传结果。
type SuggestionUploadResult struct {
	FileNo string `json:"fileNo"`
	Url    string `json:"url"`
}

// ---------------- 共享骨架 ----------------

// ensureActivated - 未激活闸门（无 activation token 或授权状态非放行态不发请求）。
func (this *SuggestionService) ensureActivated() error {
	client := this.client
	client.mu.RLock()
	token := client.state.ActivationToken
	status := client.state.Status
	client.mu.RUnlock()
	if token == "" || !LicenceProtocol.PassThrough(status) {
		return ErrSuggestionNotActivated
	}
	return nil
}

// call - 建议运行面统一调用出口：未激活闸门 → doRequest（withSign=true + 幂等键注入 context）
// → 信封解析（apis/core.ParseEnvelope，成功返回 data 原文，业务失败返回 *apis.Error）。
func (this *SuggestionService) call(ctx context.Context, path string, body []byte, requestId string) (json.RawMessage, error) {
	if err := this.ensureActivated(); err != nil {
		return nil, err
	}
	_, raw, err := this.client.doRequest(withApisRequestID(ctx, requestId), http.MethodPost, path, body, true)
	if err != nil {
		return nil, err
	}
	return core.ParseEnvelope(raw)
}

// post - 入参 JSON 序列化 + call（读方法 requestId 传空串）。
func (this *SuggestionService) post(ctx context.Context, path string, input any, requestId string) (json.RawMessage, error) {
	body, err := json.Marshal(input)
	if err != nil {
		return nil, err
	}
	return this.call(ctx, path, body, requestId)
}

// FetchImage - 建议附件签名取图（返回字节与 MIME）。
// HTTP-only 例外（07-1 R9：图片代理端点仅提供 HTTP，与发布物下载同口径，不做 gRPC 映射）：
// gRPC 传输的客户端同样经 HTTP 拉取；凭证走 activation-sign-v1 头族（GET 无请求体，canonical 含 query）。
func (this *SuggestionService) FetchImage(ctx context.Context, fileNo, authorKey string) ([]byte, string, error) {
	if err := this.ensureActivated(); err != nil {
		return nil, "", err
	}
	fileNo = strings.TrimSpace(fileNo)
	if fileNo == "" {
		return nil, "", errors.New("suggestion: fileNo 不能为空")
	}
	query := make(url.Values)
	query.Set("fileNo", fileNo)
	authorKey = strings.TrimSpace(authorKey)
	if authorKey != "" {
		query.Set("authorKey", authorKey)
	}
	requestURI := "/api/v1/suggestions/image?" + query.Encode()
	addr := strings.TrimRight(this.client.options.ServerURL, "/") + requestURI
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, addr, nil)
	if err != nil {
		return nil, "", err
	}
	headers, signErr := this.client.signHeaders(http.MethodGet, requestURI, nil)
	if signErr != nil {
		return nil, "", signErr
	}
	for key, value := range headers {
		request.Header.Set(key, value)
	}
	response, err := (&http.Client{Timeout: this.client.options.HTTPTimeout}).Do(request)
	if err != nil {
		return nil, "", err
	}
	defer func() { _ = response.Body.Close() }()
	raw, err := io.ReadAll(response.Body)
	if err != nil {
		return nil, "", err
	}
	if response.StatusCode != http.StatusOK {
		// 服务端错误为统一信封 JSON，复用信封解析提取业务错误
		if _, parseErr := core.ParseEnvelope(raw); parseErr != nil {
			return nil, "", parseErr
		}
		return nil, "", fmt.Errorf("suggestion: 图片获取失败（HTTP %d）", response.StatusCode)
	}
	return raw, response.Header.Get("Content-Type"), nil
}

// ============================= 建议反馈运行面（13 条） =============================

// ListGroups - 项目分组全量（status=on，sort 升序）。
func (this *SuggestionService) ListGroups(ctx context.Context, input SuggestionListInput) ([]SuggestionGroup, error) {
	raw, err := this.post(ctx, "/api/v1/suggestions/groups/list", input, "")
	if err != nil {
		return nil, err
	}
	var payload struct {
		Groups []SuggestionGroup `json:"groups"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return nil, err
	}
	return payload.Groups, nil
}

// Create - 提建议（幂等键缺省自动生成并回显）。
func (this *SuggestionService) Create(ctx context.Context, input SuggestionCreateInput) (SuggestionCreateResult, error) {
	result := SuggestionCreateResult{}
	requestId := core.ResolveRequestID("", "")
	raw, err := this.post(ctx, "/api/v1/suggestions/create", input, requestId)
	if err != nil {
		return result, err
	}
	err = json.Unmarshal(raw, &result)
	return result, err
}

// Update - 作者编辑（窗口内且无官方动作；ImageFileNos 非 nil 时全量重绑图片集）。
func (this *SuggestionService) Update(ctx context.Context, input SuggestionUpdateInput) error {
	_, err := this.post(ctx, "/api/v1/suggestions/update", input, "")
	return err
}

// Withdraw - 作者撤回（软删；重复撤回幂等成功）。
func (this *SuggestionService) Withdraw(ctx context.Context, suggestionNo, authorKey string) error {
	_, err := this.post(ctx, "/api/v1/suggestions/withdraw", map[string]string{
		"suggestionNo": suggestionNo, "authorKey": authorKey,
	}, "")
	return err
}

// List - 建议分页（sort=hot 默认排除终态）。
func (this *SuggestionService) List(ctx context.Context, input SuggestionListInput) (SuggestionList, error) {
	result := SuggestionList{}
	raw, err := this.post(ctx, "/api/v1/suggestions/list", input, "")
	if err != nil {
		return result, err
	}
	err = json.Unmarshal(raw, &result)
	return result, err
}

// Get - 建议详情（触发浏览去重计数；含处置时间线与待办摘要）。
func (this *SuggestionService) Get(ctx context.Context, suggestionNo, authorKey string) (SuggestionDetail, error) {
	result := SuggestionDetail{}
	raw, err := this.post(ctx, "/api/v1/suggestions/get", map[string]string{
		"suggestionNo": suggestionNo, "authorKey": authorKey,
	}, "")
	if err != nil {
		return result, err
	}
	var payload struct {
		Detail SuggestionDetail `json:"detail"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return result, err
	}
	return payload.Detail, nil
}

// ListComments - 评论分页（顶层 + 内嵌前 3 条回复 + replyCount；repliesOf 拉某顶层全量回复）。
func (this *SuggestionService) ListComments(ctx context.Context, suggestionNo string, page, limit int, repliesOf string) (SuggestionCommentList, error) {
	result := SuggestionCommentList{}
	input := map[string]any{"suggestionNo": suggestionNo, "page": page, "limit": limit}
	if repliesOf != "" {
		input["repliesOf"] = repliesOf
	}
	raw, err := this.post(ctx, "/api/v1/suggestions/comments/list", input, "")
	if err != nil {
		return result, err
	}
	err = json.Unmarshal(raw, &result)
	return result, err
}

// CreateComment - 发表评论/回复（两层模型自动归位；幂等键缺省自动生成）。
func (this *SuggestionService) CreateComment(ctx context.Context, input SuggestionCommentInput) (SuggestionCommentResult, error) {
	result := SuggestionCommentResult{}
	requestId := core.ResolveRequestID("", "")
	raw, err := this.post(ctx, "/api/v1/suggestions/comments/create", input, requestId)
	if err != nil {
		return result, err
	}
	err = json.Unmarshal(raw, &result)
	return result, err
}

// DeleteComment - 删除本人评论（软删保楼层；重复删除幂等成功）。
func (this *SuggestionService) DeleteComment(ctx context.Context, commentNo, authorKey string) error {
	_, err := this.post(ctx, "/api/v1/suggestions/comments/delete", map[string]string{
		"commentNo": commentNo, "authorKey": authorKey,
	}, "")
	return err
}

// Vote - 投票/改票/取消（目标状态幂等；终态建议服务端拒绝）。
func (this *SuggestionService) Vote(ctx context.Context, input SuggestionVoteInput) (SuggestionVoteResult, error) {
	result := SuggestionVoteResult{}
	raw, err := this.post(ctx, "/api/v1/suggestions/vote", input, "")
	if err != nil {
		return result, err
	}
	err = json.Unmarshal(raw, &result)
	return result, err
}

// MyList - 我的建议分页（authorKey 必填；含本人隐藏条目与 hiddenReason）。
func (this *SuggestionService) MyList(ctx context.Context, input SuggestionMyListInput) (SuggestionList, error) {
	result := SuggestionList{}
	raw, err := this.post(ctx, "/api/v1/suggestions/my", input, "")
	if err != nil {
		return result, err
	}
	err = json.Unmarshal(raw, &result)
	return result, err
}

// Roadmap - 公开路线图（todos / adopted / done / shipped 四段）。
func (this *SuggestionService) Roadmap(ctx context.Context, input SuggestionRoadmapInput) (SuggestionRoadmap, error) {
	result := SuggestionRoadmap{}
	raw, err := this.post(ctx, "/api/v1/suggestions/roadmap", input, "")
	if err != nil {
		return result, err
	}
	err = json.Unmarshal(raw, &result)
	return result, err
}

// UploadImage - 建议附件上传（HTTP multipart / gRPC client-streaming；图片 ≤2MB、视频 ≤20MB）。
// 名称沿用 UploadImage 保持兼容，语义已扩展为「图片或视频附件」。
// 幂等键缺省自动生成；传输层直接返回与 HTTP 同形的 {code,msg,data} 信封原文。
func (this *SuggestionService) UploadImage(ctx context.Context, input SuggestionUploadInput) (SuggestionUploadResult, error) {
	result := SuggestionUploadResult{}
	if err := this.ensureActivated(); err != nil {
		return result, err
	}
	if input.Reader == nil {
		return result, errors.New("suggestion: 附件内容不能为空")
	}
	if input.Size <= 0 {
		return result, errors.New("suggestion: 附件大小（Size）必填")
	}
	requestId := core.ResolveRequestID("", "")
	_, raw, err := this.client.transport.UploadSuggestionImage(ctx, suggestionImageMeta{
		Name: strings.TrimSpace(input.Name), Size: input.Size,
		AuthorKey: strings.TrimSpace(input.AuthorKey), Nickname: strings.TrimSpace(input.Nickname),
	}, input.Reader, requestId)
	if err != nil {
		return result, err
	}
	data, err := core.ParseEnvelope(raw)
	if err != nil {
		return result, err
	}
	if err := json.Unmarshal(data, &result); err != nil {
		return result, fmt.Errorf("suggestion: 上传响应解析失败：%w", err)
	}
	return result, nil
}
