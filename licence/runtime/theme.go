package runtime

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/inis-io/aide/licence/apis/core"
	LicenceProtocol "github.com/inis-io/aide/licence/protocol"
)

// 本文件承载主题商城运行面的 SDK 公开方法（08 设计方案 §6.7 / 08-1 §4.8）：
// 目录 / 详情 / 同步 / 领取 / 上报 / 过程日志 / 主题订单（下单/查单/取消/分页）+ 主题包下载。
// 业务语义只写一份：公开方法 → themeCall（未激活本地闸门）→ 根 Client doRequest（withSign=true）→
// 传输层 switch 双侧 case（HTTP 直发 / gRPC 映射为同形信封）。
// ThemeTicket 与 keyset 在 gRPC 侧以原始 JSON 字节传递，SDK 不做重序列化。
// 主题订单幂等键：下单 = requestId（显式传入优先，缺省经 core.ResolveRequestID 自动生成 req_ 前缀键
// 并在结果中回显供对账），取消 = 订单号；均经 X-Request-Id 头 / metadata x-request-id 透传，
// 不进任何签名 canonical。金额线上一律 float64 元（服务端内部为万分，边界换算由服务端负责）。
//
// 下载（DownloadThemePackage）属文件传输例外（同发布物下载，08-1 §4.7）：不经传输层 switch，
// gRPC 传输的客户端同样走 HTTP；清单内相对路径按平台代理签名，绝对 URL（OSS/CDN 预签名）裸 GET。

// ErrThemeNotActivated - 主题运行面未激活闸门：无 activation token 或授权状态非放行态时，
// Theme* 方法直接返回本错误（不发请求）；服务端凭证校验仍是最终边界。
var ErrThemeNotActivated = errors.New("theme: 许可证未激活或授权状态不可用")

// 主题同步状态（与平台逐字一致）
const (
	// ThemeStateOK - 授权正常
	ThemeStateOK = "ok"
	// ThemeStateEntitlementRequired - 无权益或已迁走
	ThemeStateEntitlementRequired = "entitlement_required"
	// ThemeStateRevoked - 退款或违规吊销
	ThemeStateRevoked = "revoked"
	// ThemeStateIncompatible - 宿主版本不在兼容范围
	ThemeStateIncompatible = "incompatible"
	// ThemeStateNotFound - 不泄露存在性的模糊码
	ThemeStateNotFound = "not_found"
)

// ThemeCatalogItem - 主题目录项（不含正文）
type ThemeCatalogItem struct {
	ThemeNo       string   `json:"themeNo"`
	Code          string   `json:"code"`
	Name          string   `json:"name"`
	Summary       string   `json:"summary"`
	Covers        []string `json:"covers"`
	Category      string   `json:"category"`
	IsFree        bool     `json:"isFree"`
	Price         float64  `json:"price"`
	LatestVersion string   `json:"latestVersion"`
	TrialEnabled  bool     `json:"trialEnabled"`
	Owned         bool     `json:"owned"`
	// PointsDeductEnabled / PointsDeductRate - 积分抵扣配置（作者开关 + 抵扣比例 0~30%，100 积分 = 1 元）
	PointsDeductEnabled bool `json:"pointsDeductEnabled"`
	PointsDeductRate    int  `json:"pointsDeductRate"`
}

// ThemeCatalogResult - 主题目录分页
type ThemeCatalogResult struct {
	Data  []ThemeCatalogItem `json:"data"`
	Count int64              `json:"count"`
	Page  int                `json:"page"`
}

// ThemeTakeVersion - 近期版本说明
type ThemeTakeVersion struct {
	Version    string `json:"version"`
	Changelog  string `json:"changelog"`
	ReleasedAt int64  `json:"releasedAt"`
	HostRange  string `json:"hostRange"`
}

