package theme

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/inis-io/aide/licence/protocol"
	LicenceRuntime "github.com/inis-io/aide/licence/runtime"
)

// Store - 主题本机存储（期望状态 + 清单验签 + 离线解析）。
//
// 本机布局（08-1 §4.9）：
//
//	{Dir}/registry.json                 期望状态（非权威）
//	{Dir}/{code}/{version}/             版本目录（只读；下载解包后物化）
//	{Dir}/{code}/{version}.ticket.json  已验签的授权清单原文
type Store struct {
	mu       sync.RWMutex
	client   *LicenceRuntime.Client
	options  Options
	registry Registry
}

// NewThemeStore - 创建主题存储（读取本机 registry；缺失时初始化空表）。
func NewThemeStore(client *LicenceRuntime.Client, opts Options) (*Store, error) {
	store := &Store{client: client, options: defaultOptions(opts)}
	if err := store.loadRegistry(); err != nil {
		return nil, err
	}
	return store, nil
}

// Options - 当前选项快照
func (this *Store) Options() Options { return this.options }

// Record - 读取单主题期望状态（不存在返回 nil）
func (this *Store) Record(code string) *ThemeRecord {
	this.mu.RLock()
	defer this.mu.RUnlock()
	if record, ok := this.registry.Themes[strings.TrimSpace(code)]; ok {
		copied := *record
		return &copied
	}
	return nil
}

// Records - 全量期望状态快照
func (this *Store) Records() map[string]ThemeRecord {
	this.mu.RLock()
	defer this.mu.RUnlock()
	result := make(map[string]ThemeRecord, len(this.registry.Themes))
	for code, record := range this.registry.Themes {
		result[code] = *record
	}
	return result
}

// ThemeDir - 版本目录
func (this *Store) ThemeDir(code, version string) string {
	return filepath.Join(this.options.Dir, code, version)
}

// TicketPath - 清单旁车文件路径
func (this *Store) TicketPath(code, version string) string {
	return filepath.Join(this.options.Dir, code, version+".ticket.json")
}

// SaveTicket - 保存已验签的清单原文（安装/同步时调用）
func (this *Store) SaveTicket(code, version string, ticket json.RawMessage) error {
	path := this.TicketPath(code, version)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, ticket, 0o644)
}

// Verify - 本地验签与绑定校验（启用、启动、keyset 变化时调用）：
// 清单签名（原文）→ licenseNo 等于当前许可证 → grant.mode 为 full（trial 仅预览）→
// hostRange 包含宿主版本（宿主版本非空时）。任何一步失败统一 ErrTicketInvalid。
func (this *Store) Verify(code, version string) (*protocol.ThemeTicketPayload, error) {
	code = strings.TrimSpace(code)
	raw, err := os.ReadFile(this.TicketPath(code, version))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, ErrNotInstalled
		}
		return nil, err
	}
	envelope, payload, err := protocol.ParseThemeTicket(raw)
	if err != nil {
		return nil, ErrTicketInvalid
	}
	publicKey := this.options.ReleasePublicKeys[envelope.KeyVersion]
	verified, _, err := protocol.VerifyThemeTicket(raw, publicKey)
	if err != nil {
		return nil, ErrTicketInvalid
	}
	if this.options.LicenseNo != "" && verified.LicenseNo != this.options.LicenseNo {
		return nil, ErrTicketInvalid
	}
	if verified.Grant.Mode != "full" {
		return nil, ErrTicketInvalid
	}
	if this.options.HostVersion != "" && verified.HostRange != "" &&
		!protocol.VersionInRange(this.options.HostVersion, verified.HostRange) {
		return nil, ErrTicketInvalid
	}
	if payload.ThemeCode != code {
		return nil, ErrTicketInvalid
	}
	return verified, nil
}

// Resolve - 加载期解析：登记状态 + 本地验签通过才返回目录（离线可用，不触网）。
func (this *Store) Resolve(code string) (ResolvedTheme, error) {
	code = strings.TrimSpace(code)
	record := this.Record(code)
	if record == nil || record.Version == "" {
		return ResolvedTheme{}, ErrNotInstalled
	}
	if record.Version != "" {
		if _, err := this.Verify(code, record.Version); err != nil {
			return ResolvedTheme{}, err
		}
	}
	return ResolvedTheme{
		Code: record.Code, Version: record.Version,
		Dir: this.ThemeDir(record.Code, record.Version), Source: record.Source, Ticket: record.Ticket,
	}, nil
}

// Rollback - 指针回上一版本（目录仍在；无上一版本返回 ErrNotInstalled）。
func (this *Store) Rollback(code string) error {
	code = strings.TrimSpace(code)
	if this.isReserved(code) {
		return ErrReserved
	}
	this.mu.Lock()
	record, ok := this.registry.Themes[code]
	if !ok || record.PrevVersion == "" {
		this.mu.Unlock()
		return ErrNotInstalled
	}
	if _, err := os.Stat(this.ThemeDir(code, record.PrevVersion)); err != nil {
		this.mu.Unlock()
		return ErrNotInstalled
	}
	record.Version, record.PrevVersion = record.PrevVersion, record.Version
	record.UpdatedAt = time.Now().UnixMilli()
	snapshot := *record
	this.mu.Unlock()

	if err := this.saveRegistry(); err != nil {
		return err
	}
	this.notify(Event{Kind: "rollback", Code: code, Version: snapshot.Version, Prev: snapshot.PrevVersion})
	return nil
}

