// Package theme 提供主题商城运行时的本机生命周期管理（安装/升级/回滚/卸载/验签/离线解析）。
//
// 定位（08-1 §4.9）：只依赖 `runtime`（运行面方法）与 `protocol`（契约镜像），
// 不 import 根包 / admin / updater / callback，保持「theme → runtime + protocol + config」方向。
// 本切片先落「期望状态 + 清单验签 + 离线解析」底座；下载/解包流水线复用 updater 的
// safeArchivePath 语义在后续文件补齐。
package theme

import (
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
)

// 主题来源
const (
	SourceBuiltin  = "builtin"
	SourceMarket   = "market"
	SourceSideload = "sideload"
)

// 本机状态
const (
	StatusReady      = "ready"
	StatusInstalling = "installing"
	StatusFailed     = "failed"
	StatusUnlicensed = "unlicensed"
	StatusBlocked    = "blocked"
)

// Options - 主题存储选项（宿主注入）。
type Options struct {
	// Dir - 本机物化根目录（默认 runtime/themes）
	Dir string
	// HostVersion - 宿主版本（a.b.c，用于 hostRange 判定）
	HostVersion string
	// Spec - 包规格（默认 spa-v1）
	Spec string
	// Reserved - 宿主内置主题键（不可卸载不可覆盖）
	Reserved []string
	// KeepVersions - 每主题保留的历史版本数（默认 2：当前 + 上一版本）
	KeepVersions int
	// LicenseNo - 当前许可证编号（清单验签后与 licenseNo 比对）
	LicenseNo string
	// ReleasePublicKeys - 清单验签公钥（keyVersion → hex 公钥；由 keyset 快照注入）
	ReleasePublicKeys map[string]string
	// AllowSideload - 允许本地侧载（仅开发/预发许可证；生产证必须拒绝，08-1 §4.9）
	AllowSideload bool
	// Cache - 制品二级缓存抽象（可选；由宿主实现站点存储缓存）
	Cache CacheStore
	// OnChange - 生效主题变化通知（宿主据此刷新本地表 / 广播 / 受控重载）
	OnChange func(Event)
}

// CacheStore - 制品二级缓存（宿主实现 Put/Get；用于多节点与容器重建恢复）。
type CacheStore interface {
	Put(key string, content []byte) error
	Get(key string) ([]byte, error)
}

// Event - 主题变化事件
type Event struct {
	Kind    string // install/update/rollback/uninstall/blocked
	Code    string
	Version string
	Prev    string
}

// ThemeRecord - 单主题的期望状态（registry.json 持久化）
type ThemeRecord struct {
	Code        string          `json:"code"`
	Version     string          `json:"version"`
	PrevVersion string          `json:"prevVersion,omitempty"`
	// UpdateVersion - Sync 发现的可用升级版本（安装成功后清空；供宿主执行 Install/Update）
	UpdateVersion string          `json:"updateVersion,omitempty"`
	Active        bool            `json:"active"`
	Source        string          `json:"source"`
	Ticket        json.RawMessage `json:"ticket,omitempty"`
	// UpdatedAt - 记录更新时间（毫秒）
	UpdatedAt int64 `json:"updatedAt"`
}

// Registry - 本机物化状态（非权威；权威状态在平台，周期 Sync 收敛）
type Registry struct {
	Version int                     `json:"version"`
	Themes  map[string]*ThemeRecord `json:"themes"`
}

// ResolvedTheme - 加载期解析结果（宿主据此伺服目录与设置）
type ResolvedTheme struct {
	Code    string
	Version string
	Dir     string
	Source  string
	Ticket  json.RawMessage
}

// ErrNotInstalled - 主题未安装 / 未授权解析
var ErrNotInstalled = errors.New("theme: 主题未安装或不可用")

// ErrReserved - 内置保留主题不可卸载/覆盖
var ErrReserved = errors.New("theme: 宿主内置主题不可卸载")

// ErrTicketInvalid - 清单验签或绑定校验失败
var ErrTicketInvalid = errors.New("theme: 授权清单无效")

// defaultOptions - 选项归一化
func defaultOptions(opts Options) Options {
	if strings.TrimSpace(opts.Dir) == "" {
		opts.Dir = filepath.Join("runtime", "themes")
	}
	if strings.TrimSpace(opts.Spec) == "" {
		opts.Spec = "spa-v1"
	}
	if opts.KeepVersions <= 0 {
		opts.KeepVersions = 2
	}
	return opts
}
