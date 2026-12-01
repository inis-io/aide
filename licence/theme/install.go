package theme

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/inis-io/aide/licence/protocol"
	LicenceRuntime "github.com/inis-io/aide/licence/runtime"
)

// InstallTicket - 按授权清单安装/升级主题（包字节由宿主下载后传入）。
//
// 流水线（08-1 §4.9）：清单原文验签 → 包校验（ValidatePackage）→ 目标目录解包
// （extractZipTo，路径逃逸防护）→ 清单旁车落盘 → 期望状态切换（保留上一版本）。
// 调用方负责按清单 `package.url` 下载并核对 SHA-256；本方法再校验一次包内
// theme.json 的 key/version 与清单一致，任何一步失败不改动既有安装。
func (this *Store) InstallTicket(ticket json.RawMessage, content []byte) error {
	envelope, payload, err := protocol.ParseThemeTicket(ticket)
	if err != nil {
		return ErrTicketInvalid
	}
	publicKey := this.options.ReleasePublicKeys[envelope.KeyVersion]
	verified, _, err := protocol.VerifyThemeTicket(ticket, publicKey)
	if err != nil {
		return ErrTicketInvalid
	}
	if this.options.LicenseNo != "" && verified.LicenseNo != this.options.LicenseNo {
		return ErrTicketInvalid
	}
	if verified.Grant.Mode != "full" {
		return ErrTicketInvalid
	}
	if this.isReserved(payload.ThemeCode) {
		return ErrReserved
	}
	if verified.Package.Sha256 != "" {
		info, checkErr := ValidatePackage(content, payload.ThemeCode, payload.Version)
		if checkErr != nil {
			return checkErr
		}
		if info.Sha256 != verified.Package.Sha256 {
			return errors.New("theme: 主题包 SHA-256 与授权清单不一致")
		}
	} else {
		if _, checkErr := ValidatePackage(content, payload.ThemeCode, payload.Version); checkErr != nil {
			return checkErr
		}
	}

	targetDir := this.ThemeDir(payload.ThemeCode, payload.Version)
	if err := extractZipTo(content, targetDir); err != nil {
		return err
	}
	if err := this.SaveTicket(payload.ThemeCode, payload.Version, ticket); err != nil {
		return err
	}

	record := ThemeRecord{
		Code: payload.ThemeCode, Version: payload.Version,
		Source: SourceMarket, Ticket: ticket,
	}
	if existing := this.Record(payload.ThemeCode); existing != nil {
		record.PrevVersion = existing.Version
		record.Active = existing.Active
		record.Source = existing.Source
		if record.Source == "" {
			record.Source = SourceMarket
		}
	}
	if err := this.UpdateRecord(record); err != nil {
		return err
	}
	this.pruneVersions(payload.ThemeCode)
	kind := "install"
	if record.PrevVersion != "" && record.PrevVersion != payload.Version {
		kind = "update"
	}
	this.notify(Event{Kind: kind, Code: payload.ThemeCode, Version: payload.Version, Prev: record.PrevVersion})
	return nil
}

// pruneVersions - 只保留 KeepVersions 个版本目录（当前 + 上一版本之外的清理；
// 清理失败不阻断安装——磁盘是缓存，可回收）。
func (this *Store) pruneVersions(code string) {
	entries, err := os.ReadDir(this.options.Dir + string(os.PathSeparator) + code)
	if err != nil {
		return
	}
	record := this.Record(code)
	keep := make(map[string]bool, 2)
	if record != nil {
		keep[record.Version] = true
		keep[record.PrevVersion] = true
	}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		name := entry.Name()
		if strings.HasSuffix(name, ".zip") || keep[name] {
			continue
		}
		_ = os.RemoveAll(this.ThemeDir(code, name))
	}
}

// InstallRequest - 安装/升级流水线入参。
//
// Ticket 为空时按 Code+Version 读本机旁车清单（Sync 落盘的 `{version}.ticket.json`）；
// Version 为空时优先取 registry 的 updateVersion，其次取当前已装版本。
type InstallRequest struct {
	Code    string
	Version string
	Ticket  json.RawMessage
}