// ThemeTakeResult - 主题详情
type ThemeTakeResult struct {
	ThemeNo             string             `json:"themeNo"`
	Code                string             `json:"code"`
	Name                string             `json:"name"`
	Summary             string             `json:"summary"`
	Content             string             `json:"content"`
	Covers              []string           `json:"covers"`
	PreviewUrl          string             `json:"previewUrl"`
	Category            string             `json:"category"`
	LicenseNote         string             `json:"licenseNote"`
	IsFree              bool               `json:"isFree"`
	Price               float64            `json:"price"`
	PointsDeductEnabled bool               `json:"pointsDeductEnabled"`
	PointsDeductRate    int                `json:"pointsDeductRate"`
	Versions            []ThemeTakeVersion `json:"versions"`
}

// ThemeInstalled - 已装主题上报项
type ThemeInstalled struct {
	Code    string `json:"code"`
	Version string `json:"version"`
	Active  bool   `json:"active"`
}

// ThemeGrant - 站点权益摘要
type ThemeGrant struct {
	Mode      string `json:"mode"`
	Source    string `json:"source"`
	ExpiresAt int64  `json:"expiresAt"`
}

// ThemeSyncItem - 逐主题同步结果（五件套）
type ThemeSyncItem struct {
	Code           string          `json:"code"`
	State          string          `json:"state"`
	Grant          *ThemeGrant     `json:"grant,omitempty"`
	InstalledState string          `json:"installedState,omitempty"`
	Ticket         json.RawMessage `json:"ticket,omitempty"`
	Update         json.RawMessage `json:"update,omitempty"`
}

// ThemeSyncResult - 主题同步响应（Keyset 为原始 JSON）
type ThemeSyncResult struct {
	Themes []ThemeSyncItem
	Keyset json.RawMessage
}

// ThemeSyncInput - 同步入参
type ThemeSyncInput struct {
	HostVersion string
	Installed   []ThemeInstalled
}

// ThemeReportInput - 安装结果上报
type ThemeReportInput struct {
	Code          string
	Version       string
	FromVersion   string
	TargetVersion string
	Active        bool
	Status        string
	Message       string
	Logs          []string
}

// themeCall - 主题运行面公共调用：本地未激活闸门 + 统一信封解析。
func (this *Client) themeCall(ctx context.Context, method, path string, body []byte) (json.RawMessage, error) {
	this.mu.RLock()
	token := this.state.ActivationToken
	status := this.state.Status
	this.mu.RUnlock()
	if token == "" || !LicenceProtocol.PassThrough(status) {
		return nil, ErrThemeNotActivated
	}
	_, raw, err := this.doRequest(ctx, method, path, body, true)
	if err != nil {
		return nil, err
	}
	return core.ParseEnvelope(raw)
}

// ThemeCatalog - 在售主题目录（只读，支持分类/关键词）。
func (this *Client) ThemeCatalog(ctx context.Context, page, limit int, category, keyword string) (ThemeCatalogResult, error) {
	query := url.Values{}
	if page > 0 {
		query.Set("page", fmt.Sprintf("%d", page))
	}
	if limit > 0 {
		query.Set("limit", fmt.Sprintf("%d", limit))
	}
	if category != "" {
		query.Set("category", category)
	}
	if keyword != "" {
		query.Set("keyword", keyword)
	}
	path := "/api/v1/themes/catalog"
	if encoded := query.Encode(); encoded != "" {
		path += "?" + encoded
	}
	data, err := this.themeCall(ctx, http.MethodGet, path, nil)
	if err != nil {
		return ThemeCatalogResult{}, err
	}
	var result ThemeCatalogResult
	if err = json.Unmarshal(data, &result); err != nil {
		return ThemeCatalogResult{}, fmt.Errorf("theme: catalog 响应解析失败：%w", err)
	}
	if result.Data == nil {
		result.Data = make([]ThemeCatalogItem, 0)
	}
	return result, nil
}

// ThemeTake - 主题详情（介绍取当前生效档案修订；不含买家数据）。
func (this *Client) ThemeTake(ctx context.Context, code string) (ThemeTakeResult, error) {
	code = strings.TrimSpace(code)
	if code == "" {
		return ThemeTakeResult{}, errors.New("theme: 主题键不能为空")
	}
	data, err := this.themeCall(ctx, http.MethodGet, "/api/v1/themes/take?code="+url.QueryEscape(code), nil)
	if err != nil {
		return ThemeTakeResult{}, err
	}
	var result ThemeTakeResult
	if err = json.Unmarshal(data, &result); err != nil {
		return ThemeTakeResult{}, fmt.Errorf("theme: take 响应解析失败：%w", err)
	}
	return result, nil
}

