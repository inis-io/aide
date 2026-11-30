package runtime

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"

	apis "github.com/inis-io/aide/licence/apis"
	suggestionv1 "github.com/inis-io/aide/licence/proto/suggestion/v1"

	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// 建议反馈运行面 12 条 unary RPC 的传输绑定（proto/suggestion/v1/protocol-matrix.yaml 第 2/3 列
// 一一对应）：业务语义在 runtime/suggestion.go 只写一份（HTTP 同形 JSON 体），本文件只做
// proto ↔ 信封翻译；失败经 suggestionFailureEnvelope 合成与 HTTP 失败信封同形的
// {code,msg,detail}（业务码取 errdetails.ErrorInfo.Reason，与 licen-hub
// grpc/suggestion/v1 的 serviceError 同口径）。
// UploadImage 为 client-streaming，独立走 UploadSuggestionImage（canonical 只覆盖首帧 meta）。
// 分文件原因：runtime-transport-grpc.go 已承载 licence/apis/star/plan 四域绑定，建议域独立成文件
// 便于矩阵门禁按文件定位与后续维护。

// sgtEnvelope - 建议运行面成功信封：{code:0, msg:"ok", data:…}（与 licen-hub 建议运行面
// runtimeJSON 同形）；业务层只解析 data。
func sgtEnvelope(data map[string]any) (int, []byte, error) {
	return marshalMap(map[string]any{"code": 0, "msg": "ok", "data": data})
}

// suggestionFailureEnvelope - gRPC 业务错误 → 与 HTTP 失败信封同形的 JSON + HTTP 等价状态码
// （口径与 starFailureEnvelope 完全一致，仅错误文本前缀为 suggestion）。
func suggestionFailureEnvelope(err error) (int, []byte, error) {

	grpcStatus := status.Convert(err)
	switch grpcStatus.Code() {
	case codes.Canceled:
		return 0, nil, fmt.Errorf("suggestion: 调用已取消：%w", context.Canceled)
	case codes.DeadlineExceeded:
		return 0, nil, fmt.Errorf("suggestion: 调用已超时：%w", context.DeadlineExceeded)
	case codes.Unavailable:
		return 0, nil, err
	}
	code := apisCodeByGRPCStatus(grpcStatus.Code())
	detail := map[string]any{}
	for _, item := range grpcStatus.Details() {
		info, ok := item.(*errdetails.ErrorInfo)
		if !ok {
			continue
		}
		if info.GetReason() != "" {
			code = info.GetReason()
		}
		for key, value := range info.GetMetadata() {
			detail[key] = value
		}
		break
	}
	body := map[string]any{"code": code, "msg": grpcStatus.Message()}
	if len(detail) > 0 {
		body["detail"] = detail
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return 0, nil, err
	}
	return apis.HTTPStatusByCode(code), raw, nil
}

// sgtTodoRefMap - 待办摘要 proto → 信封条目（未关联返回 nil，序列化时缺省）。
func sgtTodoRefMap(ref *suggestionv1.SgtTodoRef) map[string]any {
	if ref == nil {
		return nil
	}
	return map[string]any{
		"todoNo": ref.GetTodoNo(), "title": ref.GetTitle(), "status": ref.GetStatus(),
		"progress": ref.GetProgress(), "planVersion": ref.GetPlanVersion(),
	}
}

// sgtItemMap - 建议条目 proto → 信封条目（camelCase 键与 HTTP 侧逐字一致）。
func sgtItemMap(item *suggestionv1.SgtSuggestionItem) map[string]any {
	row := map[string]any{
		"suggestionNo": item.GetSuggestionNo(), "groupId": item.GetGroupId(), "title": item.GetTitle(),
		"summary": item.GetSummary(), "coverImage": item.GetCoverImage(), "status": item.GetStatus(),
		"likes": item.GetLikes(), "dislikes": item.GetDislikes(), "comments": item.GetComments(),
		"views": item.GetViews(), "hotScore": item.GetHotScore(), "isPinned": item.GetIsPinned(),
		"authorName": item.GetAuthorName(), "authorAvatar": item.GetAuthorAvatar(),
		"createAt": item.GetCreateAt(), "myVote": item.GetMyVote(),
	}
	if item.GetTodo() != nil {
		row["todo"] = sgtTodoRefMap(item.GetTodo())
	}
	if item.GetHiddenReason() != "" {
		row["hiddenReason"] = item.GetHiddenReason()
	}
	return row
}