// Uninstall - 卸载主题（内置保留键拒绝；生效中主题由宿主先切换再卸载）。
func (this *Store) Uninstall(code string) error {
	code = strings.TrimSpace(code)
	if this.isReserved(code) {
		return ErrReserved
	}
	this.mu.Lock()
	record, ok := this.registry.Themes[code]
	if !ok {
		this.mu.Unlock()
		return ErrNotInstalled
	}
	delete(this.registry.Themes, code)
	this.mu.Unlock()

	_ = os.RemoveAll(filepath.Join(this.options.Dir, code))
	if err := this.saveRegistry(); err != nil {
		return err
	}
	this.notify(Event{Kind: "uninstall", Code: code, Version: record.Version})
	return nil
}

// UpdateRecord - 写入/替换期望状态（安装/同步/熔断时由生命周期方法调用）。
func (this *Store) UpdateRecord(record ThemeRecord) error {
	record.Code = strings.TrimSpace(record.Code)
	if record.Code == "" || record.Version == "" {
		return ErrNotInstalled
	}
	if record.Source == "" {
		record.Source = SourceMarket
	}
	record.UpdatedAt = time.Now().UnixMilli()
	this.mu.Lock()
	if this.registry.Themes == nil {
		this.registry.Themes = make(map[string]*ThemeRecord)
	}
	this.registry.Themes[record.Code] = &record
	this.mu.Unlock()
	return this.saveRegistry()
}

// Active - 当前启用中的主题（无启用主题时返回 nil，宿主回落内置主题）。
func (this *Store) Active() *ThemeRecord {
	this.mu.RLock()
	defer this.mu.RUnlock()
	for _, record := range this.registry.Themes {
		if record.Active {
			copied := *record
			return &copied
		}
	}
	return nil
}

// ResolveActive - 宿主加载入口：返回启用主题的解析结果；无启用或验签失败时返回错误，
// 由宿主回落内置主题（不白屏、不带病加载）。
func (this *Store) ResolveActive() (ResolvedTheme, error) {
	record := this.Active()
	if record == nil {
		return ResolvedTheme{}, ErrNotInstalled
	}
	return this.Resolve(record.Code)
}

// Activate - 启用主题（本地验签通过才允许；多处启用时由宿主保证唯一，存储层只维护标记）。
//
// 生产纪律（08 设计方案 §9.3）：`grant.mode` 必须为 `full`（试用只能预览），
// 清单 `licenseNo` 必须等于当前许可证——两者由 Verify 统一闸门。
func (this *Store) Activate(code string) error {
	code = strings.TrimSpace(code)
	record := this.Record(code)
	if record == nil || record.Version == "" {
		return ErrNotInstalled
	}
	if _, err := this.Verify(code, record.Version); err != nil {
		return err
	}
	this.mu.Lock()
	if current, ok := this.registry.Themes[code]; ok {
		current.Active = true
		current.UpdatedAt = time.Now().UnixMilli()
	}
	this.mu.Unlock()
	if err := this.saveRegistry(); err != nil {
		return err
	}
	this.notify(Event{Kind: "activate", Code: code, Version: record.Version})
	return nil
}

// Deactivate - 取消启用标记（不删除目录与凭据；宿主切换主题时调用）。
func (this *Store) Deactivate(code string) error {
	code = strings.TrimSpace(code)
	this.mu.Lock()
	record, ok := this.registry.Themes[code]
	if !ok {
		this.mu.Unlock()
		return ErrNotInstalled
	}
	record.Active = false
	record.UpdatedAt = time.Now().UnixMilli()
	version := record.Version
	this.mu.Unlock()
	if err := this.saveRegistry(); err != nil {
		return err
	}
	this.notify(Event{Kind: "deactivate", Code: code, Version: version})
	return nil
}

// isReserved - 内置保留主题判断
func (this *Store) isReserved(code string) bool {
	for _, item := range this.options.Reserved {
		if item == code {
			return true
		}
	}
	return false
}

// notify - 变化通知（宿主回调；携带当前记录版本）
func (this *Store) notify(event Event) {
	if this.options.OnChange != nil {
		this.options.OnChange(event)
	}
}

// loadRegistry - 读取 registry.json（缺失/坏文件按空表起步，磁盘只是缓存）。
func (this *Store) loadRegistry() error {
	this.registry = Registry{Version: 1, Themes: make(map[string]*ThemeRecord)}
	path := filepath.Join(this.options.Dir, "registry.json")
	raw, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	var registry Registry
	if err := json.Unmarshal(raw, &registry); err != nil {
		return nil
	}
	if registry.Themes == nil {
		registry.Themes = make(map[string]*ThemeRecord)
	}
	this.registry = registry
	return nil
}

// saveRegistry - 原子写回 registry.json（临时文件 + rename）。
func (this *Store) saveRegistry() error {
	this.mu.RLock()
	raw, err := json.MarshalIndent(this.registry, "", "  ")
	this.mu.RUnlock()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(this.options.Dir, 0o755); err != nil {
		return err
	}
	path := filepath.Join(this.options.Dir, "registry.json")
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