// ThemeSync - 上报已装主题，换取授权清单与可用更新（Sync 兼心跳）。
func (this *Client) ThemeSync(ctx context.Context, input ThemeSyncInput) (ThemeSyncResult, error) {
	installed := input.Installed
	if installed == nil {
		installed = make([]ThemeInstalled, 0)
	}
	body, err := json.Marshal(map[string]any{
		"hostVersion": strings.TrimSpace(input.HostVersion),
		"installed":   installed,
	})
	if err != nil {
		return ThemeSyncResult{}, err
	}
	data, err := this.themeCall(ctx, http.MethodPost, "/api/v1/themes/sync", body)
	if err != nil {
		return ThemeSyncResult{}, err
	}
	var payload struct {
		Themes []ThemeSyncItem `json:"themes"`
		Keyset json.RawMessage `json:"keyset"`
	}
	if err = json.Unmarshal(data, &payload); err != nil {
		return ThemeSyncResult{}, fmt.Errorf("theme: sync 响应解析失败：%w", err)
	}
	return ThemeSyncResult{Themes: payload.Themes, Keyset: payload.Keyset}, nil
}

// ThemeAcquire - 领取免费主题（mode 缺省 free；已有权益原样返回授权清单）。
func (this *Client) ThemeAcquire(ctx context.Context, code, mode string) (json.RawMessage, error) {
	code = strings.TrimSpace(code)
	if code == "" {
		return nil, errors.New("theme: 主题键不能为空")
	}
	if mode == "" {
		mode = "free"
	}
	body, err := json.Marshal(map[string]any{"code": code, "mode": mode})
	if err != nil {
		return nil, err
	}
	data, err := this.themeCall(ctx, http.MethodPost, "/api/v1/themes/acquire", body)
	if err != nil {
		return nil, err
	}
	var payload struct {
		Ticket json.RawMessage `json:"ticket"`
	}
	if err = json.Unmarshal(data, &payload); err != nil {
		return nil, fmt.Errorf("theme: acquire 响应解析失败：%w", err)
	}
	if len(payload.Ticket) > 0 {
		return payload.Ticket, nil
	}
	// 兼容旧平台把信封直接放在 data 根（历史实现）；新平台统一 {ticket} 包装。
	if len(data) > 0 && strings.HasPrefix(strings.TrimSpace(string(data)), "{") {
		return data, nil
	}
	return nil, errors.New("theme: acquire 响应缺少授权清单")
}

// ThemeReport - 安装/升级/回滚/卸载结果上报。
func (this *Client) ThemeReport(ctx context.Context, input ThemeReportInput) error {
	logs := input.Logs
	if logs == nil {
		logs = make([]string, 0)
	}
	body, err := json.Marshal(map[string]any{
		"code": input.Code, "version": input.Version,
		"fromVersion": input.FromVersion, "targetVersion": input.TargetVersion,
		"active": input.Active, "status": input.Status,
		"message": input.Message, "logs": logs,
	})
	if err != nil {
		return err
	}
	_, err = this.themeCall(ctx, http.MethodPost, "/api/v1/themes/report", body)
	return err
}

// ThemeAppendLogs - 安装过程日志追加（追加到最近一条升级记录）。
func (this *Client) ThemeAppendLogs(ctx context.Context, code, version string, logs []string) error {
	if logs == nil {
		logs = make([]string, 0)
	}
	body, err := json.Marshal(map[string]any{"code": code, "version": version, "logs": logs})
	if err != nil {
		return err
	}
	_, err = this.themeCall(ctx, http.MethodPost, "/api/v1/themes/logs", body)
	return err
}

// ============================= 主题订单（站内直购） =============================