// sgtItemsMap - 建议条目批量映射。
func sgtItemsMap(items []*suggestionv1.SgtSuggestionItem) []map[string]any {
	result := make([]map[string]any, 0, len(items))
	for _, item := range items {
		result = append(result, sgtItemMap(item))
	}
	return result
}

// sgtDetailMap - 建议详情 proto → 信封 data（Get 返回 {detail:…}）。
func sgtDetailMap(detail *suggestionv1.SgtSuggestionDetail) map[string]any {
	images := make([]map[string]any, 0, len(detail.GetImages()))
	for _, image := range detail.GetImages() {
		images = append(images, map[string]any{
			"fileNo": image.GetFileNo(), "url": image.GetUrl(), "name": image.GetName(), "size": image.GetSize(), "mime": image.GetMime(),
		})
	}
	logs := make([]map[string]any, 0, len(detail.GetStatusLogs()))
	for _, log := range detail.GetStatusLogs() {
		logs = append(logs, map[string]any{
			"fromStatus": log.GetFromStatus(), "toStatus": log.GetToStatus(), "remark": log.GetRemark(),
			"operatorView": log.GetOperatorView(), "createAt": log.GetCreateAt(),
		})
	}
	row := map[string]any{
		"suggestionNo": detail.GetSuggestionNo(), "groupId": detail.GetGroupId(), "title": detail.GetTitle(),
		"content": detail.GetContent(), "images": images, "status": detail.GetStatus(),
		"likes": detail.GetLikes(), "dislikes": detail.GetDislikes(), "comments": detail.GetComments(),
		"views": detail.GetViews(), "hotScore": detail.GetHotScore(), "isPinned": detail.GetIsPinned(),
		"authorName": detail.GetAuthorName(), "authorAvatar": detail.GetAuthorAvatar(),
		"createAt": detail.GetCreateAt(), "myVote": detail.GetMyVote(), "statusLogs": logs,
		"isEditable": detail.GetIsEditable(),
	}
	if detail.GetTodo() != nil {
		row["todo"] = sgtTodoRefMap(detail.GetTodo())
	}
	if detail.GetHiddenReason() != "" {
		row["hiddenReason"] = detail.GetHiddenReason()
	}
	return row
}

// sgtCommentMap - 评论 proto → 信封条目（递归回复）。
func sgtCommentMap(item *suggestionv1.SgtComment) map[string]any {
	replies := make([]map[string]any, 0, len(item.GetReplies()))
	for _, reply := range item.GetReplies() {
		replies = append(replies, sgtCommentMap(reply))
	}
	row := map[string]any{
		"commentNo": item.GetCommentNo(), "rootCommentNo": item.GetRootCommentNo(),
		"parentCommentNo": item.GetParentCommentNo(), "authorType": item.GetAuthorType(),
		"authorName": item.GetAuthorName(), "authorAvatar": item.GetAuthorAvatar(),
		"official": item.GetOfficial(), "content": item.GetContent(), "isDeleted": item.GetIsDeleted(),
		"createAt": item.GetCreateAt(), "replyCount": item.GetReplyCount(),
	}
	if len(replies) > 0 {
		row["replies"] = replies
	}
	return row
}

// sgtRoadmapTodoMap - 路线图待办卡片 proto → 信封条目。
func sgtRoadmapTodoMap(item *suggestionv1.SgtRoadmapTodo) map[string]any {
	suggestions := make([]map[string]any, 0, len(item.GetSuggestions()))
	for _, row := range item.GetSuggestions() {
		suggestions = append(suggestions, map[string]any{
			"suggestionNo": row.GetSuggestionNo(), "title": row.GetTitle(), "status": row.GetStatus(),
			"likes": row.GetLikes(), "dislikes": row.GetDislikes(),
		})
	}
	return map[string]any{
		"todoNo": item.GetTodoNo(), "title": item.GetTitle(), "note": item.GetNote(),
		"progress": item.GetProgress(), "priority": item.GetPriority(), "status": item.GetStatus(),
		"planVersion": item.GetPlanVersion(), "deadline": item.GetDeadline(), "doneAt": item.GetDoneAt(),
		"suggestions": suggestions,
	}
}