// themePackageCachePrefix - 主题包在宿主二级缓存中的键前缀（im 落站点存储 theme-packages/）。
const themePackageCachePrefix = "theme-packages/"

// Install - 八步安装流水线（08-1 §4.9）：取清单 → 验签 → 缓存/下载（SHA-256 复核）→
// 解包 → 落地校验 → 期望状态切换 → OnChange 通知 → 结果上报。
//
// 任何一步失败都不改动既有安装；上报失败不影响安装结论（运行面周期 Sync 会兜底）。
func (this *Store) Install(ctx context.Context, req InstallRequest) (PackageInfo, error) {
	code := strings.ToLower(strings.TrimSpace(req.Code))
	if code == "" {
		return PackageInfo{}, errors.New("theme: 主题键不能为空")
	}
	if this.isReserved(code) {
		return PackageInfo{}, ErrReserved
	}
	ticket, version := this.resolveTicket(code, req.Version, req.Ticket)
	if len(ticket) == 0 {
		return PackageInfo{}, ErrNotInstalled
	}
	envelope, payload, err := protocol.ParseThemeTicket(ticket)
	if err != nil {
		return PackageInfo{}, ErrTicketInvalid
	}
	if payload.ThemeCode != code {
		return PackageInfo{}, ErrTicketInvalid
	}
	if version != "" && payload.Version != version {
		return PackageInfo{}, ErrTicketInvalid
	}
	// 已装同版本且验签通过：幂等返回（不重复下载解包）
	if record := this.Record(code); record != nil && record.Version == payload.Version {
		if _, verifyErr := this.Verify(code, payload.Version); verifyErr == nil {
			if info, statErr := os.Stat(this.ThemeDir(code, payload.Version)); statErr == nil && info.IsDir() {
				return PackageInfo{
					Code: code, Version: payload.Version, Spec: payload.Spec,
					Sha256: payload.Package.Sha256, Size: payload.Package.Size,
				}, nil
			}
		}
	}
	// keyset 快照未覆盖清单 keyVersion 时立即失败，避免下载完才发现验不了签
	if _, ok := this.options.ReleasePublicKeys[envelope.KeyVersion]; !ok && len(this.options.ReleasePublicKeys) > 0 {
		return PackageInfo{}, ErrTicketInvalid
	}

	content, err := this.packageContent(ctx, payload)
	if err != nil {
		this.reportInstall(ctx, code, payload.Version, "failed", err.Error())
		return PackageInfo{}, err
	}
	info, err := ValidatePackage(content, code, payload.Version)
	if err != nil {
		this.reportInstall(ctx, code, payload.Version, "failed", err.Error())
		return PackageInfo{}, err
	}
	if payload.Package.Sha256 != "" && !strings.EqualFold(info.Sha256, payload.Package.Sha256) {
		err = errors.New("theme: 主题包 SHA-256 与授权清单不一致")
		this.reportInstall(ctx, code, payload.Version, "failed", err.Error())
		return PackageInfo{}, err
	}
	from := ""
	if record := this.Record(code); record != nil && record.Version != payload.Version {
		from = record.Version
	}
	if err = this.InstallTicket(ticket, content); err != nil {
		this.reportInstall(ctx, code, payload.Version, "failed", err.Error())
		return PackageInfo{}, err
	}
	this.clearUpdate(code, payload.Version)
	this.reportInstallFrom(ctx, code, from, payload.Version, "success", "")
	return info, nil
}

// Update - 升级到 Sync 发现的可用版本（无可用更新返回 ErrNotInstalled）。
func (this *Store) Update(ctx context.Context, code string) (PackageInfo, error) {
	code = strings.ToLower(strings.TrimSpace(code))
	record := this.Record(code)
	if record == nil || record.UpdateVersion == "" {
		return PackageInfo{}, ErrNotInstalled
	}
	return this.Install(ctx, InstallRequest{Code: code, Version: record.UpdateVersion})
}