// 主题订单状态机（与平台逐字一致）
const (
	// ThemeOrderStatusPending - 待支付（仅该状态可取消）
	ThemeOrderStatusPending = "pending"
	// ThemeOrderStatusPaid - 已支付（权益生效，实例下轮同步即获得授权清单）
	ThemeOrderStatusPaid = "paid"
	// ThemeOrderStatusCancelled - 已取消（仅 pending 可流转到此态）
	ThemeOrderStatusCancelled = "cancelled"
	// ThemeOrderStatusClosed - 已关闭（超期未支付由服务端先查后关）
	ThemeOrderStatusClosed = "closed"
	// ThemeOrderStatusRefunded - 已退款（运营在支付平台侧处理后登记，权益吊销）
	ThemeOrderStatusRefunded = "refunded"
)

// ThemeOrderCreateInput - 主题下单入参（目标许可证 = 凭证定位的本实例所属许可证）
type ThemeOrderCreateInput struct {
	// Code - 主题键（必填，付费主题；免费主题不产生订单，走 ThemeAcquire）
	Code string
	// RequestId - 幂等键（可选；缺省自动生成 req_ 前缀键并在结果中回显。
	// 同一许可证同一 requestId 重复下单返回既有订单，不重复建单）
	RequestId string
	// UsePoints - 是否使用钱包积分抵扣（true 时按主题积分抵扣配置 ≤30% 抵扣，剩余走收银台）
	UsePoints bool
}

// ThemeOrderCreateResult - 主题下单回执
type ThemeOrderCreateResult struct {
	// OrderNo - 订单号（后续 ThemeOrderQuery / ThemeOrderCancel 使用同一单号）
	OrderNo string
	// Amount - 应付金额（元）
	Amount float64
	// PayUrl - inis-pay 收银台链接（引导站点管理员跳转完成支付；仅 pending 有值）
	PayUrl string
	// ExpiredAt - 收银台过期时间（毫秒；超期未支付服务端先查单再关单）
	ExpiredAt int64
	// Status - 订单状态（requestId 幂等重放返回既有订单时可能已是 paid）
	Status string
	// PointsAmount - 积分抵扣金额（元，0 = 未使用积分）
	PointsAmount float64
	// PointsUsed - 积分抵扣数量（界面单位积分，100 积分 = 1 元）
	PointsUsed float64
	// CashAmount - 需收银台支付的现金金额（元，= Amount - PointsAmount）
	CashAmount float64
	// RequestId - 实际生效的幂等键（显式传入的原样回显，缺省的为自动生成值；对账依据）
	RequestId string
}

// themeOrderCreateData - 下单响应 data
type themeOrderCreateData struct {
	OrderNo      string  `json:"orderNo"`
	Amount       float64 `json:"amount"`
	PayUrl       string  `json:"payUrl"`
	ExpiredAt    int64   `json:"expiredAt"`
	Status       string  `json:"status"`
	PointsAmount float64 `json:"pointsAmount"`
	PointsUsed   float64 `json:"pointsUsed"`
	CashAmount   float64 `json:"cashAmount"`
}

// ThemeOrderCreate - 主题下单：创建订单并返回 inis-pay 收银台链接（站内直购主渠道）。
// 目标许可证固定为凭证定位的本实例所属许可证；幂等键 requestId 同时写入请求体与
// X-Request-Id 头 / metadata（服务端防呆：两者不一致即 INVALID_ARGUMENT）。
/**
 * @param ctx context.Context - 调用上下文
 * @param input ThemeOrderCreateInput - 主题键 / 幂等键
 * @return ThemeOrderCreateResult - 订单号 / 金额（元）/ 收银台链接 / 过期时间 / 状态
 * @example：
 * 	result, err := client.ThemeOrderCreate(ctx, licence.ThemeOrderCreateInput{Code: "aurora"})
 */