// roundTripSuggestion - 建议反馈运行面 gRPC 分支（RoundTrip → roundTripExtended →
// roundTripStar → 本函数；未命中转 roundTripPlan）。
func (this *grpcRuntimeTransport) roundTripSuggestion(ctx context.Context, method, path, requestURI string, body []byte, withSign bool) (int, []byte, error) {
	switch method + " " + path {
	case http.MethodPost + " " + "/api/v1/suggestions/groups/list":
		request := &suggestionv1.SgtListGroupsRequest{}
		callCtx, cancel, err := this.invokeContext(ctx, suggestionv1.SuggestionRuntimeService_ListGroups_FullMethodName, request, withSign)
		if err != nil {
			return 0, nil, err
		}
		defer cancel()
		response, err := this.suggestion.ListGroups(callCtx, request)
		if err != nil {
			return suggestionFailureEnvelope(err)
		}
		groups := make([]map[string]any, 0, len(response.GetGroups()))
		for _, item := range response.GetGroups() {
			groups = append(groups, map[string]any{
				"groupId": item.GetGroupId(), "name": item.GetName(), "description": item.GetDescription(),
				"sort": item.GetSort(), "isDefault": item.GetIsDefault(),
			})
		}
		return sgtEnvelope(map[string]any{"groups": groups})

	case http.MethodPost + " " + "/api/v1/suggestions/create":
		var input SuggestionCreateInput
		if err := json.Unmarshal(body, &input); err != nil {
			return 0, nil, err
		}
		request := &suggestionv1.SgtCreateRequest{
			GroupId: int32(input.GroupId), Title: input.Title, Content: input.Content,
			ImageFileNos: input.ImageFileNos, AuthorKey: input.AuthorKey,
			Nickname: input.Nickname, Avatar: input.Avatar,
		}
		callCtx, cancel, err := this.invokeContext(ctx, suggestionv1.SuggestionRuntimeService_Create_FullMethodName, request, withSign)
		if err != nil {
			return 0, nil, err
		}
		defer cancel()
		response, err := this.suggestion.Create(callCtx, request)
		if err != nil {
			return suggestionFailureEnvelope(err)
		}
		return sgtEnvelope(map[string]any{"suggestionNo": response.GetSuggestionNo(), "status": response.GetStatus()})

	case http.MethodPost + " " + "/api/v1/suggestions/update":
		var input SuggestionUpdateInput
		if err := json.Unmarshal(body, &input); err != nil {
			return 0, nil, err
		}
		request := &suggestionv1.SgtUpdateRequest{
			SuggestionNo: input.SuggestionNo, Title: input.Title, Content: input.Content,
			ImageFileNos: input.ImageFileNos, AuthorKey: input.AuthorKey,
		}
		callCtx, cancel, err := this.invokeContext(ctx, suggestionv1.SuggestionRuntimeService_Update_FullMethodName, request, withSign)
		if err != nil {
			return 0, nil, err
		}
		defer cancel()
		if _, err = this.suggestion.Update(callCtx, request); err != nil {
			return suggestionFailureEnvelope(err)
		}
		return sgtEnvelope(map[string]any{})

	case http.MethodPost + " " + "/api/v1/suggestions/withdraw":
		var input struct {
			SuggestionNo string `json:"suggestionNo"`
			AuthorKey    string `json:"authorKey"`
		}
		if err := json.Unmarshal(body, &input); err != nil {
			return 0, nil, err
		}
		request := &suggestionv1.SgtWithdrawRequest{SuggestionNo: input.SuggestionNo, AuthorKey: input.AuthorKey}
		callCtx, cancel, err := this.invokeContext(ctx, suggestionv1.SuggestionRuntimeService_Withdraw_FullMethodName, request, withSign)
		if err != nil {
			return 0, nil, err
		}
		defer cancel()
		if _, err = this.suggestion.Withdraw(callCtx, request); err != nil {
			return suggestionFailureEnvelope(err)
		}
		return sgtEnvelope(map[string]any{})

	case http.MethodPost + " " + "/api/v1/suggestions/list":
		var input SuggestionListInput
		if err := json.Unmarshal(body, &input); err != nil {
			return 0, nil, err
		}
		request := &suggestionv1.SgtListRequest{
			GroupId: int32(input.GroupId), Status: input.Status, Sort: input.Sort, Keyword: input.Keyword,
			Page: int32(input.Page), Limit: int32(input.Limit), AuthorKey: input.AuthorKey,
		}
		callCtx, cancel, err := this.invokeContext(ctx, suggestionv1.SuggestionRuntimeService_List_FullMethodName, request, withSign)
		if err != nil {
			return 0, nil, err
		}
		defer cancel()
		response, err := this.suggestion.List(callCtx, request)
		if err != nil {
			return suggestionFailureEnvelope(err)
		}
		return sgtEnvelope(map[string]any{
			"items": sgtItemsMap(response.GetItems()), "page": response.GetPage(),
			"limit": response.GetLimit(), "total": response.GetTotal(),
		})

	case http.MethodPost + " " + "/api/v1/suggestions/get":
		var input struct {
			SuggestionNo string `json:"suggestionNo"`
			AuthorKey    string `json:"authorKey"`
		}
		if err := json.Unmarshal(body, &input); err != nil {
			return 0, nil, err
		}
		request := &suggestionv1.SgtGetRequest{SuggestionNo: input.SuggestionNo, AuthorKey: input.AuthorKey}
		callCtx, cancel, err := this.invokeContext(ctx, suggestionv1.SuggestionRuntimeService_Get_FullMethodName, request, withSign)
		if err != nil {
			return 0, nil, err
		}
		defer cancel()
		response, err := this.suggestion.Get(callCtx, request)
		if err != nil {
			return suggestionFailureEnvelope(err)
		}
		return sgtEnvelope(map[string]any{"detail": sgtDetailMap(response.GetDetail())})

	case http.MethodPost + " " + "/api/v1/suggestions/comments/list":
		var input struct {
			SuggestionNo string `json:"suggestionNo"`
			Page         int32  `json:"page"`
			Limit        int32  `json:"limit"`
			RepliesOf    string `json:"repliesOf"`
		}
		if err := json.Unmarshal(body, &input); err != nil {
			return 0, nil, err
		}
		request := &suggestionv1.SgtListCommentsRequest{
			SuggestionNo: input.SuggestionNo, Page: input.Page, Limit: input.Limit, RepliesOf: input.RepliesOf,
		}
		callCtx, cancel, err := this.invokeContext(ctx, suggestionv1.SuggestionRuntimeService_ListComments_FullMethodName, request, withSign)
		if err != nil {
			return 0, nil, err
		}
		defer cancel()
		response, err := this.suggestion.ListComments(callCtx, request)
		if err != nil {
			return suggestionFailureEnvelope(err)
		}
		comments := make([]map[string]any, 0, len(response.GetComments()))
		for _, item := range response.GetComments() {
			comments = append(comments, sgtCommentMap(item))
		}
		return sgtEnvelope(map[string]any{
			"comments": comments, "page": response.GetPage(), "limit": response.GetLimit(), "total": response.GetTotal(),
		})

	case http.MethodPost + " " + "/api/v1/suggestions/comments/create":
		var input SuggestionCommentInput
		if err := json.Unmarshal(body, &input); err != nil {
			return 0, nil, err
		}
		request := &suggestionv1.SgtCreateCommentRequest{
			SuggestionNo: input.SuggestionNo, Content: input.Content, ParentCommentNo: input.ParentCommentNo,
			AuthorKey: input.AuthorKey, Nickname: input.Nickname, Avatar: input.Avatar,
		}
		callCtx, cancel, err := this.invokeContext(ctx, suggestionv1.SuggestionRuntimeService_CreateComment_FullMethodName, request, withSign)
		if err != nil {
			return 0, nil, err
		}
		defer cancel()
		response, err := this.suggestion.CreateComment(callCtx, request)
		if err != nil {
			return suggestionFailureEnvelope(err)
		}
		return sgtEnvelope(map[string]any{"commentNo": response.GetCommentNo()})

	case http.MethodPost + " " + "/api/v1/suggestions/comments/delete":
		var input struct {
			CommentNo string `json:"commentNo"`
			AuthorKey string `json:"authorKey"`
		}
		if err := json.Unmarshal(body, &input); err != nil {
			return 0, nil, err
		}
		request := &suggestionv1.SgtDeleteCommentRequest{CommentNo: input.CommentNo, AuthorKey: input.AuthorKey}
		callCtx, cancel, err := this.invokeContext(ctx, suggestionv1.SuggestionRuntimeService_DeleteComment_FullMethodName, request, withSign)
		if err != nil {
			return 0, nil, err
		}
		defer cancel()
		if _, err = this.suggestion.DeleteComment(callCtx, request); err != nil {
			return suggestionFailureEnvelope(err)
		}
		return sgtEnvelope(map[string]any{})

	case http.MethodPost + " " + "/api/v1/suggestions/vote":
		var input SuggestionVoteInput
		if err := json.Unmarshal(body, &input); err != nil {
			return 0, nil, err
		}
		request := &suggestionv1.SgtVoteRequest{
			SuggestionNo: input.SuggestionNo, AuthorKey: input.AuthorKey, Value: int32(input.Value),
		}
		callCtx, cancel, err := this.invokeContext(ctx, suggestionv1.SuggestionRuntimeService_Vote_FullMethodName, request, withSign)
		if err != nil {
			return 0, nil, err
		}
		defer cancel()
		response, err := this.suggestion.Vote(callCtx, request)
		if err != nil {
			return suggestionFailureEnvelope(err)
		}
		return sgtEnvelope(map[string]any{
			"likes": response.GetLikes(), "dislikes": response.GetDislikes(), "myVote": response.GetMyVote(),
		})

	case http.MethodPost + " " + "/api/v1/suggestions/my":
		var input SuggestionMyListInput
		if err := json.Unmarshal(body, &input); err != nil {
			return 0, nil, err
		}
		request := &suggestionv1.SgtMyListRequest{
			AuthorKey: input.AuthorKey, Page: int32(input.Page), Limit: int32(input.Limit),
		}
		callCtx, cancel, err := this.invokeContext(ctx, suggestionv1.SuggestionRuntimeService_MyList_FullMethodName, request, withSign)
		if err != nil {
			return 0, nil, err
		}
		defer cancel()
		response, err := this.suggestion.MyList(callCtx, request)
		if err != nil {
			return suggestionFailureEnvelope(err)
		}
		return sgtEnvelope(map[string]any{
			"items": sgtItemsMap(response.GetItems()), "page": response.GetPage(),
			"limit": response.GetLimit(), "total": response.GetTotal(),
		})

	case http.MethodPost + " " + "/api/v1/suggestions/roadmap":
		var input SuggestionRoadmapInput
		if err := json.Unmarshal(body, &input); err != nil {
			return 0, nil, err
		}
		request := &suggestionv1.SgtRoadmapRequest{
			DonePage: int32(input.DonePage), DoneLimit: int32(input.DoneLimit),
		}
		callCtx, cancel, err := this.invokeContext(ctx, suggestionv1.SuggestionRuntimeService_Roadmap_FullMethodName, request, withSign)
		if err != nil {
			return 0, nil, err
		}
		defer cancel()
		response, err := this.suggestion.Roadmap(callCtx, request)
		if err != nil {
			return suggestionFailureEnvelope(err)
		}
		todos := make([]map[string]any, 0, len(response.GetTodos()))
		for _, item := range response.GetTodos() {
			todos = append(todos, sgtRoadmapTodoMap(item))
		}
		done := make([]map[string]any, 0, len(response.GetDone()))
		for _, item := range response.GetDone() {
			done = append(done, sgtRoadmapTodoMap(item))
		}
		return sgtEnvelope(map[string]any{
			"todos": todos, "adopted": sgtItemsMap(response.GetAdopted()), "done": done,
			"shipped":      sgtItemsMap(response.GetShipped()),
			"adoptedTotal": response.GetAdoptedTotal(), "shippedTotal": response.GetShippedTotal(),
			"doneTotal": response.GetDoneTotal(),
		})
	}
	return this.roundTripPlan(ctx, method, path, requestURI, body, withSign)
}

