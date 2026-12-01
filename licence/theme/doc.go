// Package theme 提供主题商城运行时的本机生命周期管理（安装、升级、回滚、卸载、验签与离线解析）。
//
// # 定位
//
// 本包是 licen-hub 主题商城的宿主侧实现（08 设计方案 §9 / 08-1 §4.9），只依赖
// `runtime`（运行面方法）与 `protocol`（ThemeTicket 契约镜像），不 import 根包 / admin /
// updater / callback，保持「theme → runtime + protocol + config」依赖方向。
//
// # 本机布局
//
//	{Dir}/registry.json                 期望状态（非权威；权威状态在平台，周期 Sync 收敛）
//	{Dir}/{code}/{version}/             版本目录（只读；安装/侧载后物化）
//	{Dir}/{code}/{version}.ticket.json  已验签的主题授权清单原文
//
// # 安全边界
//
//   - 授权清单（ThemeTicket）由 release-key 签名，验签基于载荷**原始字节**；清单绑定
//     licenseNo，拷贝主题目录到别的站点不会被加载。
//   - 生产许可证不接受未签名主题：`Verify`/`Resolve`/`Activate`/`InstallTicket` 均要求
//     `grant.mode=full`，试用只能预览。
//   - 本地侧载 `Sideload` 仅开发/预发许可证可用（Options.AllowSideload）。
//
// # 典型接线
//
//	store, err := theme.NewThemeStore(client, theme.Options{
//	    HostVersion:        facade.Version,        // 宿主版本（a.b.c，用于 hostRange 判定）
//	    LicenseNo:          currentLicenseNo,      // 当前许可证编号（清单绑定校验）
//	    Reserved:           []string{"im", "community"},
//	    ReleasePublicKeys:  releasePublicKeys,     // keyset 快照中的 release 公钥（keyVersion → hex）
//	    AllowSideload:      environment != "production",
//	    OnChange:           func(event theme.Event) { /* 刷新本地表 / 下发切换事件 / 告警 */ },
//	})
//	if err != nil { /* 磁盘/registry 异常按空表起步由包内处理，这里只有真实 I/O 错误 */ }
//
//	// 事件与指令：平台只是提示，统一收敛为一次全量 Sync（权威状态以 Sync 返回为准）
//	result, err := store.Sync(ctx)            // 安装态上报 + 授权清单/可用更新刷新
//	resolved, err := store.ResolveActive()    // 加载期：取启用主题目录（验签失败则回落内置主题）
//
//	// 安装（宿主按清单 package.url 下载包字节后交给存储层做最终校验与落盘）
//	if err := store.InstallTicket(ticketRaw, content); err != nil { /* 不改动既有安装 */ }
//
//	// 指令通道接线（避免 runtime 反向依赖本包）：创建 Client 时注入 Options.ThemeSyncHandler
//	client, err := runtime.New(runtime.Options{
//	    // …其余选项…
//	    ThemeSyncHandler: func(ctx context.Context, themeCode string) error {
//	        _, syncErr := store.Sync(ctx)   // store 在闭包中捕获（先建 store 后建 client 时用变量占位）
//	        return syncErr
//	    },
//	})
//
// # 安装流水线
//
// 取清单 → 清单原文验签 → 二级缓存取包（未命中则经 `DownloadThemePackage` 下载，两处都复核
// SHA-256）→ 包校验（`ValidatePackage`：zip/theme.json/路径安全）→ 解包到版本目录（同版本重装
// 幂等）→ 清单旁车落盘 → 期望状态切换（保留上一版本）→ 清理超出 KeepVersions 的旧目录 →
// 结果上报（best-effort）。任一步失败不改动既有安装。
package theme