func (this *Client) ThemeOrderCreate(ctx context.Context, input ThemeOrderCreateInput) (ThemeOrderCreateResult, error) {
	code := strings.TrimSpace(input.Code)
	if code == "" {
		return ThemeOrderCreateResult{}, errors.New("theme: 主题键不能为空")
	}
	requestId := core.ResolveRequestID(input.RequestId)
	body, err := json.Marshal(map[string]any{"code": code, "requestId": requestId, "usePoints": input.UsePoints})
	if err != nil {
		return ThemeOrderCreateResult{}, err
	}
	data, err := this.themeCall(withApisRequestID(ctx, requestId), http.MethodPost, "/api/v1/theme-orders/create", body)
	if err != nil {
		return ThemeOrderCreateResult{}, err
	}
	var payload themeOrderCreateData
	if err = json.Unmarshal(data, &payload); err != nil {
		return ThemeOrderCreateResult{}, fmt.Errorf("theme: order create 响应解析失败：%w", err)
	}
	return ThemeOrderCreateResult{
		OrderNo: payload.OrderNo, Amount: payload.Amount, PayUrl: payload.PayUrl,
		ExpiredAt: payload.ExpiredAt, Status: payload.Status,
		PointsAmount: payload.PointsAmount, PointsUsed: payload.PointsUsed,
		CashAmount: payload.CashAmount, RequestId: requestId,
	}, nil
}

// ThemeOrder - 主题订单条目
type ThemeOrder struct {
	// OrderNo - 订单号
	OrderNo string `json:"orderNo"`
	// ThemeCode - 主题键（快照）
	ThemeCode string `json:"themeCode"`
	// ThemeName - 主题名称（快照）
	ThemeName string `json:"themeName"`
	// Amount - 金额（元）
	Amount float64 `json:"amount"`
	// Status - 订单状态（pending / paid / cancelled / closed / refunded）
	Status string `json:"status"`
	// PayUrl - 收银台链接（仅 pending 有值）
	PayUrl string `json:"payUrl"`
	// PaidAt - 支付时间（毫秒，0 = 未支付）
	PaidAt int64 `json:"paidAt"`
	// CreateAt - 下单时间（毫秒）
	CreateAt int64 `json:"createAt"`
	// PointsAmount - 积分抵扣金额（元，0 = 未使用积分）
	PointsAmount float64 `json:"pointsAmount"`
	// PointsUsed - 积分抵扣数量（界面单位积分）
	PointsUsed float64 `json:"pointsUsed"`
	// CashAmount - 收银台现金金额（元，= Amount - PointsAmount）
	CashAmount float64 `json:"cashAmount"`
}

// ThemeOrderQuery - 查单：按订单号查询本证订单（支付后轮询用；他证订单按 NOT_FOUND 模糊处理）。
/**
 * @param ctx context.Context - 调用上下文
 * @param orderNo string - 订单号（ThemeOrderCreate 返回值）
 * @return ThemeOrder - 订单快照
 * @example：
 * 	order, err := client.ThemeOrderQuery(ctx, "TO-20261126-0001")
 */
func (this *Client) ThemeOrderQuery(ctx context.Context, orderNo string) (ThemeOrder, error) {
	orderNo = strings.TrimSpace(orderNo)
	if orderNo == "" {
		return ThemeOrder{}, errors.New("theme: 订单号不能为空")
	}
	body, err := json.Marshal(map[string]any{"orderNo": orderNo})
	if err != nil {
		return ThemeOrder{}, err
	}
	data, err := this.themeCall(ctx, http.MethodPost, "/api/v1/theme-orders/query", body)
	if err != nil {
		return ThemeOrder{}, err
	}
	var order ThemeOrder
	if err = json.Unmarshal(data, &order); err != nil {
		return ThemeOrder{}, fmt.Errorf("theme: order query 响应解析失败：%w", err)
	}
	return order, nil
}

// ThemeOrderCancel - 取消订单（仅 pending 可取消；非 pending 返回 *apis.Error{INVALID_STATE}）。
// 幂等键取订单号：重复取消返回既有订单快照，不产生二次副作用。
/**
 * @param ctx context.Context - 调用上下文
 * @param orderNo string - 订单号（必须指向既有的本证订单）
 * @return ThemeOrder - 取消后的订单快照（status=cancelled）
 * @example：
 * 	order, err := client.ThemeOrderCancel(ctx, "TO-20261126-0001")
 */