// Start - 启动收敛：registry 期望状态 vs 本地目录，缺版本从二级缓存或平台补齐。
//
// 磁盘只是缓存，清空后可自愈；单个主题失败不阻断其它主题与启动（返回首个错误供告警）。
func (this *Store) Start(ctx context.Context) error {
	var firstErr error
	for code, record := range this.Records() {
		if record.Version == "" {
			continue
		}
		ready := false
		if info, err := os.Stat(this.ThemeDir(code, record.Version)); err == nil && info.IsDir() {
			if _, verifyErr := this.Verify(code, record.Version); verifyErr == nil {
				ready = true
			}
		}
		if ready {
			continue
		}
		if _, err := this.Install(ctx, InstallRequest{Code: code, Version: record.Version}); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

// resolveTicket - 确定本次安装使用的清单原文与目标版本。
func (this *Store) resolveTicket(code, version string, provided json.RawMessage) (json.RawMessage, string) {
	if len(provided) > 0 {
		return provided, strings.TrimSpace(version)
	}
	if version == "" {
		record := this.Record(code)
		if record == nil {
			return nil, ""
		}
		version = record.UpdateVersion
		if version == "" {
			version = record.Version
		}
	}
	if strings.TrimSpace(version) == "" {
		return nil, ""
	}
	raw, err := os.ReadFile(this.TicketPath(code, version))
	if err != nil {
		return nil, version
	}
	return raw, version
}

// packageContent - 取主题包字节：二级缓存优先（SHA-256 复核通过才算命中），否则下载并回填缓存。
func (this *Store) packageContent(ctx context.Context, payload *protocol.ThemeTicketPayload) ([]byte, error) {
	cacheKey := themePackageCachePrefix + payload.ThemeCode + "/" + payload.Version + ".zip"
	if this.options.Cache != nil {
		if content, err := this.options.Cache.Get(cacheKey); err == nil && len(content) > 0 {
			sum := sha256.Sum256(content)
			if payload.Package.Sha256 == "" || strings.EqualFold(hex.EncodeToString(sum[:]), payload.Package.Sha256) {
				return content, nil
			}
		}
	}
	if this.client == nil {
		return nil, errors.New("theme: 运行面客户端未配置")
	}
	tmpDir := filepath.Join(this.options.Dir, ".download")
	dest := filepath.Join(tmpDir, payload.ThemeCode+"-"+payload.Version+".zip")
	downloaded, err := this.client.DownloadThemePackage(ctx, LicenceRuntime.ThemePackageTarget{
		Url:       payload.Package.Url,
		Sha256:    payload.Package.Sha256,
		Size:      payload.Package.Size,
		FileName:  payload.Package.FileName,
		VersionNo: payload.Version,
	}, dest)
	if err != nil {
		return nil, err
	}
	content, err := os.ReadFile(downloaded.Path)
	_ = os.Remove(downloaded.Path)
	if err != nil {
		return nil, err
	}
	if this.options.Cache != nil {
		_ = this.options.Cache.Put(cacheKey, content)
	}
	return content, nil
}

// clearUpdate - 安装成功后清掉升级标记（仅当标记正是本次安装的版本）。
func (this *Store) clearUpdate(code, version string) {
	this.mu.Lock()
	if record, ok := this.registry.Themes[code]; ok && record.UpdateVersion == version {
		record.UpdateVersion = ""
	}
	this.mu.Unlock()
	_ = this.saveRegistry()
}

// reportInstall - 安装结果上报（best-effort：上报失败不影响安装结论）。
func (this *Store) reportInstall(ctx context.Context, code, version, status, message string) {
	this.reportInstallFrom(ctx, code, "", version, status, message)
}

// reportInstallFrom - 带来源版本的安装结果上报（升级记录据此建立）。
func (this *Store) reportInstallFrom(ctx context.Context, code, from, to, status, message string) {
	if this.client == nil {
		return
	}
	active := false
	if record := this.Record(code); record != nil {
		active = record.Active
	}
	_ = this.client.ThemeReport(ctx, LicenceRuntime.ThemeReportInput{
		Code: code, Version: to, FromVersion: from, TargetVersion: to,
		Active: active, Status: status, Message: message,
	})
}