// UploadSuggestionImage - 建议图片上传 gRPC client-streaming 实现：
// 首帧 meta（canonical 只覆盖首帧的确定性序列化）+ 后续 64KB 数据帧；不把整张图片读入单条 message。
func (this *grpcRuntimeTransport) UploadSuggestionImage(ctx context.Context, meta suggestionImageMeta, reader io.Reader, requestId string) (int, []byte, error) {
	first := &suggestionv1.SgtUploadImageRequest{
		Payload: &suggestionv1.SgtUploadImageRequest_Meta{Meta: &suggestionv1.SgtUploadImageMeta{
			Name: meta.Name, Size: meta.Size, AuthorKey: meta.AuthorKey, Nickname: meta.Nickname,
		}},
	}
	callCtx, cancel, err := this.invokeContext(ctx, suggestionv1.SuggestionRuntimeService_UploadImage_FullMethodName, first, true)
	if err != nil {
		return 0, nil, err
	}
	defer cancel()
	stream, err := this.suggestion.UploadImage(callCtx)
	if err != nil {
		return 0, nil, err
	}
	if err := stream.Send(first); err != nil {
		return 0, nil, err
	}
	buffer := make([]byte, 64*1024)
	for {
		n, readErr := reader.Read(buffer)
		if n > 0 {
			chunk := make([]byte, n)
			copy(chunk, buffer[:n])
			if err := stream.Send(&suggestionv1.SgtUploadImageRequest{
				Payload: &suggestionv1.SgtUploadImageRequest_Chunk{Chunk: chunk},
			}); err != nil {
				return 0, nil, err
			}
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			return 0, nil, readErr
		}
	}
	response, err := stream.CloseAndRecv()
	if err != nil {
		return suggestionFailureEnvelope(err)
	}
	return sgtEnvelope(map[string]any{"fileNo": response.GetFileNo(), "url": response.GetUrl()})
}