func (this *Client) ThemeOrderCancel(ctx context.Context, orderNo string) (ThemeOrder, error) {
	orderNo = strings.TrimSpace(orderNo)
	if orderNo == "" {
		return ThemeOrder{}, errors.New("theme: 订单号不能为空")
	}
	body, err := json.Marshal(map[string]any{"orderNo": orderNo})
	if err != nil {
		return ThemeOrder{}, err
	}
	data, err := this.themeCall(withApisRequestID(ctx, orderNo), http.MethodPost, "/api/v1/theme-orders/cancel", body)
	if err != nil {
		return ThemeOrder{}, err
	}
	var order ThemeOrder
	if err = json.Unmarshal(data, &order); err != nil {
		return ThemeOrder{}, fmt.Errorf("theme: order cancel 响应解析失败：%w", err)
	}
	return order, nil
}

// ThemeOrderRowsResult - 主题订单分页回执
type ThemeOrderRowsResult struct {
	// Records - 本页订单（createAt 倒序）
	Records []ThemeOrder
	// Count - 本证订单总数
	Count int64
	// Page - 当前页码（回显）
	Page int
}

// themeOrderRowsData - 订单分页响应 data
type themeOrderRowsData struct {
	Records []ThemeOrder `json:"records"`
	Count   int64        `json:"count"`
	Page    int          `json:"page"`
}

// ThemeOrderRows - 本证订单分页（只读，不带幂等键；createAt 倒序，每页条数取服务端默认）。
/**
 * @param ctx context.Context - 调用上下文
 * @param page int - 页码（1 起）
 * @return ThemeOrderRowsResult - 订单页 + 总数
 * @example：
 * 	rows, err := client.ThemeOrderRows(ctx, 1)
 */
func (this *Client) ThemeOrderRows(ctx context.Context, page int) (ThemeOrderRowsResult, error) {
	if page < 1 {
		return ThemeOrderRowsResult{}, errors.New("theme: 页码必须大于 0")
	}
	data, err := this.themeCall(ctx, http.MethodGet, fmt.Sprintf("/api/v1/theme-orders/rows?page=%d", page), nil)
	if err != nil {
		return ThemeOrderRowsResult{}, err
	}
	var payload themeOrderRowsData
	if err = json.Unmarshal(data, &payload); err != nil {
		return ThemeOrderRowsResult{}, fmt.Errorf("theme: order rows 响应解析失败：%w", err)
	}
	return ThemeOrderRowsResult{Records: payload.Records, Count: payload.Count, Page: payload.Page}, nil
}

// ============================= 主题包下载（文件传输例外） =============================

// ThemePackageTarget - 主题包下载目标：取自已验签授权清单的 package 段。
//
// Url 为空时回源平台下载端点（GET /api/v1/themes/download?versionNo=），需 ServerURL；
// Url 以 "/" 开头视作平台代理路径（签名后下载），绝对地址（OSS/CDN 预签名）裸 GET。
type ThemePackageTarget struct {
	Url       string `json:"url"`
	Sha256    string `json:"sha256"`
	Size      int64  `json:"size"`
	FileName  string `json:"fileName"`
	VersionNo string `json:"versionNo"`
}

// ThemePackage - 下载并校验后的主题包（临时文件路径；调用方读完自行清理）。
type ThemePackage struct {
	Path     string `json:"path"`
	Sha256   string `json:"sha256"`
	Size     int64  `json:"size"`
	FileName string `json:"fileName"`
}

// MaxThemePackageBytes - 主题包体积上限：defensive 上界，防止异常响应写满磁盘。
const MaxThemePackageBytes int64 = 64 << 20

