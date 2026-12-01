package theme

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	LicenceRuntime "github.com/inis-io/aide/licence/runtime"
)

// SyncItem - 单主题同步结果（供宿主决策：升级/熔断/失权）
type SyncItem struct {
	Code           string
	State          string
	InstalledState string
	UpdateVersion  string
	UpdateTicket   json.RawMessage
	Ticket         json.RawMessage
}

// SyncResult - 同步汇总
type SyncResult struct {
	Items  []SyncItem
	Keyset json.RawMessage
}

// Sync - 全量同步：上报本机已装主题 → 按返回刷新授权清单与期望状态。
//
// 语义（08 设计方案 §6.7）：
//   - state=ok：写入已装版本的清单原文（刷新凭据）；有 update 时记录可升级版本与清单；
//   - installedState=blocked：把该版本标记为阻塞（宿主据此立即停用回落）；
//   - state ∈ {revoked, entitlement_required, not_found}：记录 unlicensed 状态并返回给宿主；
//   - incompatible：保留既有记录，仅上报宿主。
//
// 本方法只维护期望状态与凭据，不做下载解包（由安装流水线按 UpdateTicket 执行）——
// 广播与指令只是提示，权威状态以本返回为准。
func (this *Store) Sync(ctx context.Context) (SyncResult, error) {
	if this.client == nil {
		return SyncResult{}, errors.New("theme: 运行面客户端未配置")
	}
	records := this.Records()
	installed := make([]LicenceRuntime.ThemeInstalled, 0, len(records))
	for code, record := range records {
		installed = append(installed, LicenceRuntime.ThemeInstalled{Code: code, Version: record.Version, Active: record.Active})
	}
	response, err := this.client.ThemeSync(ctx, LicenceRuntime.ThemeSyncInput{
		HostVersion: this.options.HostVersion,
		Installed:   installed,
	})
	if err != nil {
		return SyncResult{}, err
	}

	result := SyncResult{Items: make([]SyncItem, 0, len(response.Themes)), Keyset: response.Keyset}
	for _, item := range response.Themes {
		code := strings.TrimSpace(item.Code)
		if code == "" {
			continue
		}
		entry := SyncItem{
			Code: code, State: item.State, InstalledState: item.InstalledState,
			Ticket: item.Ticket, UpdateTicket: item.Update,
		}
		record := this.Record(code)

		// 已装版本凭据刷新（ok / incompatible 都保留本地凭据，清单绑定许可证由 Verify 复核）
		if record != nil && len(item.Ticket) > 0 {
			if err := this.SaveTicket(code, record.Version, item.Ticket); err == nil {
				record.Ticket = item.Ticket
			}
		}
		switch item.State {
		case "ok":
			if record != nil && len(item.Update) > 0 {
				// 可升级清单旁车落盘（版本号取清单 payload.version），并把升级目标写进期望状态，
				// 宿主 Install/Update 无需再猜「该装哪个版本」。
				if version := ticketVersion(item.Update); version != "" && version != record.Version {
					_ = this.SaveTicket(code, version, item.Update)
					entry.UpdateVersion = version
					record.UpdateVersion = version
				}
			} else if record != nil {
				// 平台无可用更新：清掉过期的升级标记（已装到最新或更新已被撤回）
				record.UpdateVersion = ""
			}
			if item.InstalledState == "blocked" {
				record.Active = false
				entry.UpdateVersion = ""
				record.UpdateVersion = ""
				this.notify(Event{Kind: "blocked", Code: code, Version: record.Version})
			}
		case "revoked", "entitlement_required", "not_found":
			if record != nil {
				record.Active = false
				record.UpdateVersion = ""
				if record.Source == "" {
					record.Source = SourceMarket
				}
			}
		}
		if record != nil {
			_ = this.UpdateRecord(*record)
		}
		result.Items = append(result.Items, entry)
	}
	return result, nil
}

// ticketVersion - 从清单原文读取版本号（坏清单返回空串，不阻塞同步）。
func ticketVersion(raw json.RawMessage) string {
	var payload struct {
		Version string `json:"version"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return ""
	}
	return payload.Version
}

// HandleEvent - 宿主事件入口：update.available / version.blocked 等提示只触发一次 Sync
// （权威状态以 Sync 返回为准，事件丢失不致命）。
func (this *Store) HandleEvent(ctx context.Context, kind, themeCode string) (SyncResult, error) {
	_ = kind
	_ = themeCode
	return this.Sync(ctx)
}

// HandleCommand - 宿主指令入口：theme_sync（可带 themeCode，语义为全量同步收敛）。
func (this *Store) HandleCommand(ctx context.Context, themeCode string) (SyncResult, error) {
	_ = themeCode
	return this.Sync(ctx)
}