// DownloadThemePackage - 下载主题包到 destPath（.tmp + SHA-256 + 原子 rename，照
// DownloadArtifact 同款流水线）。校验顺序：体积 → 清单 SHA-256（清单缺省时取响应头
// X-License-Sha256）。任一步失败删除临时文件、不落任何产物。
func (this *Client) DownloadThemePackage(ctx context.Context, target ThemePackageTarget, destPath string) (ThemePackage, error) {
	this.mu.RLock()
	token := this.state.ActivationToken
	status := this.state.Status
	this.mu.RUnlock()
	if token == "" || !LicenceProtocol.PassThrough(status) {
		return ThemePackage{}, ErrThemeNotActivated
	}
	if strings.TrimSpace(destPath) == "" {
		return ThemePackage{}, errors.New("theme: 下载目标路径不能为空")
	}

	// 平台代理路径（含回源端点）需要拼 ServerURL 并签名；绝对 URL 原样裸 GET
	requestURI := strings.TrimSpace(target.Url)
	signed := false
	if requestURI == "" {
		versionNo := strings.TrimSpace(target.VersionNo)
		if versionNo == "" {
			return ThemePackage{}, errors.New("theme: 清单缺少下载地址与版本号")
		}
		requestURI = "/api/v1/themes/download?versionNo=" + url.QueryEscape(versionNo)
		signed = true
	} else if strings.HasPrefix(requestURI, "/") {
		signed = true
	}
	targetURL := requestURI
	if signed {
		if strings.TrimSpace(this.options.ServerURL) == "" {
			return ThemePackage{}, errors.New("theme: 平台代理下载需要配置 ServerURL")
		}
		targetURL = strings.TrimRight(this.options.ServerURL, "/") + requestURI
	}

	request, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
	if err != nil {
		return ThemePackage{}, err
	}
	if signed {
		headers, signErr := this.signHeaders(http.MethodGet, requestURI, nil)
		if signErr != nil {
			return ThemePackage{}, signErr
		}
		for name, value := range headers {
			request.Header.Set(name, value)
		}
	}
	// 大文件下载独立长超时（不占用运行面短超时）
	downloader := &http.Client{Timeout: 30 * time.Minute}
	response, err := downloader.Do(request)
	if err != nil {
		return ThemePackage{}, err
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode != http.StatusOK {
		// 服务端错误为统一信封 JSON，复用信封解析提取业务错误
		if raw, readErr := io.ReadAll(io.LimitReader(response.Body, 1<<20)); readErr == nil && len(raw) > 0 {
			if _, parseErr := core.ParseEnvelope(raw); parseErr != nil {
				return ThemePackage{}, parseErr
			}
		}
		return ThemePackage{}, fmt.Errorf("theme: 主题包下载失败（HTTP %s）", response.Status)
	}

	if expected := strings.TrimSpace(response.Header.Get("X-License-Sha256")); expected != "" && strings.TrimSpace(target.Sha256) == "" {
		target.Sha256 = expected
	}
	if err = os.MkdirAll(filepath.Dir(destPath), 0o755); err != nil {
		return ThemePackage{}, err
	}
	tmp := destPath + ".tmp"
	file, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return ThemePackage{}, err
	}
	hasher := sha256.New()
	size, copyErr := io.Copy(io.MultiWriter(file, hasher), io.LimitReader(response.Body, MaxThemePackageBytes+1))
	closeErr := file.Close()
	if copyErr != nil {
		_ = os.Remove(tmp)
		return ThemePackage{}, copyErr
	}
	if closeErr != nil {
		_ = os.Remove(tmp)
		return ThemePackage{}, closeErr
	}
	if size > MaxThemePackageBytes {
		_ = os.Remove(tmp)
		return ThemePackage{}, errors.New("theme: 主题包超出体积上限")
	}
	if target.Size > 0 && size != target.Size {
		_ = os.Remove(tmp)
		return ThemePackage{}, errors.New("theme: 主题包大小与授权清单不一致")
	}
	sum := hex.EncodeToString(hasher.Sum(nil))
	if expected := strings.TrimSpace(target.Sha256); expected != "" && !strings.EqualFold(sum, expected) {
		_ = os.Remove(tmp)
		return ThemePackage{}, errors.New("theme: 主题包 SHA-256 与授权清单不一致")
	}
	if err = os.Rename(tmp, destPath); err != nil {
		_ = os.Remove(tmp)
		return ThemePackage{}, err
	}
	return ThemePackage{Path: destPath, Sha256: sum, Size: size, FileName: target.FileName}, nil
}
