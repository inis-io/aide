# licence 包 · SDK 接口文档

> 包路径：`github.com/inis-io/aide/licence`（Licen Hub 授权平台 Go SDK，仅支持 Go，要求 Go 1.26+）。
> 本文档是**接口级参考手册**：逐接口列出签名、参数、返回与语义；面向接入方的快速上手见同目录 [`README.md`](README.md)（材料清单、快速开始、FAQ）。
> 所有接口均可脱机编译测试；官方平台自动授权只需 `projectNo`，自定义平台经 `AutoStartWithOptions` 提供地址与 bootstrap 根。

---

## 目录

1. [包结构与分层](#1-包结构与分层)
2. [常量与状态码](#2-常量与状态码)
3. [纯函数层：签名与信封](#3-纯函数层签名与信封)
4. [版本范围判定](#4-版本范围判定)
5. [实例指纹](#5-实例指纹)
6. [安全存储接口](#6-安全存储接口)
7. [运行面客户端 Client](#7-运行面客户端-client)
   - [项目套餐（在售目录与套餐订单）](#76-项目套餐在售目录与套餐订单)
   - [远程指令（实例指令通道）](#77-远程指令实例指令通道)
   - [projectNo-only 自动授权（AutoStart）](#78-projectno-only-自动授权autostart)
   - [激活码入座与换证（ActivateByCode）](#79-激活码入座与换证activatebycode)
   - [建议反馈（Suggestion）](#710-建议反馈suggestion)
   - [区块内容互联（StarContent）](#711-区块内容互联starcontent)
8. [在线更新模块](#8-在线更新模块)
9. [SaaS 多租户接口](#9-saas-多租户接口)
10. [管理面客户端 AdminClient](#10-管理面客户端-adminclient)
11. [接口契约与兼容性约定](#11-接口契约与兼容性约定)

---

## 1. 包结构与分层

SDK 按职责拆为「根包 + 子包」，客户项目接入仍只需 import 根包（子包按需引用）：

| 分层 | 包 | 入口 | 使用方 |
|---|---|---|---|
| 纯函数层 | `licence`（根包） | `licence.Licence` 链式工具、`Envelope`/`Payload` 结构、`VersionInRange`、`FingerprintHash`、`Store` 接口 | 需要自行签发/验签/解析信封的服务端或测试 |
| 运行面客户端 | `licence`（根包） | `licence.New(Options)` → `*Client` | **交付项目嵌入**：激活、授权闸门、在线更新、SaaS 租户 |
| 在线更新执行器 | `licence/updater` | `updater.NewUpdater(client, updater.UpdaterOptions)` → `*updater.Updater` | 更新代理 / 自更新程序（swap/unpack/restart 编排、事件触发检查） |
| 回调接收与事件订阅 | `licence/callback` | `callback.NewCallbackHandler(CallbackOptions)`、`callback.NewEventSubscriber(client, CallbackOptions)` | 客户项目接收 webhook / 主动订阅平台事件 |
| 配置定义校验引擎 | `licence/config` | `config.ValidateConfigDefinition` / `ValidateConfigValue` / `ParseConfigRuleSet` | SDK 本地预校验与 licen-hub backend 共享的唯一实现（纯引擎叶子包） |
| 管理面客户端 | `licence/admin` | `admin.NewAdmin(AdminOptions)` → `*admin.AdminClient` | 商户运维系统 / CI 自动化（登录态接口，勿随交付项目分发） |
| API 商城 | `licence/apis` | 根包挂载 `client.Apis`（`*apis.Client`） | API 商城 typed 方法（`Invoke`/`Usage`/`Account`/`Products` 在根包，`IPLocate`/`Email`/`Holiday`/`Region`、9 个扩展能力与 `OAuth` 三方授权登录按子包挂载 `lic.Apis.<能力>.<方法>`，见 §7.4；面向 `core.Doer` 窄接口、不 import runtime，HTTP/gRPC 双协议随根 Client） |

依赖方向（编译期保证无环）：根包为纯门面（doc.go + facade.go 别名镜像）→ `runtime` / `protocol`；`runtime` → `protocol` / `config` / `apis`；`admin` / `updater` / `callback` → `runtime` + `protocol`；`proto/licence/v1` 为共享契约包，`protocol` / `config` / `apis/core` 为叶子包。`apis` 根包 → `apis/core` + 能力子包（`apis/iplocate` / `apis/email`），能力子包 → `apis/core`，互不反向依赖。

两类客户端的协议完全不同，互不通用：

- **运行面**：Ed25519 信封 + 逐请求客户端签名（`X-License-*` 头），无登录概念；
- **管理面**：账密登录换取 JWT（`Authorization: Bearer`），响应统一 `{code, msg, data}` 信封。

这里的“协议不同”指运行面鉴权与管理面鉴权不同；两类客户端自身都可通过 `TransportHTTP` 或
`TransportGRPC` 连接平台。`Transport` 零值为 HTTP，gRPC 必须显式选择，不存在自动跨协议回退。

```go
type Transport string
const (
    TransportHTTP Transport = "http"
    TransportGRPC Transport = "grpc"
)

type GRPCOptions struct {
    AllowInsecure        bool        // 仅开发/受控内网 h2c
    TLSConfig            *tls.Config // 自定义 CA、ServerName 等
    Authority            string
    DialTimeout          time.Duration
    MaxReceiveMessageSize int
}
```

`https://` / `grpcs://` 使用 TLS；`http://` / `grpc://` 仅在 `AllowInsecure=true` 时允许。
`Client.Close()` 与 `AdminClient.Close()` 释放 gRPC 连接和 HTTP idle connection，均可重复调用。

---

## 2. 常量与状态码

### 2.1 算法与信封版本（`protocol/envelope.go`）

| 常量 | 值 | 说明 |
|---|---|---|
| `Algorithm` | `"Ed25519"` | 签名算法标识，所有信封固定 |
| `EnvelopeVersion` | `1` | 信封结构版本，所有信封固定 |

### 2.2 运行面状态码（`protocol/status.go`）

放行状态（业务闸门放行）：`VALID` / `EXPIRING` / `GRACE` / `CLOCK_TAMPERED`。

| 常量 | 值 | 含义 |
|---|---|---|
| `StatusValid` | `VALID` | 授权正常 |
| `StatusExpiring` | `EXPIRING` | 即将到期（30 天内） |
| `StatusGrace` | `GRACE` | 已过期但仍处于宽限期 |
| `StatusExpired` | `EXPIRED` | 授权已到期（含宽限期耗尽）或凭证失效 |
| `StatusRevoked` | `REVOKED` | 许可证已吊销 |
| `StatusSuspended` | `SUSPENDED` | 因商务或管理原因暂停 |
| `StatusSeatLimitExceeded` | `SEAT_LIMIT_EXCEEDED` | 多机席位已满，激活失败且不自动重试 |
| `StatusSeatReleased` | `SEAT_RELEASED` | 所属席位已释放，保留本机凭证但不自动重激活 |
| `StatusInstanceMismatch` | `INSTANCE_MISMATCH` | 部署实例或设备绑定不匹配 |
| `StatusVersionNotAllowed` | `VERSION_NOT_ALLOWED` | 当前项目版本不在授权范围 |
| `StatusFeatureNotAllowed` | `FEATURE_NOT_ALLOWED` | 功能未授权 |
| `StatusLimitExceeded` | `LIMIT_EXCEEDED` | 人数、设备数或额度超限 |
| `StatusClockTampered` | `CLOCK_TAMPERED` | 疑似回拨系统时间（仅告警标记，不拒绝服务） |
| `StatusNotFound` | `NOT_FOUND` | 许可证/实例信息无效或请求签名不合法（传输层） |
| `StatusError` | `ERROR` | 服务端故障（按网络异常处理，沿用本地缓存） |

### 2.3 升级记录状态（`runtime/update.go`）

| 常量 | 值 | 说明 |
|---|---|---|
| `UpgradePending` | `pending` | 已创建任务 |
| `UpgradeDownloading` | `downloading` | 下载中 |
| `UpgradeInstalling` | `installing` | 安装中 |
| `UpgradeSuccess` | `success` | 升级成功 |
| `UpgradeFailed` | `failed` | 升级失败 |
| `UpgradeRolledBack` | `rolled_back` | 已回滚 |

### 2.4 回调事件常量（`callback` 子包）

与平台 `backend/app/common/callback/event.go` 的 `supportedEvents` 一一对应；对未收录的新事件族，可用 `OnEvent` 前缀通配（如 `saas.*`）匹配。

| 常量 | 值 | 说明 |
|---|---|---|
| `EventSaasPlanCreated` | `saas.plan.created` | SaaS 套餐已创建，回调 `data` 含 `{planId, planCode, tenantManifestVersion}` |
| `EventSaasPlanUpdated` | `saas.plan.updated` | SaaS 套餐内容已修改，回调 `data` 含 `{planId, planCode, tenantManifestVersion}` |
| `EventSaasPlanEnabled` | `saas.plan.enabled` | SaaS 套餐已启用，回调 `data` 含 `{planId, planCode, tenantManifestVersion}` |
| `EventSaasPlanDisabled` | `saas.plan.disabled` | SaaS 套餐已停用，回调 `data` 含 `{planId, planCode, tenantManifestVersion}` |
| `EventSaasTenantCreated` | `saas.tenant.created` | SaaS 租户已诞生（首次生效 `pending→active`），回调 `data` 含 `{tenantNo, tenantCode, planCode, subscriptionType, environment}` |
| `EventSaasMenuPublished` | `saas.menu.published` | SaaS 菜单清单已发布，回调 `data` 含 `{manifestId, menuKind, version, removedCodes}` |
| `EventSaasMenuArchived` | `saas.menu.archived` | SaaS 菜单清单已归档，回调 `data` 含 `{manifestId, menuKind, version}` |
| `EventSaasTenantMenusTrimmed` | `saas.tenant.menus-trimmed` | 租户菜单已按最新租户清单收敛并重签，回调 `data` 含 `{tenantId, tenantCode, action, removedCodes}` |
| `EventSaasTenantReissued` | `saas.tenant.reissued` | 套餐权益变更联动重签（plan-propagate）或平台纠错重签后租户信封已刷新（features/limits/menuCodes），回调 `data` 含 `{tenantId, tenantCode, planId, planCode, action?}` |
| `EventPlatformConfigUpdated` | `platform.config.updated` | 平台配置值已更新，回调 `data` 含 `{configKey, projectId}` |
| `EventPlatformConfigDefinitionChanged` | `platform.config.definition.changed` | 平台配置项定义已变更，回调 `data` 含 `{configKey, version}`（新增/修改）；删除/恢复路径当前为 `{configIds}`（批量删）或 `{configId}`（逐项），口径待统一，下游应以事件为失效信号、按 `PlatformConfigSync` 拉全量收敛 |
| `EventLicensePlanChanged` | `license.plan.changed` | 许可证套餐已变更（套餐订单支付成功 / 平台侧套餐调整联动重签），回调 `data` 含 `{planCode, planName, billing, validUntil}`；收到后应调 `Current` 拉取重签信封，载荷 `plan` 快照（`PayloadPlan`，见 §3.1）即新套餐 |

---

## 3. 纯函数层：签名与信封

### 3.1 信封结构体

#### `Payload` - 许可证签发载荷（`protocol/envelope.go`）

**字段顺序即 JSON 序列化顺序，直接决定签名内容：新增字段只允许追加到结构体末尾，禁止插入或调整既有字段顺序，否则历史签名全部失效。**

| 字段 | 类型 | 说明 |
|---|---|---|
| `LicenseId` | `string` | 许可证业务编号（`LIC-...`） |
| `UserId` | `string` | 用户业务编号（`USR-...`） |
| `ProjectId` | `string` | 项目业务编号（`PRJ-...`） |
| `InstanceId` | `string` | 实例业务编号（`INS-...`） |
| `Environment` | `string` | 部署环境 |
| `ValidFrom` | `string` | 生效时间（RFC3339，空串 = 不限制） |
| `ValidUntil` | `string` | 到期时间（RFC3339，空串 = 永久授权） |
| `MaintenanceUntil` | `string` | 维保到期时间（RFC3339，空串 = 不限制） |
| `UpgradeUntil` | `string` | 升级权到期时间（RFC3339，空串 = 不限制） |
| `GraceDays` | `int` | 宽限期（天） |
| `VersionRange` | `string` | 允许的项目版本范围（空 = 不限制） |
| `Entitlements` | `map[string]any` | 统一权益表（`模块编码 → bool / 整数 / 小数`） |
| `Binding` | `*Binding` | 绑定信息（类型/值，如设备绑定） |
| `IssuedAt` | `string` | 签发时间（RFC3339） |
| `KeyVersion` | `string` | 签名密钥版本（选公钥用） |
| `Nonce` | `string` | 防重放随机值 |
| `BindingPolicy` | `string` | 绑定策略：`single`（单机）/ `seats`（多机席位），历史无该字段的信封按 `single` 缺省解释 |
| `SeatLimit` | `int` | 席位上限（`single` 固定为 1，`seats` 至少为 2） |
| `Plan` | `*PayloadPlan` | 当前生效付费套餐快照（`plan,omitempty`：`{code, name, billing}`；`nil` = 免费授权/无套餐，不进 canonical，存量签名不受影响） |

#### `Envelope` - 签名信封

| 字段 | 类型 | 说明 |
|---|---|---|
| `Version` | `int` | 信封版本（= `EnvelopeVersion`） |
| `Algorithm` | `string` | 签名算法（= `Algorithm`） |
| `Payload` | `Payload` | 签发载荷 |
| `Signature` | `string` | 对 `MarshalPayload(Payload)` 字节的 Ed25519 签名（hex） |

### 3.2 序列化与解析

| 函数 | 签名 | 说明 |
|---|---|---|
| `MarshalPayload` | `func MarshalPayload(payload Payload) ([]byte, error)` | 序列化载荷为待签名字节。结构体字段顺序稳定，map 字段（entitlements）由 `encoding/json` 按键名排序，同一载荷任意时刻序列化结果字节一致 |
| `ParseEnvelope` | `func ParseEnvelope(data []byte) (envelope Envelope, rawPayload []byte, err error)` | 解析信封 JSON，同时返回**载荷原始字节**。验签必须基于载荷原文（而非重序列化），平台只追加新字段时原文验签天然兼容 |

### 3.3 签名 keyset（`protocol/keyset.go`）

`KeysetPayload` 的字段顺序固定为 `projectNo/revision/issuedAt/licenseKeys/releaseKeys/keyVersion/nonce`；公钥项为 `{keyVersion, publicKey}` 并按版本排序。`KeysetEnvelope` 与许可证信封同构，但由 bootstrap 根签名。

```go
func ParseKeyset(data []byte) (envelope KeysetEnvelope, rawPayload []byte, err error)
func VerifyKeyset(raw []byte, projectNo string, roots map[string]string, minimumRevision int64) (*KeysetEnvelope, error)
```

`VerifyKeyset` 始终基于 payload 原始 JSON 验签，并强制项目精确匹配、有效公钥、根版本与 revision 防回退。较低 revision 拒绝，同一可信 keyset 允许幂等恢复；错根、跨项目、篡改和同版本不同公钥均失败。运行面还会拒绝同 revision 不同内容，并在候选 keyset 与业务信封全部通过后才原子提交、加密持久化。

### 3.4 Licence 链式工具类（nil 安全，全局变量 `licence.Licence`）

值语义：每个方法返回副本，不修改原实例。`*LicenceClass` 方法：

| 方法 | 签名 | 说明 |
|---|---|---|
| `Payload` | `(this *LicenceClass) Payload(payload Payload) *LicenceClass` | 设置待签发载荷 |
| `Seed` | `(this *LicenceClass) Seed(seed []byte) *LicenceClass` | 设置私钥种子（32 字节） |
| `PublicKey` | `(this *LicenceClass) PublicKey(publicKey string) *LicenceClass` | 设置验签公钥（hex） |
| `GenerateKeyPair` | `(this *LicenceClass) GenerateKeyPair() *LicenceClass` | 生成新 Ed25519 密钥对并写入实例 |
| `KeyPair` | `(this *LicenceClass) KeyPair() (seed []byte, publicKey string)` | 取当前私钥种子与公钥（hex） |
| `Issue` | `(this *LicenceClass) Issue() (Envelope, error)` | 签发：序列化当前载荷并签名，组装完整信封 |
| `Sign` | `(this *LicenceClass) Sign(payloadBytes []byte) (string, error)` | 对任意字节做 Ed25519 签名，返回 hex 签名 |
| `Verify` | `(this *LicenceClass) Verify(envelope Envelope, publicKey ...string) bool` | 校验完整信封：重序列化载荷并验签（可传参覆盖当前公钥） |
| `VerifySign` | `(this *LicenceClass) VerifySign(payloadBytes []byte, signatureHex string, publicKey ...string) bool` | 用公钥校验载荷签名（可传参覆盖当前公钥） |
| `VerifyRaw` | `(this *LicenceClass) VerifyRaw(rawPayload []byte, signatureHex string, publicKey ...string) bool` | **验签首选**：对载荷原文验签，兼容平台只追加的新字段 |
| `Parse` | `(this *LicenceClass) Parse(data []byte) (Envelope, error)` | 解析信封 JSON |
| `Nonce` | `(this *LicenceClass) Nonce() string` | 生成随机挑战值（hex 编码 16 字节），作载荷防重放 nonce |

典型链式用法：

```go
envelope, err := licence.Licence.Payload(payload).GenerateKeyPair().Issue()
ok := licence.Licence.PublicKey(publicKey).Verify(envelope)
ok2 := licence.Licence.VerifyRaw(rawPayload, envelope.Signature, publicKey)
```

> 注意：`Verify` 基于重序列化（丢未知字段），生产环境验签请用 `VerifyRaw` + `ParseEnvelope` 的载荷原文。

---

## 4. 版本范围判定

### `VersionInRange`（`protocol/version-range.go`）

```go
func VersionInRange(version string, rangeExpr string) bool
```

判断版本号是否落在版本范围表达式内，与平台 `app/common/version-range.go` 语义完全一致。

- 表达式为空 = 不限制（返回 `true`）；
- 空格或逗号分隔多个比较子，如 `">=2.0.0 <3.0.0"`、`">=2.0.0, <3.0.0"`；
- 支持算子：`>=` `>` `<=` `<` `=` `==` `!=`（`==` 等价 `=`）；
- 版本号按 `a.b.c` 数值比较（缺段补 0，容忍前导 `v`/`V`）；
- 表达式非法或版本号无法解析 = 拒绝（返回 `false`，安全兜底）。

```go
licence.VersionInRange("2.3.1", ">=2.0.0 <3.0.0") // true
```

---

## 5. 实例指纹

### `FingerprintProvider`（`runtime/fingerprint.go`）

```go
type FingerprintProvider func() (string, error)
```

自定义实例指纹提供者。容器/云主机等硬件因子不稳定的场景由业务注入稳定指纹源；返回值为指纹原文，SDK 统一加盐哈希后使用。

### `FingerprintHash`

```go
func FingerprintHash(salt string, override string, provider FingerprintProvider) (string, error)
```

生成实例指纹哈希（64 位 hex）：

| 参数 | 说明 |
|---|---|
| `salt` | 项目盐（与实例登记时使用的盐一致） |
| `override` | 显式指纹哈希（非空直接返回，视为业务已完成采集与哈希） |
| `provider` | 自定义指纹提供者（非 nil 时优先于自动采集） |

默认采集机器 ID + 系统 UUID + 主板序列号多因子加盐 SHA-256（禁止单用 IP/MAC）；单因子不可得的平台按既定降级组合（有几个用几个），全不可得时返回错误——此时必须注入 `FingerprintProvider`。

---

## 6. 安全存储接口

### `Store`（`runtime/store.go`）

```go
type Store interface {
    Load() ([]byte, error)   // 读取密文状态并解密；不存在返回 nil, nil
    Save(data []byte) error  // 加密并原子写入状态
    Clear() error            // 清除状态
}
```

activationToken / 客户端私钥 / 信封缓存只允许经 `Store` 持久化。默认实现为 AES-256-GCM 加密文件（密钥派生自 项目盐 + 实例指纹，权限 0600，文件名 `licence-<licenseNo>.state`）；需要系统密钥库（DPAPI/Keychain/keyring）时实现该接口并在 `licence.Options.Store` 注入。

---

## 7. 运行面客户端 Client

### 7.1 配置 `Options`

```go
type Options struct {
    ServerURL          string                 // 平台地址（必填），如 "https://apis.inis.cn"
    ProjectNo          string                 // 项目编号（使用 BootstrapPublicKeys 时必填）
    LicenseNo          string                 // 许可证编号（必填），格式 LIC-{年}-XXXXXX
    InstanceNo         string                 // 部署实例编号（可选，许可证绑定实例时上送）
    DeviceName         string                 // 机器名称（可选，仅供席位列表展示；缺省取 os.Hostname）
    SiteDomain         string                 // 站点域名（可选，供平台实例/许可证列表识别站点；随 activate/validate 上送，缺省为空）
    Salt               string                 // 指纹盐（必填，与实例登记时一致）
    PublicKeys         map[string]string      // 静态 license 公钥（与 BootstrapPublicKeys 至少一种）
    ReleasePublicKeys  map[string]string      // 静态 release 公钥（可由动态 keyset 提供）
    BootstrapPublicKeys map[string]string     // bootstrap 根公钥，验证动态 keyset
    StorageDir         string                 // 状态存储目录（默认 ./runtime/licence）
    Fingerprint        string                 // 显式指纹哈希（可选，覆盖自动采集）
    Provider           FingerprintProvider    // 自定义指纹提供者（可选）
    Store              Store                  // 自定义安全存储（可选）
    Version            string                 // 当前项目版本（随校验上送）
    RefreshInterval    time.Duration          // 校验刷新间隔（默认 12 小时，建议 12~24 小时）
    HTTPTimeout        time.Duration          // 单次请求超时（默认 15 秒）
    Transport          Transport              // 零值 HTTP；可选 TransportGRPC
    GRPC               GRPCOptions
    OnStatusChange     func(oldStatus string, newStatus string) // 状态变化回调（可选）
    CommandPullTimeout time.Duration          // 指令长轮询 hold（默认 25 秒，服务端上限 30 秒）
    CommandHandlers    map[string]CommandHandler // 自定义指令动作（与内置同名时覆盖内置，须幂等）
    DisableCommands    bool                   // 关闭实例指令通道（默认 false=开启）
}
```

### 7.2 创建与生命周期

| 方法 | 签名 | 说明 |
|---|---|---|
| `New` | `func New(options Options) (*Client, error)` | 创建客户端：归一化配置 + 采集指纹 + 初始化存储，**不发起网络请求**。必填校验：`ServerURL` / `LicenseNo` / `Salt`，且 `PublicKeys` 与 `BootstrapPublicKeys` 至少一种；使用 bootstrap 根时 `ProjectNo` 必填 |
| `Start` | `func (this *Client) Start(ctx context.Context) error` | 启动：恢复本地状态（读存储 → 验签缓存信封）或执行首激活（生成客户端密钥对 + 注册公钥 + 换令牌），随后进入后台滑动刷新循环。有可验签的本地缓存信封时，平台不可达也能降级启动（按本地时间维度给出 `GRACE` / `EXPIRED` 状态）；无缓存且激活失败时返回错误 |
| `Stop` | `func (this *Client) Stop()` | 停止后台刷新循环 |
| `Close` | `func (this *Client) Close() error` | 释放 HTTP idle connection 或复用的 gRPC connection；可重复调用 |
| `Reset` | `func (this *Client) Reset() error` | 清除本机运行状态（token/客户端私钥/信封/派生缓存全清），**不通知平台释放席位**；下次 `Start` 以同一指纹重新激活，由服务端复用或重新占用原席位 |

后台循环行为（开发者零感知）：

- 每 `RefreshInterval`（±10% 抖动防惊群）自动 `validate` 滑动续期；网络故障退避 1 分钟重试；
- 每个请求自动携带客户端私钥签名（校时时间戳 + nonce 防重放）；
- 断网/平台故障自动按本地缓存信封降级运行（宽限内 `GRACE`，耗尽 `EXPIRED`）；
- 许可证被续期/调整权益后新信封自动下发、验签、替换缓存；
- `validate` 返回 `EXPIRED` 时自动清除本地凭证并尝试重新激活。
- `SEAT_LIMIT_EXCEEDED` / `SEAT_RELEASED` 为非自动恢复终态：后台循环立即停摆，不做任何自动重试/重激活（处置语义见 §2.2 与 README §4.1）。

### 7.3 业务闸门方法

| 方法 | 签名 | 说明 |
|---|---|---|
| `Status` | `func (this *Client) Status() string` | 当前授权状态（状态码见 §2.2），业务据此放行/降级 |
| `SeatNo` | `func (this *Client) SeatNo() string` | 当前机器的席位编号（尚未激活或历史服务端未返回时为空；仅展示/排障） |
| `DeviceName` | `func (this *Client) DeviceName() string` | 实际生效的机器名称（`Options.DeviceName` 或其缺省主机名，与激活上送值一致） |
| `SiteDomain` | `func (this *Client) SiteDomain() string` | 实际生效的站点域名（`Options.SiteDomain`，去空白限长 256，缺省为空串） |
| `Envelope` | `func (this *Client) Envelope() (Envelope, bool)` | 当前缓存信封（第二返回值标识是否存在） |
| `GetBool` | `func (this *Client) GetBool(code string) (bool, bool)` | 布尔权益读取：载荷 `entitlements[code]`（键缺省/类型不符返回 false, false；不含状态闸门，需配合 `Status()`） |
| `GetInt` | `func (this *Client) GetInt(code string) (int64, bool)` | 整数权益读取：载荷 `entitlements[code]`（小数或非数值返回 0, false） |
| `GetFloat` | `func (this *Client) GetFloat(code string) (float64, bool)` | 数值权益读取：载荷 `entitlements[code]`（整数与小数均接受） |
| `CheckVersion` | `func (this *Client) CheckVersion(version string) bool` | 版本范围本地判定（与平台语义一致，空范围 = 不限制） |
| `ReportUsage` | `func (this *Client) ReportUsage(usage map[string]int64)` | 用量上报：合并进待上报表，随下次 validate 携带，服务端确认后清空 |
| `Reactivate` | `func (this *Client) Reactivate(ctx context.Context) error` | 重新激活（换机/令牌丢失/EXPIRED 引导路径）：生成新客户端密钥对重新绑定，旧公钥随旧激活记录失效 |
| `Current` | `func (this *Client) Current(ctx context.Context) (Envelope, error)` | 按需拉取当前生效信封（不做滑动刷新；失败返回错误，不影响本地缓存） |

典型接入：

```go
client, err := licence.New(licence.Options{
    ServerURL: "https://apis.inis.cn", LicenseNo: "LIC-2026-000123",
    Salt: "my-project-salt",
    PublicKeys: map[string]string{"license-key-INIS-202608-1a2b3c": "<平台按项目导出的公钥 hex>"},
    Version: "2.3.1",
})
if err = client.Start(context.Background()); err != nil {
    panic(err)
}
defer client.Stop()

if licencePass, ok := client.GetBool("report.advanced"); ok && licencePass { /* 开放高级报表 */ }
if maxUsers, ok := client.GetInt("max_users"); ok { /* 额度内 */ }
if quotaGB, ok := client.GetFloat("max_storage_gb"); ok { /* 小数额度 */ }
if !client.CheckVersion("2.3.1") { /* 当前版本不在授权范围 */ }
```

### 7.4 API 商城调用（`lic.Apis`，阶段 4 / 阶段 5 T23 已落地）

API 商城（IP 定位等付费能力）挂在**已激活的同一个 `Client`** 上，零额外凭证、零额外客户端。
typed 方法走与运行面相同的双协议传输与请求签名（`Options.Transport` 切换不改业务调用），
依赖方向 `runtime` → `apis`（`apis` 只处理 JSON，不 import proto/传输实现）。

**按能力子包分类**：`licence/apis` 根包挂载各能力子资源（与 admin 资源组同风格），
跨能力语义留在根包；共享核心件下沉 `apis/core` 并由根包以类型别名 re-export：

```
licence/apis/
├── core/      # 共享件唯一实现：Doer 窄接口 / Error + 17 业务码常量 + ErrNotActivated /
│              #   Receipt / ParseEnvelope（唯一信封解析点）/ ResolveRequestID（幂等键助手）；只依赖标准库
├── iplocate/  # IP 定位能力：Resource{Query(ctx, ip, requestId…)} + Result 类型
├── email/     # 邮件代发能力：Resource{Send(ctx, input, requestId…)} + Input / Result 类型
├── holiday/   # 法定节假日查询能力（cn-holiday）：Resource{Check/Year(ctx, …, requestId…)} + CheckResult/YearResult/Period
├── region/    # 行政区划代码能力（cn-region）：Resource{Lookup/Children/Provinces/Search} + Region/LookupResult/ChildrenResult/SearchInput/SearchResult + 层级常量/LevelName
├── workday/   # 工作日计算能力（cn-workday）：Resource{Check/Next/Add/Diff} + CheckResult/NextResult/AddResult/DiffResult
├── uscc/      # 统一社会信用代码能力（uscc-validate）：Resource{Validate/Parse} + ValidateResult/ParseResult
├── idcard/    # 身份证号能力（id-card）：Resource{Validate/Parse} + ValidateResult/ParseResult
├── postcode/  # 邮政编码能力（cn-postcode）：Resource{Lookup/Adcode/Search} + Entry/LookupResult/SearchInput/SearchResult
├── lunar/     # 农历与节气能力（cn-lunar）：Resource{Convert/Day/Terms} + ConvertInput/SolarInfo/LunarInfo/ConvertResult/DayResult/SolarTermInfo/TermsResult
├── country/   # 国家/地区基础数据能力（country-info）：Resource{Lookup/Search/List} + Country/SearchInput/SearchResult/ListResult
├── phone/     # 手机号归属地能力（phone-locate）：Resource{Lookup} + LookupResult（仅脱敏号码）
├── sitecheck/ # 网站可用性与 TLS 检测能力（site-check）：Resource{Check} + CheckResult/TLSInfo
├── uaparse/   # UA 解析能力（ua-parse）：Resource{Parse} + ParseResult/BrowserInfo/OSInfo/EngineInfo
├── oauth/     # 三方授权登录中转能力（oauth-login）：Resource{Providers/Authorize/Exchange} + ProviderInfo/ProvidersResult/AuthorizeInput/AuthorizeResult/Profile + Provider* 渠道常量
├── llm/       # LLM 网关独立轻客户端（不挂 lic.Apis：sk-key Bearer 认证，见 §7.5）
├── client.go  # 根 Client：挂载 IPLocate / Email / SignIn / Referral / Holiday / Region / OAuth 及 9 个扩展能力子资源 + 共享件 type alias re-export
├── invoke.go  # Invoke 通用兜底（跨能力，留根包）
├── products.go # Products API 产品目录与定价（跨能力，留根包；只读无回执）
└── usage.go   # Usage 用量对账（跨能力，留根包）
```

```go
import (
    "github.com/inis-io/aide/licence/apis"
    "github.com/inis-io/aide/licence/apis/email"
    "github.com/inis-io/aide/licence/apis/iplocate"
)

type InvokeInput struct {           // 通用调用入参（新能力零发版兜底）
    Capability string               // 能力编码（须已注册且有在售产品）
    Action     string               // 动作（单动作能力可为空）
    Params     map[string]any       // 业务参数（能力自定义）
    ProductId  int64                // 显式产品选择（0 = 服务端解析）
    Quantity   int64                // 声明最大计量数（默认 1）
    RequestId  string               // 调用级幂等键（缺省自动生成 req_ + 32 位 UUID）
}
type email.Input struct {          // 邮件代发入参（上送条数 1..20、主题 1..200、正文 1..128 KiB）
    To      []string                // 收件人（服务端剥离显示名、取裸地址去重）
    Subject string
    Content string                  // 正文原文（原样投递，不做模板替换）
    HTML    bool                    // false = text/plain；true = text/html
}
type UsageQuery struct {            // 流水查询（proto UsageRequest 的客户端子集）
    Page, Limit int
    Order, Capability string
    ProductId   int64
    ChargeMode, Result, CacheHit string
    RequestId   string              // 流水筛选（完整行 request_id 精确匹配，与调用级幂等键无关）
    CreateAt    []int64             // 调用时间区间 [起, 止]（毫秒；HTTP 序列化为 createAt[]=v）
}
type apis.Error struct {            // 业务拒绝（errors.As 断言；根包别名 = core.Error）
    Code       string               // 业务码（ErrorCode* 常量，双协议逐字一致）
    Message    string
    Detail     map[string]any       // 闸门明细（retryAfterMs/scope/resetAt/limit/monthSpent …）
    HTTPStatus int                  // HTTP 等价状态码（licen-hub docs/plan/apis/04 §2.4 表推导）
}
```

| 方法 | 签名 | 说明 |
|---|---|---|
| `Client.Invoke` | `func (this *Client) Invoke(ctx context.Context, input InvokeInput) (json.RawMessage, Receipt, error)` | 通用能力调用（`POST /api/v1/apis/invoke` / `ApisRuntimeService.Invoke`）；出参 JSON 返回（HTTP 原文直传 / gRPC 经 `google.protobuf.Struct` 重新序列化的等价 JSON，键序不保证一致），客户按 JSON 解析自解 |
| `Client.Usage` | `func (this *Client) Usage(ctx context.Context, query UsageQuery) (UsagePage, error)` | 调用流水自助查询（`GET /api/v1/apis/usage` / `ApisRuntimeService.Usage`）；只读，不计量不收费，**无回执** |
| `Client.Account` | `func (this *Client) Account(ctx context.Context) (AccountView, error)` | 账户总览自助查询（`GET /api/v1/apis/account` / `ApisRuntimeService.Account`）；只读，不计量不收费，**无回执**；身份由凭证推导（只能查自己），返回余额/积分与冻结、账户状态、账号头像 |
| `Client.Products` | `func (this *Client) Products(ctx context.Context) (ProductsResult, error)` | API 产品目录与定价自助查询（`GET /api/v1/apis/products` / `ApisRuntimeService.Products`）；只读，不计量不收费，**无回执**；返回全部 API 产品的按量单价 `MeteredPrice`（万分/计量单位）、`PointsDeduct`、`PointsPrice`（万分之一积分/计量单位，开启积分抵扣时非 0）、免费额度与缓存折扣 |
| `Client.IPLocate.Query` | `func (this *Resource) Query(ctx context.Context, ip string, requestId ...string) (iplocate.Result, Receipt, error)` | IP 归属地查询（`POST /api/v1/apis/ip-locate/query` / `ApisRuntimeService.IPLocate`）；能力/动作/计量数由服务端固定 |
| `Client.Email.Send` | `func (this *Resource) Send(ctx context.Context, input email.Input, requestId ...string) (email.Result, Receipt, error)` | 邮件代发（`POST /api/v1/apis/mail-send/send` / `ApisRuntimeService.MailSend`）；按实际收件人数计量（每封计 1），全部成功才算交付 |
| `Client.Holiday.Check` | `func (this *Resource) Check(ctx context.Context, date string, requestId ...string) (holiday.CheckResult, Receipt, error)` | 法定节假日单日判定（`POST /api/v1/apis/cn-holiday/check` / `ApisRuntimeService.HolidayCheck`）；每次计 1，缓存命中按产品折扣计费 |
| `Client.Holiday.Year` | `func (this *Resource) Year(ctx context.Context, year int, requestId ...string) (holiday.YearResult, Receipt, error)` | 法定节假日整年安排（`POST /api/v1/apis/cn-holiday/year` / `ApisRuntimeService.HolidayYear`）；每次计 1，返回放假区间与调休上班日 |
| `Client.Region.Lookup` | `func (this *Resource) Lookup(ctx context.Context, code string, requestId ...string) (region.LookupResult, Receipt, error)` | 行政区划按代码查详情与完整行政路径（`POST /api/v1/apis/cn-region/lookup` / `ApisRuntimeService.RegionLookup`）；代码 6~12 位右侧自动补零到 12 位，未知代码 NOT_FOUND |
| `Client.Region.Children` | `func (this *Resource) Children(ctx context.Context, parentCode string, requestId ...string) (region.ChildrenResult, Receipt, error)` | 行政区划按上级代码查直接下级（`POST /api/v1/apis/cn-region/children` / `ApisRuntimeService.RegionChildren`）；空 parentCode = 全国省级列表（Parent 为 nil；Level 以实际子节点为准） |
| `Client.Region.Provinces` | `func (this *Resource) Provinces(ctx context.Context, requestId ...string) (region.ChildrenResult, Receipt, error)` | 全国省级行政区划列表（等价 `Children(ctx, "")`，同一 HTTP/gRPC 端点）；Parent 恒为 nil、Level=1 |
| `Client.Region.Search` | `func (this *Resource) Search(ctx context.Context, input region.SearchInput, requestId ...string) (region.SearchResult, Receipt, error)` | 行政区划关键词搜索（`POST /api/v1/apis/cn-region/search` / `ApisRuntimeService.RegionSearch`）；Keyword 必填、Level 0=不限、Limit 0=默认 20 上限 100，返回 Truncated 截断标记 |
| `Client.Workday.Check` | `Check(ctx, date string, requestId ...string) (workday.CheckResult, Receipt, error)` | 工作日单日判定（`POST /api/v1/apis/cn-workday/check` / `WorkdayCheck`）；date=YYYY-MM-DD，2000~2100 |
| `Client.Workday.Next` | `Next(ctx, date string, includeSelf bool, requestId ...string) (workday.NextResult, Receipt, error)` | 下一个工作日（`/cn-workday/next` / `WorkdayNext`）；includeSelf=true 当日为工作日时返回当日 |
| `Client.Workday.Add` | `Add(ctx, date string, days int, requestId ...string) (workday.AddResult, Receipt, error)` | 工作日加减推算（`/cn-workday/add` / `WorkdayAdd`）；days 正数向后、负数向前，-3660~3660 |
| `Client.Workday.Diff` | `Diff(ctx, startDate, endDate string, requestId ...string) (workday.DiffResult, Receipt, error)` | 工作日区间统计（`/cn-workday/diff` / `WorkdayDiff`）；含首尾，跨度 ≤3660 天 |
| `Client.USCC.Validate` | `Validate(ctx, code string, requestId ...string) (uscc.ValidateResult, Receipt, error)` | 统一社会信用代码校验（`/uscc-validate/validate` / `USCCValidate`）；非法格式返回 valid=false + reason |
| `Client.USCC.Parse` | `Parse(ctx, code string, requestId ...string) (uscc.ParseResult, Receipt, error)` | 统一社会信用代码解析（`/uscc-validate/parse` / `USCCParse`）；含登记管理部门/机构类别/行政区划路径/组织机构代码 |
| `Client.IDCard.Validate` | `Validate(ctx, idCard string, requestId ...string) (idcard.ValidateResult, Receipt, error)` | 身份证号校验（`/id-card/validate` / `IDCardValidate`）；仅返回脱敏号码 |
| `Client.IDCard.Parse` | `Parse(ctx, idCard string, requestId ...string) (idcard.ParseResult, Receipt, error)` | 身份证号解析（`/id-card/parse` / `IDCardParse`）；出生日期/性别/年龄/行政区划，仅返回脱敏号码 |
| `Client.Postcode.Lookup` | `Lookup(ctx, postcode string, requestId ...string) (postcode.LookupResult, Receipt, error)` | 按邮编反查地区（`/cn-postcode/lookup` / `PostcodeLookup`）；postcode 6 位 |
| `Client.Postcode.Adcode` | `Adcode(ctx, adcode string, requestId ...string) (postcode.Entry, Receipt, error)` | 按行政区划代码查邮编（`/cn-postcode/adcode` / `PostcodeAdcode`）；adcode 6~12 位 |
| `Client.Postcode.Search` | `Search(ctx, input postcode.SearchInput, requestId ...string) (postcode.SearchResult, Receipt, error)` | 邮编关键词搜索（`/cn-postcode/search` / `PostcodeSearch`）；Keyword 1~64 字、Limit 0=默认 20 上限 100 |
| `Client.Lunar.Convert` | `Convert(ctx, input lunar.ConvertInput, requestId ...string) (lunar.ConvertResult, Receipt, error)` | 公农历互转（`/cn-lunar/convert` / `LunarConvert`）；传 Date 公转农，否则 LunarYear/Month/Day/IsLeapMonth 农转公 |
| `Client.Lunar.Day` | `Day(ctx, date string, requestId ...string) (lunar.DayResult, Receipt, error)` | 单日农历详情（`/cn-lunar/day` / `LunarDay`）；含节气与农历/公历节日 |
| `Client.Lunar.Terms` | `Terms(ctx, year int, requestId ...string) (lunar.TermsResult, Receipt, error)` | 全年二十四节气（`/cn-lunar/terms` / `LunarTerms`）；year 1900~2100 |
| `Client.Country.Lookup` | `Lookup(ctx, code string, requestId ...string) (country.Country, Receipt, error)` | 国家/地区代码查询（`/country-info/lookup` / `CountryLookup`）；alpha-2/alpha-3/数字码，大小写不敏感 |
| `Client.Country.Search` | `Search(ctx, input country.SearchInput, requestId ...string) (country.SearchResult, Receipt, error)` | 国家/地区搜索（`/country-info/search` / `CountrySearch`）；中英文名/本地名/别名/代码/首都/区号/货币/大洲 |
| `Client.Country.List` | `List(ctx, continent string, requestId ...string) (country.ListResult, Receipt, error)` | 国家/地区列表（`/country-info/list` / `CountryList`）；continent 代码或中文大洲名，空=全部 |
| `Client.Phone.Lookup` | `Lookup(ctx, phone string, requestId ...string) (phone.LookupResult, Receipt, error)` | 手机号归属地（`/phone-locate/lookup` / `PhoneLookup`）；7 位或 11 位，支持 +86/分隔符，响应仅含脱敏号码 |
| `Client.SiteCheck.Check` | `Check(ctx, url string, requestId ...string) (sitecheck.CheckResult, Receipt, error)` | 网站可用性与 TLS 检测（`/site-check/check` / `SiteCheck`）；公网 http/https，返回状态码/耗时/重定向/TLS |
| `Client.UAParse.Parse` | `Parse(ctx, ua string, requestId ...string) (uaparse.ParseResult, Receipt, error)` | UA 解析（`/ua-parse/parse` / `UAParse`）；1~2048 字，返回浏览器/OS/引擎/平台/移动端/爬虫 |
| `Client.OAuth.Providers` | `Providers(ctx context.Context, requestId ...string) (oauth.ProvidersResult, Receipt, error)` | 三方授权登录渠道列表（`/oauth-login/providers` / `OAuthProviders`）；无入参，只返回渠道状态与生效 scopes，不含密钥 |
| `Client.OAuth.Authorize` | `Authorize(ctx context.Context, input oauth.AuthorizeInput, requestId ...string) (oauth.AuthorizeResult, Receipt, error)` | 创建三方授权链接（`/oauth-login/authorize` / `OAuthAuthorize`）；provider + redirectUri（非本机必须 https）+ 可选 state（≤512 字），返回 authorizeUrl/state/expiresAt |
| `Client.OAuth.Exchange` | `Exchange(ctx context.Context, ticket string, requestId ...string) (oauth.Profile, Receipt, error)` | 消费回调附带的一次性 ticket（5 分钟有效、绑定调用者用户）换取归一化资料（`/oauth-login/exchange` / `OAuthExchange`）；无效/过期/跨用户统一 NOT_FOUND |

配套类型：`Receipt`（计量回执：`RequestId/ChargeMode/CacheHit/Quantity/Amount/QuotaRemaining/BalanceAfter/ServerTime/Asset/PointsAmount`，
`apis.Receipt = core.Receipt` 别名；`Asset` 为扣费资产 amount/points（空 = amount），`PointsAmount` 为积分轨实收积分、
单位万分之一积分，amount 轨恒为 0——产品开启「允许积分抵扣」且积分充足时按量层优先扣积分，100 积分 = 1 元）、`iplocate.Result`（归属地 10 字段）、`email.Result`（sent/recipients/subject 3 字段）、
`UsagePage{Records, Count, Page}` / `UsageRecord`（14 字段）、`AccountView{Balance, Frozen, PointsBalance, PointsFrozen, Status, Avatar}`
（单位：Balance/Frozen 万分，PointsBalance/PointsFrozen 万分之一积分）、`ProductsResult{Products []ProductPricing}`（`ProductPricing` 含 `ProductId/ProductNo/Capability/Name/Status/MeterUnit/MeteredPrice/PointsDeduct/PointsPrice/FreeDailyQuota/FreeMonthlyQuota/TrialQuota/CacheDiscount`；MeteredPrice 万分/计量单位，PointsPrice 万分之一积分/计量单位）、`Error` + `ErrNotActivated` + `ErrorCode*`（17 个业务码常量）
+ `HTTPStatusByCode(code) int`（以上四者由 `apis` 根包 re-export，既有引用零改动）。

语义要点：

- **幂等键**：`Invoke`/`IPLocate.Query`/`Email.Send`/`Holiday.Check`/`Holiday.Year`/`Region.*`/`OAuth.*` 及全部扩展能力 typed 方法（`Workday`/`USCC`/`IDCard`/`Postcode`/`Lunar`/`Country`/`Phone`/`SiteCheck`/`UAParse`）缺省自动生成 `req_` + 32 位无横线 UUID，随 `X-Request-Id`（HTTP）或
  metadata `x-request-id`（gRPC）下发，**不进签名 canonical**；`Receipt.RequestId` 回显本次实际用键。
  自填时不得使用系统保留前缀 `renew:` / `sys:`；重试必须复用同一值。
- **错误**：双协议统一 `*apis.Error`（HTTP 失败信封 `code/msg/detail` 与 gRPC `errdetails.ErrorInfo.Reason`
  在传输层合成为同一形态）；调用方取消/超时与传输层故障保持传输错误形态（不伪装业务码）。
- **未激活闸门**：无 activation token 或授权状态为吊销/暂停/席位释放等非放行终态时本地返回
  `apis.ErrNotActivated`（不发请求）。授权过期仅限制套餐功能权益，不影响 API 商城产品：
  自然过期 `EXPIRED` 对全部 API 能力（账户增长、邮件代发、IP 定位、Invoke、Usage 与全部 typed 能力）均放行。
- **新增能力落点**：在 `licence/apis/` 下新增能力子包（Resource + 能力专属类型，共享件一律用 `apis/core`），
  由根 `Client` 挂载为 `lic.Apis.<能力名>`；施工步骤见 licen-hub `docs/plan/apis/08` 能力接入指南。

### 7.5 LLM 网关调用（`apis/llm` 独立轻客户端）

AI 大模型统一网关（OpenAI 兼容协议）的 typed 客户端。**形态与 §7.4 能力子包不同**：
不挂 `lic.Apis`、不经 `core.Doer`——LLM 网关用商城 API 密钥（`sk-` 前缀，Bearer 认证）
而非许可证签名头族，调用方也不一定持有许可证。本包只依赖标准库（HTTP-only，
不做 gRPC），与 `licence.New(...)` 激活流程无关；两者扣同一份商城钱包/订阅/免费额度。

```go
import "github.com/inis-io/aide/licence/apis/llm"

// 构造：baseURL 须含 /v1（末尾 / 自动裁剪，不自动补 /v1）；空 baseURL/apiKey 构造期 panic
client := llm.NewClient("https://{平台域名}/v1", "sk-xxxx",
    llm.WithTimeout(120*time.Second),  // 默认 120s；注入 WithHTTPClient 后不生效
    llm.WithHTTPClient(custom),         // 可选：连接池/代理/熔断交给它
    llm.WithHeader("X-Team", "pay"),    // 可选：自定义头（不可覆盖认证头）
    llm.WithRequestID("req_xxx"),       // 可选：默认幂等键（单次调用参数优先）
)

type ChatRequest struct {
    Model       string            // 模型 id（先 Models 对清单；未上架/未定价被拒）
    Messages    []Message         // {Role, Content, Name?, ToolCallID?, ToolCalls?（RawMessage 透传）}
    MaxTokens   int               // 0 = 不限制
    Temperature *float64          // nil = 上游默认
    Tools       json.RawMessage   // 原样透传，不建模
    Stream      bool              // json:"-"，由 Chat/ChatStream 方法强制（Extra 偷渡被 typed 冲突集过滤）
    Extra       map[string]any    // 厂商扩展字段并入顶层（与 typed 字段冲突时 typed 优先）
}
```

| 方法 | 签名 | 说明 |
|---|---|---|
| `NewClient` | `func NewClient(baseURL, apiKey string, opts ...Option) *Client` | 构造客户端（Option：`WithHTTPClient` / `WithTimeout` / `WithHeader` / `WithRequestID`） |
| `Chat` | `func (this *Client) Chat(ctx context.Context, input ChatRequest, requestId ...string) (*ChatResponse, error)` | 非流式对话补全（`POST /v1/chat/completions`，强制 `stream` 缺省=false）；`ChatResponse.RequestId` 取自 X-Request-Id 响应头 |
| `ChatStream` | `func (this *Client) ChatStream(ctx context.Context, input ChatRequest, requestId ...string) (*Stream, error)` | 流式对话（同路径，强制 `stream:true`）；返回 SSE 迭代器，用完必须 `Close` |
| `Stream.Recv` | `func (this *Stream) Recv() (ChatChunk, error)` | 逐帧返回增量；`[DONE]` 转 `io.EOF`；坏帧跳过不中断；未见 `[DONE]` 截断返回 `io.ErrUnexpectedEOF`；ctx 取消即断流 |
| `Models` | `func (this *Client) Models(ctx context.Context, requestId ...string) ([]Model, error)` | 模型目录（`GET /v1/models`，list 信封解包） |
| `Model` | `func (this *Client) Model(ctx context.Context, id string, requestId ...string) (*Model, error)` | 模型详情（`GET /v1/models/{id}`，id 做 PathEscape） |

配套类型：`ChatResponse`（`Id/Object/Created/Model/Choices/Usage/RequestId`）、`Choice`（`Index/Message/FinishReason`）、
`ChatChunk` + `ChunkChoice`（`Delta` 增量）、`Usage`（`prompt_tokens`/`completion_tokens`/`total_tokens` + 缓存命中/推理分项）、
`Model`（`Id/Object/Created/OwnedBy`）。

错误归一（与 §7.4 的 `apis.Error` 不同体系）：非 2xx 一律 `*llm.Error`（`errors.As` 断言）：

```go
type llm.Error struct {
    HTTPStatus int    // 原始 HTTP 状态码
    Type       string // error.type（authentication_error / invalid_request_error / rate_limit_exceeded / forbidden / api_error）
    Code       string // error.code（ErrorCode* 常量：invalid_api_key / invalid_request_error / model_not_found /
                      //   model_not_priced / forbidden / insufficient_balance / quota_exceeded / rate_limited /
                      //   model_unavailable / upstream_error / server_error，与服务端 writeServiceError 映射逐字一致）
    Message    string
    RequestId  string // X-Request-Id 响应头回显（售后对账用）
    RawError   string // 上游 4xx 透传体非平台格式时的原文摘录（截断 512 字符；平台格式为空）
}
```

- `IsRetryable()` 仅对 `upstream_error` / `server_error` / `model_unavailable` 为 true；
  **SDK 不做自动重试**（服务端已做渠道 failover；额度/余额类错误重试无意义；`rate_limited` 退避节奏由调用方自定）。
- **幂等键**：缺省不携带（服务端生成 `req_` 前缀键并回显响应头）；`WithRequestID` 设默认值，
  方法末参 `requestId ...string` 单次覆盖；重试必须复用同一值（同一 X-Request-Id 重放不重复扣费）。
- **契约出处**：licen-hub `docs/plan/apis/10-LLM网关客户端接入与SDK封装设计方案.md`（错误码表 §3.3）；
  服务端为 `backend/app/api/control/apis/runtime/llm-runtime.go`。

---

### 7.6 项目套餐（在售目录与套餐订单）

项目套餐（付费授权档位）的运行面自助链路挂在已激活的根 `Client` 上，五个 typed 方法与运行面同套
双协议传输与 `activation-sign-v1` 请求签名。licen-hub 为收款商户（inis-pay 收银台）：下单返回
收银台链接，客户在收银台完成支付；SDK 只负责下单/查单/取消。支付成功由平台发出
`license.plan.changed` 回调事件并联动重签许可证信封（载荷追加 `plan` 快照，见 §3.1 `Payload.Plan`），
客户端收到事件后调 `Current` 拉取新信封即生效。

| 方法 | 签名 | HTTP | gRPC |
|---|---|---|---|
| 套餐目录 | `func (this *Client) PlansCatalog(ctx context.Context) (PlansCatalogResult, error)` | `GET /api/v1/plans/catalog` | `PlanRuntimeService.PlanCatalog` |
| 下单 | `func (this *Client) PlanOrderCreate(ctx context.Context, input PlanOrderCreateInput) (PlanOrderCreateResult, error)` | `POST /api/v1/plan-orders/create` | `PlanRuntimeService.PlanOrderCreate` |
| 查单 | `func (this *Client) PlanOrderQuery(ctx context.Context, orderNo string) (PlanOrder, error)` | `POST /api/v1/plan-orders/query` | `PlanRuntimeService.PlanOrderQuery` |
| 取消 | `func (this *Client) PlanOrderCancel(ctx context.Context, orderNo string) (PlanOrder, error)` | `POST /api/v1/plan-orders/cancel` | `PlanRuntimeService.PlanOrderCancel` |
| 订单分页 | `func (this *Client) PlanOrderRows(ctx context.Context, page int) (PlanOrderRowsResult, error)` | `GET /api/v1/plan-orders/rows` | `PlanRuntimeService.PlanOrderRows` |

**类型与常量**（`runtime/plan.go`，根包门面同名别名）：

| 符号 | 说明 |
|---|---|
| `PlanCatalogItem` | 套餐目录项：`PlanCode` / `PlanName` / `SaleStatus`（`on` = 在售；`off` = 停售，选项照常下发、价格正常展示但不可下单，客户端应展示「尚未开售」并禁用购买；已下架套餐不会出现在目录中）/ `Grade`（档位权重，升降级判定依据）/ `Badge` / `Summary` / `Entitlements`（`map[string]any`，与载荷权益表同语义）/ `Options` |
| `PlanCatalogOption` | 计费选项：`Billing` / `Price`（标价，元）/ `SalePrice`（货架价，元：标价算入创始价或折扣后的展示价，创始价与折扣互斥、命中其一不再叠加，不含升级抵扣，仅供展示；下单金额以 `PlanOrderCreate` 结算为准）/ `DiscountTag` / `FounderLeft`（创始价剩余名额，-1 = 非创始价）/ `CreditAmount`（升级抵扣预览，元，0 = 无；仅升级视角下大于 0，随旧套餐剩余期限逐日变化，仅供展示，结算以 `PlanOrderCreate` 为准） |
| `PlanCurrentSnapshot` | 当前生效付费套餐快照：`PlanCode` / `PlanName` / `Billing` / `ValidUntil`（RFC3339） |
| `PlansCatalogResult` | 目录回执：`Plans` + `CurrentPlan`（无付费套餐或服务端返回空对象时归一为 `nil`） |
| `PlanOrderCreateInput` | 下单入参：`PlanCode` / `Billing` / `RequestId`（幂等键，可选） |
| `PlanOrderCreateResult` | 下单回执：`OrderNo` / `Amount`（元）/ `PayUrl`（收银台链接）/ `ExpiredAt`（毫秒）/ `RequestId`（实际用键回显） |
| `PlanOrder` | 订单条目：`OrderNo` / `OrderType` / `PlanCode` / `PlanName` / `Billing` / `Amount` / `Status` / `PayUrl`（仅 pending 有值）/ `PaidAt` / `CreateAt`（毫秒） |
| `PlanOrderRowsResult` | 分页回执：`Records`（createAt 倒序）/ `Count` / `Page` |
| `PlanBillingMonthly` / `PlanBillingYearly` / `PlanBillingBuyout` | 计费周期：`monthly` / `yearly` / `buyout` |
| `PlanOrderTypePurchase` / `PlanOrderTypeUpgrade` / `PlanOrderTypeRenew` | 订单类型：新购 / 升级 / 续费（由服务端按当前套餐自动判定） |
| `PlanOrderStatusPending` / `PlanOrderStatusPaid` / `PlanOrderStatusCancelled` / `PlanOrderStatusClosed` | 订单状态机：仅 `pending` 可取消；`closed` = 超期未支付由服务端关单 |
| `ErrPlanNotActivated` | 未激活闸门错误：根 `Client` 无 activation token，或状态既非放行态也非自然过期时五个方法本地直接返回（不发请求）；自然过期允许续费与换档新购 |

要点：

- **幂等键**：下单幂等键 = `requestId`（显式传入优先，缺省自动生成 `req_` 前缀键，请求体与
  `X-Request-Id` 头 / metadata `x-request-id` 双通道同值，服务端防呆校验两者一致；同一实例同一
  requestId 重复下单返回既有订单）；取消幂等键 = 订单号；catalog / query / rows 只读不带键。
- **金额语义**：线上一律 `float64` 元（服务端内部为万分，边界换算由服务端负责）。
- **错误归一**：信封为 `{code:0,msg:"ok",data:…}` / `{code:"业务码",msg,detail}`，统一经
  `apis/core.ParseEnvelope` 解析为 `*apis.Error`（如非 pending 取消返回 `INVALID_STATE`，他实例
  订单按 `NOT_FOUND` 模糊处理）；传输/网络错误原样返回。
- **入参校验**：`planCode` / `orderNo` 非空、`billing` 枚举、`page ≥ 1` 均在本地完成，不合法零请求。
- **契约出处**：`proto/licence/v1/runtime.proto` 的 `PlanRuntimeService` + 同目录
  `protocol-matrix.yaml` 套餐运行面五行（domain `license_plan`，create/cancel 为 write）。

### 7.7 远程指令（实例指令通道）

平台远程操作部署实例：实例经长轮询主动领取指令、执行后回执（穿透 NAT，平台不反向直连）。
`Start` 自动启动指令循环（与授权刷新循环并列，`Options.DisableCommands=true` 关闭），
正常集成无需直接调用下列方法——它们是指令循环的单轮原语，也可用于自实现调度。
机制、内置动作表与自定义 handler 示例见 README §5.1。

| 方法 | 签名 | 说明 |
|---|---|---|
| `PullCommands` | `func (this *Client) PullCommands(ctx context.Context, timeoutMs int32) ([]CommandTask, error)` | 一轮指令领取（长轮询）。`timeoutMs <= 0` 取 `Options.CommandPullTimeout`（默认 25s），超 30000 收敛到服务端硬上限；内含时钟校正与状态闸门（`ERROR`/非放行态 → error）；传输层未初始化返回错误 |
| `ReportCommand` | `func (this *Client) ReportCommand(ctx context.Context, commandNo, result, outputJSON string) error` | 指令执行回执（幂等：`commandNo` 终态先入先赢）。`result` 取 `CommandResultSuccess` / `CommandResultFailed`；best-effort——仅凭证失效（404）与服务端故障返回错误，失败不重试（平台重新下发由下一轮领取补偿） |

```go
// CommandTask - 平台下发的一条远程指令（json tag camelCase 与服务端逐字对齐）
type CommandTask struct {
    CommandNo  string `json:"commandNo"`  // 指令编号（幂等键，回执锚点）
    Action     string `json:"action"`     // 动作：内置 CommandAction* 或自定义
    ParamsJSON string `json:"paramsJson"` // 动作参数 JSON 原文（无参数为空串）
    IssuedAt   int64  `json:"issuedAt"`   // 平台下发时间（毫秒）
}

// CommandHandler - 自定义指令处理器（Options.CommandHandlers 注册；
// output 经 JSON 序列化为 output_json 上送；回执失败平台会重发，须幂等）
type CommandHandler func(ctx context.Context, task CommandTask) (output any, err error)
```

常量（根包门面同步导出）：

| 常量 | 值 | 说明 |
|---|---|---|
| `CommandActionRuntimeInfo` | `runtime_info` | 内置：实时运行信息（os/arch、Go 版本、hostname、uptime、授权状态/席位/到期、版本、配置同步水位） |
| `CommandActionLicenseRefresh` | `license_refresh` | 内置：立即一轮许可证校验（与后台 tick 同入口，不并发不死锁） |
| `CommandActionConfigRefresh` | `config_refresh` | 内置：立即增量同步平台配置 |
| `CommandActionUpdateCheck` | `update_check` | 内置：立即检查更新（只检查不升级，返回 `{update, …}` 清单摘要） |
| `CommandActionThemeSync` | `theme_sync` | 内置：立即主题同步（`Options.ThemeSyncHandler` 注入，未注入返回 skipped） |
| `CommandActionLicenseRevoke` | `license_revoke` | 内置：吊销并踢下线——回执发出后抹除本机凭证回到未激活态（后置抹除防回执签名材料丢失死循环） |
| `CommandActionUpdateApply` | `update_apply` | 宿主侧：立即执行更新（下载验签并应用，`CommandHandlers` 注册） |
| `CommandActionLogsCollect` | `logs_collect` | 宿主侧：采集运行日志随回执上送（载荷 `{lines}`） |
| `CommandActionMaintenanceMode` | `maintenance_mode` | 宿主侧：维护模式开关（载荷 `{enable}`） |
| `CommandActionCacheClear` | `cache_clear` | 宿主侧：清理本地缓存 |
| `CommandActionNoticePush` | `notice_push` | 宿主侧：站点公告推送（载荷 `{title,content}`） |
| `CommandActionRestart` | `restart` | 内置：优雅重启，转发 `Options.RestartHandler`（未注入回执 failed） |
| `CommandResultSuccess` / `CommandResultFailed` | `success` / `failed` | 回执结果枚举 |

要点：

- **分发顺序**：`Options.CommandHandlers` 优先（与内置同名时覆盖内置）→ 内置 handler →
  未知动作回执 `failed`（输出「未知指令」）；handler panic 被 recover 为 `failed`，不拖垮循环。
- **停摆口径**：与 `tick` 一致——无 activation token 或 `SEAT_LIMIT_EXCEEDED` / `SEAT_RELEASED`
  终态时不拉取；网络故障退避 1 分钟；`Stop` 中断长轮询立即退出。
- **双协议**：HTTP `POST /api/v1/commands/pull|report` ↔ gRPC `CommandRuntimeService.Pull|Report`，
  `activation-sign-v1` 签名族，协议矩阵 domain `instance_command`（`runtime.proto` +
  `protocol-matrix.yaml` 指令段两行）。

### 7.8 projectNo-only 自动授权（AutoStart）

官方平台接入方只需项目编号；`appVersion` 可选且最多一个。返回的客户端已经 `Start`，调用方不得重复 `New/Start`。

```go
func AutoStart(ctx context.Context, projectNo string, appVersion ...string) (AutoResult, error)
func AutoStartWithOptions(ctx context.Context, opts AutoOptions) (AutoResult, error)

type AutoResult struct {
    Client     *Client // 已启动；不再使用时 Close
    LicenseNo  string
    Salt       string
    InstanceNo string
    Provisioned bool  // 本次实际申领为 true；auto.json 恢复为 false
    Customer   *CustomerView // 客户账号视图；仅首次申领且平台侧许可证已绑定客户账号时非空，恢复路径为 nil
}

type AutoOptions struct {
    ProjectNo          string
    AppVersion         string
    ServerURL          string            // 缺省 DefaultServerURL
    BootstrapPublicKeys map[string]string // 缺省 DefaultBootstrapPublicKeys
    TenantId           int64
    ActivationCode     string            // 一次性激活码（可选；为空保持常规 sdk_auto 申领）
    StorageDir         string            // 默认 ./runtime/licence
    InstallSN          string
    InstanceNo         string
    DeviceName         string
    SiteDomain         string            // 站点域名（可选，供平台实例/许可证列表识别站点）
    Fingerprint        string
    Provider           FingerprintProvider
    Store              Store
    RefreshInterval    time.Duration
    HTTPTimeout        time.Duration
    Transport          Transport
    GRPC               GRPCOptions
    OnStatusChange     func(oldStatus, newStatus string)
    DisableConsumptionReport bool
    ConsumptionReportInterval time.Duration
    CommandPullTimeout time.Duration
    CommandHandlers    map[string]CommandHandler
    DisableCommands    bool
}
```

默认值：`DefaultServerURL = "https://apis.inis.cn"`；`DefaultBootstrapPublicKeys` 同时内置两个代际的官方公开根——`bootstrap-key-2026-01` = `cbc89be1e4fc10ed0411ac1fc4f26a6e24aec42a815fe8c09decfd405586ae6a`（原根，私钥已随生产事故丢失且无法恢复而作废，条目仅为存量旧部署保留）与 `bootstrap-key-2026-02` = `82774729dbda2abb0f8ef5d5f05200700c80d127562136a80d3ee849b325763a`（2026-02 灾难恢复换根后的官方根，此后新签发以它为准）。验 keyset 时按 keyset 载荷的 `keyVersion` 精确选根，两根并存属设计内行为：同一客户端可同时信任多个代际，旧部署不必改代码或改配置即可继续工作。

执行顺序：读取 `auto.json` → 无元数据才 `ProvisionByPlan` → 验证 keyset → 写非机密元数据 → 复用 `New + Start` → 从签名信封回填 `InstanceNo`。强制指纹项目自动用挑战盐计算与激活一致的指纹，并复用 installSN 重试一次。任何失败原样返回，不得包装成激活成功。

低层 `ProvisionByPlan(ctx, ProvisionOptions)` 仍可独立使用；`ProvisionOptions` 已无 `ProvisionToken`，新增 `Fingerprint/Provider/ActivationCode`，`ProvisionResult` 新增 `Keyset json.RawMessage` 与 `Customer *CustomerView`。直接使用低层入口时，调用方必须先 `VerifyKeyset`，不得把匿名公钥列表当作信任根。

**账号绑定与换机**：已激活实例先经 `Client.CustomerBindPrepare(ctx, redirectURI, state)` 预注册固定许可证、回跳地址和 state（HTTP `POST /api/v1/licenses/customer-bind-prepare`，gRPC `LicenseRuntimeService/CustomerBindPrepare`），门户只按 requestNo 确认，禁止开放重定向。随后经 `Client.CustomerBind(ctx, ticket)` 消费一次性票据，把预注册许可证绑定到客户账号（activation-sign-v1 签名，HTTP `POST /api/v1/licenses/customer-bind`，gRPC `LicenseRuntimeService/CustomerBind`）。绑定只建立归属，不改变席位或套餐；未激活直接报错且不发请求，业务拒绝以 `*ProvisionError`（如 `BIND_INVALID`）返回。

换机/重装不使用迁移码：客户先在门户解绑旧席位，再用 `ActivationCode` 让新实例入座。SDK 已删除 `MigrationCode` 入口，旧迁移请求只返回 `MIGRATION_REMOVED`，不会落入普通免费申领。申领响应在许可证已绑定客户账号时附带 `result.Customer`（`*licence.CustomerView{MaskAccount, BoundAt}`），未绑定为 `nil`；该视图只是展示用脱敏信息，不参与授权判定。

### 7.9 激活码入座与换证（ActivateByCode）

客户在 licen-hub 门户对已购套餐的许可证生成一次性激活码（默认 15 分钟有效），实例凭码入座该证的一个席位，套餐随签名信封下发。全新未激活实例经 `AutoStartWithOptions` 的 `ActivationCode` 首次申领即入座（匿名 provision 分支，不签发新证、不消耗 sdk_auto 配额）；已激活实例经 `Client.ActivateByCode` 换证入座。目标证生而归属客户账号，入座即完成归属；既有未归属证也可通过 `CustomerBind` 独立绑定账号，两条链路互不替代。

| 方法 | 签名 | 说明 |
|---|---|---|
| `ActivateByCode` | `func (this *Client) ActivateByCode(ctx context.Context, code string, confirmReplace bool) (AutoResult, error)` | 消费激活码换证。必须已激活（无 activation token 直接报错且不发请求）；走 activation-sign-v1 请求签名（凭证族与 activate 同级，`POST /api/v1/licenses/provision` 激活码分支，gRPC `LicenseRuntimeService/ProvisionByPlan`）；成功返回已 Start 的新 Client（同证幂等返回当前 Client），业务拒绝返回 `*ProvisionError`（如 `ACTIVATION_INVALID`），付费证冲突返回 `*ActivationConflictError` |

```go
// ActivationConflictError - 付费证换证冲突（平台未消费激活码）
type ActivationConflictError struct {
    Message     string                 // 平台提示
    CurrentPlan ActivationConflictPlan // 当前许可证套餐
    TargetPlan  ActivationConflictPlan // 激活码目标许可证套餐
    SeatUsed    int                    // 目标证已用席位
    SeatLimit   int                    // 目标证席位上限
}
```

```go
func activateByCode(ctx context.Context, client *licence.Client, code string) error {
	result, err := client.ActivateByCode(ctx, code, false)
	var conflict *licence.ActivationConflictError
	if errors.As(err, &conflict) {
		// 展示 conflict.CurrentPlan / conflict.TargetPlan 与席位占用，用户确认后重发
		result, err = client.ActivateByCode(ctx, code, true)
	}
	if err != nil {
		var rejected *licence.ProvisionError
		if errors.As(err, &rejected) && rejected.Status == "ACTIVATION_INVALID" {
			// 激活码无效或已过期（不区分码不存在/账号/许可证，防枚举）：提示重新生成，勿重试同一码
		}
		return err
	}
	defer func() {
		// 换证返回新 Client 需要 Close；同证幂等时 result.Client 就是当前 client，
		// 重复 Close 会关掉运行中的客户端——按指针区分
		if result.Client != client {
			result.Client.Close()
		}
	}()
	return nil
}
```

要点：

- **三种情形**：全新实例匿名入座（`AutoOptions.ActivationCode`）；当前证≠目标证 → 换证（目标证 keyset 验证 → `auto.json` 先落目标证 → 新 Client 激活占席，平台同事务释放旧证席位）；当前证=目标证 → 幂等（平台不重复占席，SDK 短路为 `Reactivate` 刷新信封）。
- **指纹挑战**：首次缺指纹时平台返回 `FINGERPRINT_REQUIRED + salt` 且不消费激活码；`AutoStartWithOptions` 与 `ActivateByCode` 都计算与 activate 一致的指纹并用同一安装标识重试一次，第二次仍挑战才按错误返回。
- **冲突保护**：当前证已持付费套餐且 `confirmReplace=false` 时平台返回 `ACTIVATION_CONFLICT` + 对比载荷且不消费激活码；确认后 `confirmReplace=true` 重发才执行换证。
- **错误归一**：业务拒绝以 `*ProvisionError{Status, Message}` 原样透出；传输层 404 归一为「许可证或实例信息无效」（模糊语义，不泄露存在性），其余非 200 返回「激活码请求失败（HTTP …）」。
- **双协议**：HTTP 与 gRPC 同形同语义，协议矩阵见 `proto/licence/v1/protocol-matrix.yaml` 的 `Client.ActivateByCode` 行（domain `license`、action `write`、风险 `critical`、非幂等、附加响应字段 `keyset,customer,conflict`）。

### 7.10 建议反馈（`lic.Suggestion`）

项目建议收集体系（Suggestion Hub）运行面 13 条方法，挂在 `Client.Suggestion *SuggestionService`
（`New` 时构造）。契约：`proto/suggestion/v1/suggestion.proto`（package `licenhub.suggestion.v1`），
映射矩阵 `proto/suggestion/v1/protocol-matrix.yaml`；服务端实现见 licen-hub
`docs/plan/07-项目建议收集体系设计方案.md` §6。

| 方法 | 说明 | 幂等 |
|---|---|---|
| `ListGroups(ctx, SuggestionListInput)` | 项目分组全量（status=on，sort 升序） | 只读 |
| `Create(ctx, SuggestionCreateInput)` | 提建议；返回 `{suggestionNo,status}` | x-request-id（缺省自动生成） |
| `Update(ctx, SuggestionUpdateInput)` | 作者编辑（窗口内且无官方动作；`ImageFileNos` 非 nil 全量重绑） | 目标状态幂等 |
| `Withdraw(ctx, suggestionNo, authorKey)` | 作者撤回（软删；重复撤回成功） | 重复成功 |
| `List(ctx, SuggestionListInput)` | 建议分页（sort=hot 默认排除终态） | 只读 |
| `Get(ctx, suggestionNo, authorKey)` | 详情（浏览 6h 去重；含 `todo` 摘要与处置时间线） | 浏览去重 |
| `ListComments(ctx, suggestionNo, page, limit, repliesOf)` | 评论分页（顶层 + 内嵌前 3 回复） | 只读 |
| `CreateComment(ctx, SuggestionCommentInput)` | 评论/回复（服务端两层归位） | x-request-id |
| `DeleteComment(ctx, commentNo, authorKey)` | 删除本人评论（软删保楼层） | 重复成功 |
| `Vote(ctx, SuggestionVoteInput)` | 投票/改票/取消（`Value`：1/-1/0） | 目标状态幂等 |
| `MyList(ctx, SuggestionMyListInput)` | 我的建议（含本人隐藏条目） | 只读 |
| `Roadmap(ctx, SuggestionRoadmapInput)` | 公开路线图四段（todos/adopted/done/shipped） | 只读 |
| `UploadImage(ctx, SuggestionUploadInput)` | 附件上传（图片 ≤2MB、视频 ≤20MB；HTTP multipart / gRPC client-streaming） | x-request-id |
| `FetchImage(ctx, fileNo, authorKey)` | 附件签名取图（返回字节 + MIME；**HTTP-only 例外**，gRPC 客户端同样经 HTTP 拉取） | 只读 |

要点：

- **终端身份**：`authorKey`（≤64，接入方上送不透明标识，如 `HMAC-SHA256(用户ID, 实例盐)`）与
  `nickname` 必填；平台按 `(instance_id, author_key)` 建权（投票去重、编辑/撤回权、我的建议过滤、限流），
  日志只记前 8 位。服务端不解析该值，不落任何终端账号信息。
- **幂等**：`Create`/`CreateComment`/`UploadImage` 由本层缺省生成 `x-request-id`（经
  `apis/core.ResolveRequestID` 管线，响应回显），服务端按 `(instance_id, request_id)` 24h 回执去重，
  同键跨协议重放返回首次结果。
- **未激活闸门**：根 Client 未激活或授权状态非放行时直接返回 `ErrSuggestionNotActivated`（不触网）。
- **错误归一**：与星链/API 商城共用同一信封与业务码集合（`apis/core.ParseEnvelope`），
  业务码含 `GROUP_INVALID / TODO_INVALID / CONTENT_INVALID / EDIT_EXPIRED / STATUS_LOCKED /
  BLACKLISTED / RATE_LIMITED`；认证失败与项目未开启建议统一模糊 `NOT_FOUND`。
- **上传签名口径**：HTTP 为整个 multipart 原文参与 `HTTPContent`；gRPC 为**首帧 meta**
  （`SgtUploadImageRequest` 仅含 meta）确定性序列化参与 `GRPCContent`，后续数据帧不进签名
  （TLS 传输保护 + 归属校验兜底）。
- **双协议**：HTTP 保持兼容默认，gRPC 需显式 `TransportGRPC`；不做跨协议自动回退。
- **取图例外**：`FetchImage` 为文件传输例外（同主题包下载），仅 HTTP——`GET /api/v1/suggestions/image`
  鉴权后回二进制流，不经 protobuf 包装；本地存储驱动下发的 `url` 是该代理的相对路径，接入方需自行
  拼接 `ServerURL` 前缀或经自身服务端代理展示（云驱动则为预签名绝对 URL，可直接用）。

### 7.11 区块内容互联（`lic.Star` / StarContentService）

同一 licen-hub 项目内的实例通过网关互换公开帖子与公开动态。`StarContentItem` 同时承载卡片、正文与首屏评论快照，`meta/content/commentsPreview` 使用 `json.RawMessage`，媒体仅传源站 CDN URL。

| 方法 | 说明 | 幂等 |
|---|---|---|
| `PushContents(ctx, StarPushContentsInput)` | 按实例 + 内容类型整批替换全量候选；空批清空该类型 | 快照幂等 |
| `PullGlobalContents(ctx, StarPullGlobalContentsInput)` | 旧链路兼容：按类型、分类、语言与帖子配比拉取全网候选，返回 `nextPullAt`；新全量对账请用 `PullRouteSnapshot` | 只读 |
| `PullRouteSnapshot(ctx, StarPullRouteSnapshotInput)` | 分页拉取路由表自描述快照：`pageToken`/`pageSize`/`knownDigest` → `projectNo`/`snapshotDigest`/`total`/`itemCount`/`truncated`/`unchanged`/`items`/`nextPageToken`/`pulledAt`；`knownDigest` 命中返回 `unchanged=true` 且 `items=[]`；分页期间快照变化返回 `CONFLICT` | 只读 |
| `FetchContent(ctx, StarFetchContentInput)` | 按来源实例 + 类型 + 内容 ID 读取正文与首屏评论 | 只读 |
| `ReportContentStats(ctx, StarReportContentStatsInput)` | 上报活跃用户聚合数、曝光、原文点击、详情、隐藏与举报的小时聚合值 | 同小时整行覆盖 |
| `SubmitContentReport(ctx, StarSubmitContentReportInput)` | 提交帖子/动态内容级举报并返回网关 `reportNo` | 按 `requestId` 幂等 |
| `PullContentReports(ctx)` | 拉取当前实例作为举报方或源方的举报、证据与仲裁结果 | 只读 |

内容类型固定为 `StarContentTypeNote` / `StarContentTypeMoment`。实例编号缺省取 `Options.InstanceNo`；正文快照不包含用户行为数据、IP 或轨迹。七个方法均支持 HTTP 与 gRPC，协议矩阵见 `proto/star/v1/protocol-matrix.yaml`。`StarReportOutcomeInput.ContentType` 用于动态仲裁，空值按 `note` 兼容既有调用。

**路由快照（`PullRouteSnapshot`）**：`StarContentService/PullRouteSnapshot`，`POST /api/v1/star/contents/route-snapshot`。

```go
type StarPullRouteSnapshotInput struct {
    PageToken   string `json:"pageToken"`   // 空 = 第一页；后续传上一页的 nextPageToken
    PageSize    int    `json:"pageSize"`    // 0 = 网关默认（500）；服务端可按字节预算缩小
    KnownDigest string `json:"knownDigest"` // 可选：本地已提交的 snapshotDigest；命中返回 unchanged=true
}
type StarPullRouteSnapshotResult struct {
    ProjectNo      string            `json:"projectNo"`
    SnapshotDigest string            `json:"snapshotDigest"` // 整个快照（跨页）的 sha256 hex
    Total          int64             `json:"total"`          // 候选总数（配额前）
    ItemCount      int32             `json:"itemCount"`      // 本快照条数（配额后；= 各页 items 之和）
    Truncated      bool              `json:"truncated"`      // total > itemCount
    Unchanged      bool              `json:"unchanged"`      // knownDigest 命中
    Items          []StarContentItem `json:"items"`          // 仅卡片；Content/CommentsPreview/Embedding 为空；恒非 nil
    NextPageToken  string            `json:"nextPageToken"`  // 空 = 最后一页
    PulledAt       int64             `json:"pulledAt"`       // 网关生成快照的毫秒时间
}
```

调用方沿 `nextPageToken` 循环拉取全部页：每页校验 `projectNo` 与 `snapshotDigest` 一致，收齐后用全部 `items` 复算摘要；`unchanged=true` 时只刷新时间、不替换路由内容。分页期间快照变化时网关返回 `CONFLICT`，SDK 原样返回 `*apis.Error`，调用方应从第一页重新拉取（建议最多重试 2 次）。`snapshotDigest` 只做完整性/一致性校验，不是签名；响应真实性以 TLS + 网关可信为边界。

---

## 8. 在线更新模块

### 8.1 数据结构

```go
// 更新检查结果
type UpdateInfo struct {
    Status    string    // 授权状态（仅放行状态会附带可用清单）
    Available bool      // 是否存在可升级版本
    Manifest  *Manifest // 已验签的更新清单（Available 为 true 时非空）
}

// 升级结果上报（RecordNo 为空创建记录，非空推进已有记录状态）
type UpgradeReport struct {
    RecordNo      string // 记录编号（推进时填）
    FromVersion   string // 源版本
    TargetVersion string // 目标版本
    ArtifactNo    string // 发布物编号
    Status        string // 状态（Upgrade* 常量）
    Message       string // 说明
}
```

### 8.2 清单与发布物结构

| 类型 | 说明 |
|---|---|
| `ManifestArtifact` | 更新清单中的发布物项：`ArtifactNo` / `FileName` / `Url` / `Size` / `OsArch` / `Sha256` / `Signature` / `KeyVersion` |
| `ManifestPayload` | 更新清单签名载荷（与平台 `app/common/sign/manifest.go` 字节级镜像，字段顺序即签名内容，只许追加） |
| `Manifest` | 更新清单信封（release-key 签名，与许可证信封同构） |
| `ArtifactPayload` | 发布物签名载荷（`ArtifactNo` / `Version` / `Sha256`） |
| `MarshalManifestPayload` | `func MarshalManifestPayload(payload ManifestPayload) ([]byte, error)` 序列化清单载荷为待签名字节 |
| `ParseManifest` | `func ParseManifest(data []byte) (manifest Manifest, rawPayload []byte, err error)` 解析清单 JSON + 返回载荷原文 |

### 8.3 接口方法（挂在 `*Client` 上）

| 方法 | 签名 | 说明 |
|---|---|---|
| `CheckUpdate` | `func (this *Client) CheckUpdate(ctx context.Context, osArch string) (UpdateInfo, error)` | 在线更新检查：上报当前版本与架构（如 `"linux/amd64"`，空串 = 不区分），服务端判定授权状态、升级权（`upgradeUntil`）与灰度规则后返回 release-key 签名的清单；本方法完成清单验签与发布物签名复核；实例许可证非放行态（含 `SEAT_RELEASED`）时 fail-closed 返回错误，不回写本地授权状态 |
| `VerifyManifest` | `func (this *Client) VerifyManifest(raw json.RawMessage) (*Manifest, error)` | 验签更新清单原文（在线响应与离线更新包 `manifest.json` 共用） |
| `DownloadArtifact` | `func (this *Client) DownloadArtifact(ctx context.Context, manifest *Manifest, artifact ManifestArtifact, destPath string) error` | 下载发布物并校验（签名复核 + 大小 + SHA-256，全部通过才落盘；先写临时文件，校验通过后原子重命名，大文件下载 30 分钟长超时） |
| `ReportUpgrade` | `func (this *Client) ReportUpgrade(ctx context.Context, report UpgradeReport) (string, error)` | 上报升级结果（创建或推进升级记录），返回升级记录编号 |
| `ReportUpgradeLog` | `func (this *Client) ReportUpgradeLog(ctx context.Context, recordNo string, lines []string) error` | 追加升级过程日志（按行，单行最长 512，单次最多 100 行） |

```go
info, err := client.CheckUpdate(ctx, "linux/amd64")
if err == nil && info.Available {
    manifest := info.Manifest
    err = client.DownloadArtifact(ctx, manifest, manifest.Payload.Artifacts[0], "/tmp/app-2.4.0.tar.gz")
}

// 离线更新包验签
raw, _ := os.ReadFile("manifest.json")
manifest, err := client.VerifyManifest(raw)
```

> 升级执行编排（预检/备份/停服/迁移/回滚）由你的更新代理负责，SDK 只提供检查、下载、验签与上报。

---

## 9. SaaS 多租户接口

### 9.1 数据结构

```go
// 租户运行状态（sync 下发项；放行租户携带已验签信封）
type TenantInfo struct {
    TenantCode string          // 租户编码
    Status     string          // 租户状态（VALID/EXPIRING/GRACE/...，无实例专属状态）
    Envelope   *TenantEnvelope // 已验签的租户授权信封（非放行租户为 nil）
}

// 项目菜单清单（sync 随响应下发）
type TenantManifest struct {
    Version int             // 清单版本
    Menus   json.RawMessage // 菜单树原文（结构由 SaaS 项目自行解释）
}

// 单租户实时校验的可选判定输入
type TenantValidateOptions struct {
    Version string           // 当前版本（上送则按租户载荷 versionRange 判定）
    Feature string           // 待校验功能编码
    Usage   map[string]int64 // 用量上报（服务端按小时水位落库去重，重试安全）
}
```

`TenantPayload` / `TenantEnvelope`：租户授权载荷与信封（与平台 `app/common/sign/tenant.go` 字节级镜像，字段顺序即签名内容，只许追加）。租户不做指纹绑定，签名密钥复用 license-key，验签使用 `Options.PublicKeys`。

```go
func ParseTenantEnvelope(data []byte) (envelope TenantEnvelope, rawPayload []byte, err error)
```

### 9.2 接口方法（挂在 `*Client` 上）

| 方法 | 签名 | 说明 |
|---|---|---|
| `TenantSync` | `func (this *Client) TenantSync(ctx context.Context, sinceTime int64) (int64, *TenantManifests, error)` | 租户授权全量/增量同步（每小时 + 启动时调用）。`sinceTime` 为增量水位线（毫秒，0 = 全量），返回本次同步时间与 `platform`、`tenant` 双轨项目菜单清单（某一轨未发布时对应字段为 nil）。放行租户的信封验签后写入本地缓存；平台不可达时返回错误，本地缓存继续可用 |
| `TenantSearch` | `func (this *Client) TenantSearch(ctx context.Context, prefix string) ([]TenantSearchItem, error)` | 按至少 3 位租户编码前缀搜索当前许可证项目下可登录租户，最多返回 20 条；HTTP 与 gRPC 均使用实例激活签名，不提供匿名跨项目枚举 |
| `TenantValidate` | `func (this *Client) TenantValidate(ctx context.Context, tenantCode string, options TenantValidateOptions) (string, error)` | 单租户实时校验（租户用户登录/访问受控功能时调用）。放行返回状态码并把信封写入本地缓存；非放行只返回状态码 |
| `TenantCurrent` | `func (this *Client) TenantCurrent(ctx context.Context, tenantCode string) (*TenantEnvelope, error)` | 取租户当前生效信封（不更新缓存水位，仅按需拉取） |
| `TenantStatus` | `func (this *Client) TenantStatus(tenantCode string) string` | 租户本地状态：有缓存信封时按信封做时间维度本地判定，无信封时返回缓存的服务端判定（平台不可达时的降级判定依据；无缓存返回空串） |
| `TenantFeature` | `func (this *Client) TenantFeature(tenantCode string, code string) bool` | 租户功能权益本地判定：缓存信封放行且 `features[code]` 为 true |

```go
// 启动时 + 每小时同步一次（增量水位线）
syncTime, manifests, err := client.TenantSync(ctx, 0) // 之后传上次返回的 syncTime
tenants, _ := client.TenantSearch(ctx, "mes")          // 登录页远程下拉
envelope, _ := client.TenantCurrent(ctx, "tenant-a")
// manifests 整体或其中未发布的轨都可能为 nil（服务端省略 manifests 键 / 该轨未发布），取值前必须判空
var tenantMenus []licence.ManifestMenu
if manifests != nil && manifests.Tenant != nil {
	tenantMenus, _ = licence.FilterManifestMenus(manifests.Tenant, envelope.Payload.MenuCodes)
}

// 租户用户登录/访问受控功能时实时校验
status, err := client.TenantValidate(ctx, "tenant-a", licence.TenantValidateOptions{
    Feature: "report.advanced",
    Usage:   map[string]int64{"max_users": 12},
})

// 平台不可达时的本地降级判定
status = client.TenantStatus("tenant-a")
ok := client.TenantFeature("tenant-a", "report.advanced")
```

> 前置闸门：实例许可证非放行态时 `TenantSync` 直接返回错误（fail-closed 总闸）；`TenantValidate` 不设总闸，把校验状态码原样返回（放行态附带缓存信封）。fail-open / fail-closed 的租户级策略由服务商按 `TenantStatus` 自行决策。

### 9.3 回调通知（事件订阅 · 事件推送）

回调接收端位于 `callback` 子包（`import "github.com/inis-io/aide/licence/callback"`；本节符号均属该包）。`NewCallbackHandler(CallbackOptions)` 返回标准 `http.Handler`，可挂载到标准库、Gin 或其他 HTTP 框架。`PublicKeys` 与运行面 `Options.PublicKeys` 使用同一组 license-key 信任链。

```go
type CallbackOptions struct {
    PublicKeys map[string]string
    TimeWindow time.Duration // 默认 ±5 分钟
    DedupTTL   time.Duration // 默认 10 分钟
    MaxBody    int64         // 默认 1MB
}

func NewCallbackHandler(options CallbackOptions) *CallbackHandler
func (this *CallbackHandler) OnEvent(event string, fn CallbackFunc) *CallbackHandler
func (this *CallbackHandler) OnAny(fn CallbackFunc) *CallbackHandler
func ParseCallbackEnvelope(data []byte) (CallbackEnvelope, []byte, error)
```

分发顺序为精确事件 → 逐级前缀通配（例如 `saas.plan.*` 、`saas.*`）→ `OnAny` → 自动 `ignored`。应答词是 `AckSuccess` / `AckOk` / `AckIgnored` / `AckRetry` / `AckRejected`；回调返回 error 等价于 `AckRetry`，panic 由 SDK 恢复为 HTTP 500。`deliveryNo` 是业务幂等键，相同 nonce 的原请求重放会被 HTTP 401 拒绝。

**类型参考**（`callback/callback.go`，信封与平台签发端字节级镜像，字段顺序即签名内容，只许追加）：

| 类型 | 说明 |
|---|---|
| `CallbackPayload` | 回调事件载荷：`EventNo` / `DeliveryNo` / `Event` / `ProjectId` / `InstanceId` / `OccurredAt` / `Nonce` / `KeyVersion` / `Data`（`json.RawMessage`） |
| `CallbackEnvelope` | 回调签名信封（与许可证信封同构：`Version` / `Algorithm` / `Payload` / `Signature`） |
| `Ack` | 应答词类型（`type Ack string`），合法值：`AckSuccess` / `AckOk` / `AckIgnored` / `AckRetry` / `AckRejected` |
| `CallbackFunc` | `func(ctx context.Context, event *CallbackEvent) (Ack, error)` 业务回调；返回 error 等价于 `AckRetry` |
| `CallbackEvent` | 分发给业务回调的事件对象：`Payload`（完整回调载荷）、`Data`（载荷 `Data` 的只读视图） |
| `CallbackEvent.MustData` | `func (this *CallbackEvent) MustData(v any)` 将事件 `Data` 解码到 `v`，失败时 panic |

已知事件名常量见 §2.4（`EventSaasPlanUpdated`、`EventPlatformConfigUpdated` 等，均可直接传入 `OnEvent`）；按事件族订阅可用前缀通配（如 `saas.plan.*`、`platform.config.*`、`saas.*`）一次捕获该族全部动作。

平台登记位置：「项目管理 → 部署实例 → 回调地址（`notify_url`）」。

### 9.4 平台配置同步

| 方法 | 签名 | 说明 |
|---|---|---|
| `PlatformConfigSync` | `func (this *Client) PlatformConfigSync(ctx context.Context) (*PlatformConfigEnvelope, error)` | 使用持久化水位增量拉取，验签后按服务端下发全量条目覆盖本地快照并持久化 |
| `PlatformConfig` | `func (this *Client) PlatformConfig(key string) (PlatformConfigItem, bool)` | 返回本地平台配置条目副本 |
| `PlatformConfigMust` | `func (this *Client) PlatformConfigMust(key string) PlatformConfigItem` | 配置不存在时 panic |

**数据结构**（与平台 `app/common/sign/platform-config.go` 字节级镜像，字段顺序即签名内容，只许追加）：

| 类型 | 说明 |
|---|---|
| `PlatformConfigItem` | 平台配置下发条目（服务端已完成维度匹配，`Value` 为最终值）：`Key` / `Label` / `Type` / `Value` / `DefaultValue` / `Options`（`json.RawMessage`）/ `Rules`（`json.RawMessage`）/ `Placeholder` / `Remark` / `Sensitive`（bool）/ `Version` |
| `PlatformConfigGroup` | 平台配置分组（树形，扁平输出 + `Children` 嵌套）：`Id` / `Pid` / `Name` / `Label` / `Icon` / `Sort` / `Children` |
| `PlatformConfigPayload` | 同步载荷：`ProjectId` / `SyncVersion` / `Groups` / `Configs` / `IssuedAt` / `KeyVersion` / `Nonce` |
| `PlatformConfigEnvelope` | 签名信封（与许可证信封同构） |
| `ParsePlatformConfigEnvelope` | `func ParsePlatformConfigEnvelope(data []byte) (PlatformConfigEnvelope, []byte, error)` 解析并返回 payload 原文 |

`PlatformConfigPayload` / `PlatformConfigEnvelope` 与平台字节级镜像，验签必须使用 `ParsePlatformConfigEnvelope` 返回的 payload 原文。回调事件 `platform.config.updated`（值变更）、`platform.config.definition.changed`（定义变更）只是失效信号，客户端收到后应调用 `PlatformConfigSync` 拉取全量收敛，并以周期性同步兜底。

### 9.5 配置回推（客户端 → 平台）

与平台配置下发方向相反、权威源相反：把项目级/租户级**完整配置快照**主动推送回平台（`POST /api/v1/pushback/configs`，gRPC `ConfigPushbackRuntimeService/Push`），平台 diff 落库（新增/更新/删除/不变）并写只追加审计，管理端只读查看。快照语义天然幂等；批次级幂等号 `client_push_id` 缺省由 SDK 自动生成（UUIDv4），经 `PushbackResult.ClientPushID` 返回，也可显式传入自定值。请求整体走 `activation-sign-v1` 签名链路；写失败不自动跨协议回退/重试。

| 方法 | 签名 | 说明 |
|---|---|---|
| `PushConfig` | `func (this *Client) PushConfig(ctx context.Context, items map[string]string, clientPushID ...string) (*PushbackResult, error)` | 回推项目级配置全量快照（`tenant_id=0`）；空快照 = 清空该作用域库存键 |
| `PushTenantConfig` | `func (this *Client) PushTenantConfig(ctx context.Context, tenantID uint64, items map[string]string, clientPushID ...string) (*PushbackResult, error)` | 回推指定租户的配置全量快照（`tenantID > 0`，平台校验租户确属此项目，不匹配按模糊 NotFound 处理） |

| 类型 | 说明 |
|---|---|
| `PushbackResult` | 批次结果：`BatchID` / `Created` / `Updated` / `Deleted` / `Unchanged` / `PushedAt` / `ClientPushID` |

**配置定义反推（仅项目级）**：把「分组树 + 配置项定义」（label/type/groupPath/options/rules/placeholder/remark/defaultValue/sensitive/sort）的客户端权威全量快照推送回平台（`POST /api/v1/pushback/config-definitions`，gRPC `ConfigPushbackRuntimeService/PushDefinitions`），平台对分组与配置项**分别 diff 计数**落库并写只追加审计。需项目开启「定义反推模式」，未开启返回 403（平台文案「项目未开启定义反推模式」原样透传）；定义校验失败返回 400 + errors 明细数组（`[{"where":"configs[3].key","message":"..."}]`）。定义反推不触碰任何配置值（value 列），与值回推正交；幂等语义同值回推（快照幂等 + `client_push_id` 批次去重）。

| 方法 | 签名 | 说明 |
|---|---|---|
| `PushConfigDefinitions` | `func (this *Client) PushConfigDefinitions(ctx context.Context, defs config.ConfigDefinitions, clientPushID ...string) (*PushbackDefinitionsResult, error)` | 回推项目级配置定义全量快照（HTTP body 固定 `tenant_id:0`）；空快照 = 清空该项目非 platform_owned 定义。400 返回 `*PushbackDefinitionsError`（`errors.As` 取结构化明细，CLI 直接打印 err 即可读全） |

| 类型 | 说明 |
|---|---|
| `config.ConfigDefinitions` | 定义快照：`Groups []ConfigDefinitionGroup` / `Configs []ConfigDefinitionItem`（config 子包） |
| `config.ConfigDefinitionGroup` | 分组定义：`Name`（单段，正则同配置键）/ `Label` / `LabelEn` / `Icon` / `Sort` / `Parent`（父分组 name 路径，空 = 顶级；parent 链须在快照内闭合并无环） |
| `config.ConfigDefinitionItem` | 配置项定义：`Key`（`^[a-z0-9][a-z0-9._-]{0,127}$`，快照内唯一）/ `Label`（非空 ≤100 字符）/ `Type` / `GroupPath`（空 = 未分组）/ `Options`（`json.RawMessage` 选项数组原文，`[{"value":...,"label":...}]`，select 必填且 value 唯一）/ `Rules`（`json.RawMessage` RuleSet 原文）/ `Placeholder` / `Remark` / `DefaultValue`（非空时须过自身 type + rules 校验，select 须 ∈ options）/ `Sensitive` / `Sort` |
| `PushbackDefinitionsResult` | 批次结果（根包）：`BatchID` / `Groups` / `Configs`（`config.PushbackDiffStats` 分别计数）/ `PushedAt` / `ClientPushID` |
| `config.PushbackDiffStats` | diff 计数：`Created` / `Updated` / `Deleted` / `Unchanged` |
| `PushbackDefinitionsError` | 400 校验失败（根包）：`Message`（平台汇总文案）+ `Errors []config.ConfigValidationError`（逐条明细） |

**配置校验引擎**（`config` 子包，全系统唯一实现——SDK 本地预校验与 licen-hub backend 复用同一份，禁止另起规则引擎；`Client.ValidateConfig*` 为 `runtime` 包薄壳）：

| 符号 | 签名 | 说明 |
|---|---|---|
| `config.ConfigRuleSet` | — | 规则集：`Required`（bool）/ `Regex`（RE2）/ `Min` / `Max`（`*float64`，仅 int/float 等数值类型生效，指针区分「未设置」与 0）/ `MinLen` / `MaxLen`（`*int`，仅字符串语义类型生效，按 rune 计）/ `Enum []string`（select 以 options 为准，不必重复声明） |
| `config.ParseConfigRuleSet` | `func config.ParseConfigRuleSet(raw json.RawMessage) (*config.ConfigRuleSet, error)` | 解析 rules 原文；空/nil/null/`{}`/全零值 → nil；严格模式（`DisallowUnknownFields`），未知字段/类型错误/非对象一律报错 |
| `config.ValidateConfigDefinition` | `func config.ValidateConfigDefinition(item config.ConfigDefinitionItem, groupPaths map[string]struct{}, allowedTypes map[string]struct{}) error` | 单条定义结构校验，返回 `*ConfigValidationError`（Where 为字段名）；`allowedTypes` 传 nil/空 = 不限制（SDK 默认），Hub 侧由 backend 注入控件白名单 |
| `config.ValidateConfigValue` | `func config.ValidateConfigValue(typ string, options json.RawMessage, rules *config.ConfigRuleSet, value string) error` | 单值校验：type 可解析（int/integer、float/double/number、bool/boolean/switch、select，其余按字符串语义兜底）+ RuleSet；select 以 options 为枚举；空值（去除首尾空白）仅受 required 约束 |
| `config.ConfigValidationError` | — | 失败明细：`Where` / `Message`，实现 `error` 接口（`where：message`） |
| `Client.ValidateConfig` | `func (this *Client) ValidateConfig(items map[string]string) []config.ConfigValidationError` | 基于本地平台配置快照（PlatformConfigSync 缓存）的值预校验，供值回推前 fail-fast：**sensitive 定义跳过**（回推的是脱敏值）、无定义放行（前向兼容）；快照为空（未同步）返回 nil，以平台校验为准 |
| `Client.ValidateConfigDefinitions` | `func (this *Client) ValidateConfigDefinitions(defs config.ConfigDefinitions) []config.ConfigValidationError` | 定义快照本地预校验（CI 拦错）：分组 name 正则、name 路径唯一（含大小写冲突）、parent 闭包与无环、配置项 key 快照内唯一 + 逐条结构校验；失败定位与平台 errors 同构（`configs[i].field` / `groups[i].field`） |

### 9.6 运行面事件订阅（EventSubscriber）

**项目级事件订阅**：拉取平台 `callback_events` 增量（HTTP 长轮询 + gRPC 服务端流双传输），把每条订阅信封喂给与 `CallbackHandler` 完全相同的验签 / 防重放 / 分发管线。订阅器位于 `callback` 子包，经 `callback.NewEventSubscriber(client, CallbackOptions)` 创建（`*licence.Client` 天然满足 `EventPuller` 窄接口；puller 实现 `PublicKeys()` 时验签公钥强制与客户端同源）。与 webhook 不同，**无需为实例登记 `notify_url`**；事件由平台现场重签为标准 `CallbackEnvelope` 下发（`occurredAt` 重新盖戳落在 ±5 分钟窗口、`nonce` 每次新鲜、`deliveryNo` 稳定为 `SUB-{eventNo}`），客户端以 `eventId` 单调推进水位。

```go
// 以下符号均位于 callback 子包（import "github.com/inis-io/aide/licence/callback"）
func NewEventSubscriber(puller EventPuller, options CallbackOptions) *EventSubscriber
func (this *EventSubscriber) OnEvent(event string, fn CallbackFunc) *EventSubscriber
func (this *EventSubscriber) OnAny(fn CallbackFunc) *EventSubscriber
func (this *EventSubscriber) Poll(ctx context.Context) (int, error)
func (this *EventSubscriber) Run(ctx context.Context) error
func (this *EventSubscriber) Watermark() int64
func (this *EventSubscriber) SetWatermark(id int64)
```

**使用示例**（前台循环用 `Run`，或按需手动 `Poll` 单轮）：

```go
sub := callback.NewEventSubscriber(client, callback.CallbackOptions{}). // 验签公钥强制复用 client.PublicKeys，可覆盖 TimeWindow/DedupTTL
    OnEvent("saas.*", func(ctx context.Context, event *callback.CallbackEvent) (callback.Ack, error) {
        var data struct {
            TenantNo   string `json:"tenantNo"`
            PlanCode   string `json:"planCode"`
            Environment string `json:"environment"`
        }
        _ = event.MustData(&data)          // data 只带摘要
        _, _, _ = client.TenantSync(ctx, 0) // 推送即失效信号：收到后拉完整租户信封
        return callback.AckSuccess, nil
    }).
    OnEvent(callback.EventPlatformConfigUpdated, func(ctx context.Context, event *callback.CallbackEvent) (callback.Ack, error) {
        _, _ = client.PlatformConfigSync(ctx)
        return callback.AckSuccess, nil
    })

sub.SetWatermark(lastEventId) // 可选：跳过已消费的历史事件（需在首轮 Poll 前设置）
n, err := sub.Poll(ctx)       // 一轮长轮询/流式拉取并分发，返回已分发条数
_ = sub.Run(ctx)              // 或后台循环直到 ctx 取消
```

**语义**：

| 项目 | 说明 |
|---|---|
| 水位 | `Poll` 按 `eventId` 升序消费；`success/ok/ignored` 视为已消费并把水位推进到该事件；`retry/rejected` 或验签失败停在该事件不推进（下轮重拉，`deliveryNo` 去重 TTL 内不重复分发）；`Run` 循环直至 `ctx` 取消 |
| hold | 单轮长轮询 hold 默认 15s；HTTP 传输使用专用更长超时的 http.Client（`HTTPTimeout+30s`），gRPC 传输 `context.WithTimeout(hold+10s)`，互不阻塞 `client.opMu` 下的 validate/activate 刷新循环 |
| 非放行态 | 自然过期 `EXPIRED`（= 免费版激活）双协议放行、事件照常下发；其余非放行态下，HTTP 200 body 的 `status` 与 gRPC `FailedPrecondition` 均归一为 `errors.New("许可证非放行态：{status}")`；`ERROR` 返回 `服务端故障：{message}` |
| 事件匹配 | 与 §9.3 回调同一套分发顺序（精确 → 前缀通配如 `saas.*` → `OnAny` → 自动 `ignored`）；未注册事件自动 `AckIgnored` 计入水位，不进入重试风暴 |
| 传输 | 双协议任选：HTTP `POST /api/v1/events/subscribe`（长轮询）或 gRPC `EventRuntimeService/Subscribe`（服务端流）；传输选择见 §7 `Options.Transport` / `TransportGRPC` |

**平台侧契约**：请求签名规则、`sinceEventId` 水位语义、订阅信封字段与 `saas.tenant.created` 事件定义见 `licen-hub/docs/md/许可证运行面接口契约.md` §10「运行面事件订阅」。

---

## 10. 管理面客户端 AdminClient

> 使用方是商户自有运维系统/CI。HTTP 使用 `{code, msg, data}` JSON 信封；gRPC 使用显式业务 RPC 并映射为相同的 `APIError` 语义。账密登录在生产环境必须使用 TLS。HTTP 的 `safety.api.sign` 开关不套用到 gRPC。
>
> **本节全部符号位于 `admin` 子包**（`import "github.com/inis-io/aide/licence/admin"`；`AdminOptions.Transport`/`GRPC` 复用根包 `licence.Transport`/`licence.GRPCOptions`；例外：`SyncTenantMenusResult` 等少量共享类型实现于 `runtime` 包、经根包门面镜像，见对应条目）。

### 10.1 配置与创建

```go
type AdminOptions struct {
    ServerURL   string        // 平台地址（必填）
    Account     string        // 登录账号（自动登录与 401 重登的凭据；不填则只能 SetToken 注入令牌）
    Password    string        // 登录密码（明文上送，依赖 HTTPS）
    TOTP        string        // 2FA 验证码（可选；账号开启双因素认证时必填）
    HTTPTimeout time.Duration // 单次请求超时（默认 15 秒）
    Transport   Transport     // 零值 HTTP；可选 TransportGRPC
    GRPC        GRPCOptions
}

func NewAdmin(options AdminOptions) (*AdminClient, error)
```

创建后挂载 15 个资源组字段：

```go
adm, _ := admin.NewAdmin(admin.AdminOptions{
    ServerURL: "https://apis.inis.cn", Account: "ops", Password: "secret",
})
// adm.Qualification / adm.Projects / adm.Instances / adm.Licenses /
// adm.SigningKeys / adm.Artifacts / adm.Versions / adm.UpgradeRecords / adm.Modules /
// adm.SaasMenus / adm.SaasFeatures / adm.SaasPlans / adm.SaasTenants / adm.SaasReview / adm.Apis
```

### 10.2 登录态

| 方法 | 签名 | 说明 |
|---|---|---|
| `Login` | `func (this *AdminClient) Login(ctx context.Context) (*SignInResult, error)` | 显式登录：`POST /api/comm/sign-in`，成功后将 token 内存保管。一般无需调用——首次请求自动登录；账号开启 2FA 且 TOTP 失效时返回 `*APIError`（`Require2FA=true`），更新 `AdminOptions.TOTP` 后重试 |
| `SignOut` | `func (this *AdminClient) SignOut(ctx context.Context) error` | 退出登录：`DELETE /api/comm/sign-out`（无论平台结果如何都清除本地令牌） |
| `CheckToken` | `func (this *AdminClient) CheckToken(ctx context.Context, refresh bool) (*SignInResult, error)` | 校验/刷新令牌：`POST /api/comm/check-token`；`refresh=true` 时平台续期并返回新令牌，同步更新本地令牌 |
| `Token` | `func (this *AdminClient) Token() Token` | 当前登录令牌（内存副本；`Expired` 为**毫秒**时间戳） |
| `Close` | `func (this *AdminClient) Close() error` | 释放 HTTP idle connection 或复用的 gRPC connection；可重复调用 |
| `SetToken` | `func (this *AdminClient) SetToken(token Token)` | 注入外部保管的令牌（如 CI 复用已有会话；注入后跳过自动登录） |

```go
type Token struct {
    No      string // 会话编号
    Value   string // JWT 令牌值（请求时放入 Authorization: Bearer <value>）
    Expired int64  // 过期时间（毫秒时间戳）
}
type SignInResult struct {
    User  User            // 登录用户（字段见 admin/admin-types.go）
    Token Token           // 登录令牌
    Auth  json.RawMessage // 权限快照（结构随版本演进，保留原文）
}
```

### 10.3 错误分层

| 类型 | 说明 |
|---|---|
| `Response` | 统一响应信封：`Code`（200=成功；400 参数错误；401 未登录/登录失效；403 无权限；404 不存在；409 状态冲突）、`Msg`（平台 i18n 文案）、`Data`（业务数据，无数据时为 null） |
| `APIError` | 业务错误（信封 `code != 200`）：`Code` / `Msg` / `Data` / `Require2FA`（登录被拒且平台要求补交 TOTP 时为 true）。请求已到达平台并被业务逻辑拒绝 |
| `HTTPError` | HTTP 传输层错误（响应状态码非 200，通常是网关/中间件/服务异常）：`StatusCode` / `Body`（截断原文） |
| `Page[T]` | 分页结果：`Data []T` / `Count int64` / `Page int`（find 类接口的 `data` 内统一为 `{data,count,page}`） |

```go
// 错误判断示例
var apiErr *admin.APIError
if errors.As(err, &apiErr) && apiErr.Code == http.StatusUnauthorized { /* 登录失效 */ }
```

### 10.4 通用结果结构

| 类型 | 字段 | 用途 |
|---|---|---|
| `IdResult` | `Id int` | create/update/release 等 |
| `IdsResult` | `Ids []int` | remove/delete/restore/clear 等批量操作 |
| `ApplyResult` | `Id int`, `ApplyNo string`, `LicenseId int`, `LicenseNo string`, `Reissued bool` | 资格/授权申请提交（后三个字段仅授权申请返回：提交即签发，`Reissued` = 原地重签标记） |
| `ReviewResult` | `Id int`, `Action string`, `LicenseNo string` | 资格/授权审批（approve 时 `Id` 为签发的许可证 ID，`LicenseNo` 仅 approve 返回） |
| `LicenseNoResult` | `Id int`, `LicenseNo string` | renew/reissue |
| `StatusResult` | `Id int`, `Status string` | suspend/revoke |
| `ReleaseResult` | `Id int`, `Version string` | 版本发布 |

### 10.5 资源组接口明细

所有方法第一个参数均为 `ctx context.Context`。`input` / `params` 参数类型见 §10.6（DTO 在 `admin/admin-types.go` 定义，**API 商城（Apis）域 DTO 独立在 `admin/apis-types.go`**，避免单文件继续膨胀；json tag 与平台逐一对齐，camelCase）。

#### Qualification - 资格审核（`/api/qualification/*`）

| 方法 | 说明 | 路由 | 参数 → 返回 |
|---|---|---|---|
| `Apply` | 提交资格申请（member 自助） | `POST /api/qualification/apply` | `QualificationApplyInput` → `*ApplyResult` |
| `Current` | 我的资格状态 + 有效配额 + 最近一条申请 | `GET /api/qualification/current` | 无 → `*QualificationCurrent` |
| `Mine` | 我的申请历史（倒序分页） | `GET /api/qualification/mine` | `*QualificationFindParams` → `*Page[QualificationApplication]` |
| `Rows` | 申请队列全部（管理员，不分页，需 `qualification.review` 权限） | `GET /api/qualification/rows` | `*QualificationFindParams` → `[]QualificationApplication` |
| `Find` | 申请队列分页（管理员） | `GET /api/qualification/find` | `*QualificationFindParams` → `*Page[QualificationApplication]` |
| `Take` | 申请详情（管理员） | `GET /api/qualification/take?id=N` | `id int` → `*QualificationApplication` |
| `Review` | 审批资格申请（approve/reject） | `POST /api/qualification/review` | `QualificationReviewInput` → `*ReviewResult` |
| `Revoke` | 撤销已批准的用户资格（管理员） | `POST /api/qualification/revoke` | `userId int, reviewNote string` → 无 |

#### Projects - 项目（`/api/projects/*`）

| 方法 | 说明 | 路由 | 参数 → 返回 |
|---|---|---|---|
| `Rows` | 列表（不分页） | `GET /api/projects/rows` | `*ProjectFindParams` → `[]Project` |
| `Find` | 分页 | `GET /api/projects/find` | `*ProjectFindParams` → `*Page[Project]` |
| `Take` | 详情 | `GET /api/projects/take?id=N` | `id int` → `*Project` |
| `Create` | 新增（member 受资格与配额闸门约束，归属用户取登录态） | `POST /api/projects/create` | `ProjectInput` → `*IdResult` |
| `Update` | 编辑（项目归属不可通过编辑变更） | `PUT /api/projects/update` | `ProjectInput` → `*IdResult` |
| `Remove` | 逻辑删除（回收站） | `DELETE /api/projects/remove` | `ids []int` → `*IdsResult` |
| `Delete` | 物理删除 | `DELETE /api/projects/delete` | `ids []int` → `*IdsResult` |
| `Restore` | 恢复回收站数据 | `PUT /api/projects/restore` | `ids []int` → `*IdsResult` |

#### Instances - 部署实例（`/api/instances/*`）

`Rows` / `Find` / `Take` / `Create` / `Update` / `Remove` / `Delete` / `Restore` —— 与 Projects 完全同构（参数 `InstanceFindParams` / `InstanceInput`，返回 `DeploymentInstance`）。注意：`ServerFingerprint` 提交原文，平台加盐哈希后存储（不回存原文）。

#### Licenses - 许可证与授权申请（`/api/licenses/*`）

| 方法 | 说明 | 路由 | 参数 → 返回 |
|---|---|---|---|
| `Rows` | 许可证列表（不分页；非审批视角限本人） | `GET /api/licenses/rows` | `*LicenseFindParams` → `[]License` |
| `Find` | 许可证分页 | `GET /api/licenses/find` | `*LicenseFindParams` → `*Page[License]` |
| `Take` | 许可证详情 | `GET /api/licenses/take?id=N` | `id int` → `*License` |
| `TakePayload` | 查看签发载荷（载荷/签名原文，可用根包 `licence.Parse` + 公钥验签） | `GET /api/licenses/take-payload?id=N` | `id int` → `*LicensePayloadView` |
| `PublicKey` | 项目验签公钥表（任意登录用户可读；projectId 必填，返回全版本 `keys[]` 含历史轮换密钥） | `GET /api/licenses/public-key?projectId=` | `projectId int` → `*LicensePublicKey` |
| `Apply` | 提交授权申请（套餐驱动签发，提交即自动签发） | `POST /api/licenses/apply` | `LicenseApplyInput` → `*ApplyResult` |
| `Cancel` | 撤回授权申请（仅本人 pending 可撤回） | `POST /api/licenses/cancel` | `id int` → 无 |
| `Applications` | 授权申请列表（不分页） | `GET /api/licenses/applications/rows` | `*LicenseApplicationFindParams` → `[]LicenseApplication` |
| `ApplicationTake` | 授权申请详情 | `GET /api/licenses/applications/take?id=N` | `id int` → `*LicenseApplication` |
| `Review` | 审批授权申请（approve 自动签发，需 `license.review` 权限） | `POST /api/licenses/review` | `LicenseReviewInput` → `*ReviewResult` |
| `Renew` | 续期（重签新期限；revoked 不可续，需 `license.renew` 权限） | `POST /api/licenses/renew` | `LicenseActionInput` → `*LicenseNoResult` |
| `Suspend` | 暂停（active → suspended，不重签，Reason 必填） | `POST /api/licenses/suspend` | `LicenseActionInput` → `*StatusResult` |
| `Revoke` | 吊销（不可逆，Reason 必填） | `POST /api/licenses/revoke` | `LicenseActionInput` → `*StatusResult` |
| `Reissue` | 重新签发（现载荷 + `IssuePayload` 覆盖，重签并全量替换子表） | `POST /api/licenses/reissue` | `LicenseActionInput` → `*LicenseNoResult` |
| `History` | 变更历史分页 | `GET /api/licenses/history/rows` | `*LicenseHistoryFindParams` → `*Page[LicenseHistory]` |
| `HistoryTake` | 变更历史详情 | `GET /api/licenses/history/take?id=N` | `id int` → `*LicenseHistory` |
| `Activations` | 激活记录列表（不分页） | `GET /api/licenses/activations/rows` | `*ActivationFindParams` → `[]Activation` |
| `ActivationTake` | 激活记录详情 | `GET /api/licenses/activations/take?id=N` | `id int` → `*Activation` |
| `Seats` | 许可证机器席位分页（多机席位运维） | `GET /api/licenses/seats/find` | `*LicenseSeatFindParams` → `*Page[LicenseSeat]` |
| `SeatTake` | 机器席位详情 | `GET /api/licenses/seats/take?id=N` | `id int` → `*LicenseSeat` |
| `ReleaseSeat` | 释放机器席位（仅平台用户，需 `license.seat.release` 权限） | `POST /api/licenses/seats/release` | `LicenseSeatReleaseInput` → `*StatusResult` |

#### SigningKeys - 签名密钥（`/api/signing-keys/*`）

| 方法 | 说明 | 路由 | 参数 → 返回 |
|---|---|---|---|
| `Public` | 导出公钥（任意登录用户可读）。`purpose` 仅支持 `license` / `release`；`projectId` 仅 license 用途必填（密钥按项目隔离）；`keyVersion` 留空取当前版本，release 支持按版本导出历史公钥，license 仅保留当前版本 | `GET /api/signing-keys/public?purpose=&keyVersion=&projectId=` | `purpose string, keyVersion string, projectId int` → `*SigningKeyPublic` |
| `Rotate` | 轮换签名密钥（高风险，需 `system.signing-key.rotate` 权限）。`projectId` 仅 license 用途必填（按项目轮换）；`reason` 为轮换原因（审计留痕）。release 保留历史版本供旧发布物验签；license 仅切换当前版本 | `POST /api/signing-keys/rotate` | `purpose string, projectId int, reason string` → `*SigningKeyPublic` |

#### Artifacts - 项目发布物（`/api/project-artifacts/*`）

| 方法 | 说明 | 路由 | 参数 → 返回 |
|---|---|---|---|
| `Rows` | 列表（不分页） | `GET /api/project-artifacts/rows` | `*ArtifactFindParams` → `[]ProjectArtifact` |
| `Find` | 分页 | `GET /api/project-artifacts/find` | `*ArtifactFindParams` → `*Page[ProjectArtifact]` |
| `Take` | 详情 | `GET /api/project-artifacts/take?id=N` | `id int` → `*ProjectArtifact` |
| `Upload` | 上传发布物（multipart，文件字段 `file`；平台按上传字节算 SHA-256、release-key 签名并锁定，需 `project.artifact.upload` 权限；版本须未发布/未归档） | `POST /api/project-artifacts/upload` | `input ArtifactUploadInput, fileName string, content io.Reader` → `*ProjectArtifact` |
| `Update` | 更新元数据（已锁定记录仅放行扫描状态） | `PUT /api/project-artifacts/update` | `ArtifactUpdateInput` → `*IdResult` |
| `Verify` | 服务端代验（按库内 sha256+signature 验签；登录即可用，数据范围按项目域约束） | `POST /api/project-artifacts/verify` | `id int` → `*ArtifactVerifyResult` |
| `VerifyWithFile` | 服务端代验 + 上传本地文件重算 SHA-256 双重校验（multipart，文件字段 `file`） | `POST /api/project-artifacts/verify` | `id int, fileName string, content io.Reader` → `*ArtifactVerifyResult` |
| `Remove` | 逻辑删除（已签名锁定禁止删除） | `DELETE /api/project-artifacts/remove` | `ids []int` → `*IdsResult` |
| `Delete` | 物理删除（已签名锁定禁止删除） | `DELETE /api/project-artifacts/delete` | `ids []int` → `*IdsResult` |

#### Versions - 项目版本（`/api/project-versions/*`）

| 方法 | 说明 | 路由 | 参数 → 返回 |
|---|---|---|---|
| `Rows` / `Find` / `Take` | 列表/分页/详情（同 Projects 结构） | `GET /api/project-versions/{rows,find,take}` | `*VersionFindParams` / `id` → `ProjectVersion` |
| `Create` | 新建版本草稿（仅允许 draft/testing） | `POST /api/project-versions/create` | `VersionInput` → `*IdResult` |
| `Update` | 更新（released/archived 版本仅 remark/supportUntil 允许修改） | `PUT /api/project-versions/update` | `VersionInput` → `*IdResult` |
| `Release` | 发布版本（需至少 1 个已锁定发布物） | `POST /api/project-versions/release` | `id int` → `*ReleaseResult` |
| `Archive` | 归档（仅已发布版本可归档，构建/发布物/更新日志全部保留） | `PUT /api/project-versions/archive` | `id int` → `*IdResult` |
| `Remove` / `Delete` | 逻辑/物理删除（已发布/已归档版本禁止删除） | `DELETE /api/project-versions/{remove,delete}` | `ids []int` → `*IdsResult` |
| `Restore` | 恢复回收站数据 | `PUT /api/project-versions/restore` | `ids []int` → `*IdsResult` |

#### UpgradeRecords - 升级执行记录（`/api/project-upgrade-records/*`，只读）

记录由运行面 `ReportUpgrade` / `ReportUpgradeLog` 写入，管理面仅提供查询观测（灰度效果与失败原因追溯）。

| 方法 | 说明 | 路由 | 参数 → 返回 |
|---|---|---|---|
| `Rows` | 列表（不分页） | `GET /api/project-upgrade-records/rows` | `*UpgradeRecordFindParams` → `[]UpgradeRecord` |
| `Find` | 分页 | `GET /api/project-upgrade-records/find` | `*UpgradeRecordFindParams` → `*Page[UpgradeRecord]` |
| `Take` | 详情（含过程日志） | `GET /api/project-upgrade-records/take?id=N` | `id int` → `*UpgradeRecord` |

#### Modules - 项目功能模块（`/api/project-modules/*`）

| 方法 | 说明 | 路由 | 参数 → 返回 |
|---|---|---|---|
| `Rows` / `Find` / `Take` | 列表/分页/详情 | `GET /api/project-modules/{rows,find,take}` | `*ProjectModuleFindParams` / `id` → `ProjectModule` |
| `Create` | 新增（moduleCode 项目内唯一） | `POST /api/project-modules/create` | `ProjectModuleInput` → `*IdResult` |
| `Update` | 编辑 | `PUT /api/project-modules/update` | `ProjectModuleInput` → `*IdResult` |
| `Sort` | 修改排序（mode：`up`-上移 / `down`-下移） | `PUT /api/project-modules/sort` | `id int, mode string` → 无 |
| `Remove` / `Delete` | 逻辑/物理删除 | `DELETE /api/project-modules/{remove,delete}` | `ids []int` → `*IdsResult` |
| `Restore` | 恢复回收站数据 | `PUT /api/project-modules/restore` | `ids []int` → `*IdsResult` |

#### SaasMenus - SaaS 菜单清单（`/api/saas-menus/*`）

| 方法 | 说明 | 路由 | 参数 → 返回 |
|---|---|---|---|
| `Find` | 分页（按 project_id asc, version desc 排序） | `GET /api/saas-menus/find` | `*SaasMenuFindParams` → `*Page[SaasMenuManifest]` |
| `Take` | 按菜单轨取详情 | `GET /api/saas-menus/take?id=N&menuKind=tenant` | `id int, menuKind string` → `*SaasMenuManifest` |
| `Save` | 保存草稿（Id=0 新建递增版本草稿，否则更新既有 draft 行） | `POST /api/saas-menus/save` | `SaasMenuSaveInput` → `*SaasMenuSaveResult` |
| `Publish` | 分轨发布并返回删除编码、受影响套餐与租户 | `POST /api/saas-menus/publish` | `id int, menuKind string` → `*SaasMenuSaveResult` |
| `Archive` | 分轨强制归档（reason 必填；平台写审计留痕） | `POST /api/saas-menus/archive` | `id int, menuKind string, reason string` → 无 |

#### SaasFeatures - SaaS 功能字典（`/api/saas-features/*`）

| 方法 | 说明 | 路由 | 参数 → 返回 |
|---|---|---|---|
| `Find` / `Take` | 分页/详情 | `GET /api/saas-features/{find,take}` | `*SaasFeatureFindParams` / `id` → `SaasFeatureDict` |
| `Save` | 登记/修改（Id=0 登记；登记后 code 不可改；命中已软删的同 code 记录时恢复复用） | `POST /api/saas-features/save` | `SaasFeatureSaveInput` → `*IdResult` |
| `Disable` | 禁用（即时生效：套餐不可再引用，存量已签发信封不受影响） | `POST /api/saas-features/disable` | `id int` → 无 |
| `Delete` | 物理删除（被任一套餐引用时禁止删除只能禁用） | `DELETE /api/saas-features/delete` | `id int` → 无 |

#### SaasPlans - SaaS 套餐模板（`/api/saas-plans/*`）

| 方法 | 说明 | 路由 | 参数 → 返回 |
|---|---|---|---|
| `Find` / `Take` | 分页（按 sort asc, id desc）/详情 | `GET /api/saas-plans/{find,take}` | `*SaasPlanFindParams` / `id` → `SaasPlan` |
| `Create` | 新建（初始 draft；保存即做字典引用与菜单子集校验） | `POST /api/saas-plans/create` | `SaasPlanSaveInput` → `*PlanNoResult` |
| `Update` | 修改（planCode 不可改；不波及存量租户与在途申请） | `POST /api/saas-plans/update` | `SaasPlanSaveInput` → `*IdResult` |
| `Status` | 状态流转（draft→enabled 发布；enabled/disabled 互转；status 仅支持 enabled/disabled） | `POST /api/saas-plans/status` | `id int, status string, reason string` → `*StatusResult` |
| `Delete` | 逻辑删除（被租户引用禁止删除） | `DELETE /api/saas-plans/delete` | `id int` → 无 |

#### SaasTenants - SaaS 租户（`/api/saas-tenants/*`）

| 方法 | 说明 | 路由 | 参数 → 返回 |
|---|---|---|---|
| `Find` | 分页（member 限本人；platform 按范围策略） | `GET /api/saas-tenants/find` | `*SaasTenantFindParams` → `*Page[SaasTenant]` |
| `Take` | 详情 | `GET /api/saas-tenants/take?id=N` | `id int` → `*SaasTenant` |
| `TakePayload` | 查看租户授权原文（payload/signature，仅归属人/平台可见，可用根包 `licence.TenantPayload` 解析验签） | `GET /api/saas-tenants/take-payload?id=N` | `id int` → `*SaasTenantPayloadView` |
| `Subscribe` | 开通申请（member 创建 pending 行 + 申请单，命中自动过单同事务生效；platform 直通生效） | `POST /api/saas-tenants/subscribe` | `SaasTenantSubscribeInput` → `*SaasTenantSubscribeResult` |
| `Change` | 权益变更申请（仅 active 可发起且一律人工审批；pending 租户为驳回后重新提审；platform 直通生效） | `POST /api/saas-tenants/change` | `SaasTenantChangeInput` → `*SaasTenantChangeResult` |
| `UpdateInfo` | 非权益字段直改（tenantName/contact 即时生效 + 审计） | `POST /api/saas-tenants/update-info` | `SaasTenantInfoUpdateInput` → `*IdResult` |
| `Cancel` | 撤回租户申请（仅本人 pending 可撤回） | `POST /api/saas-tenants/cancel` | `id int` → 无 |
| `Delete` | 删除（仅 pending 可删，软删；名下 pending 申请单一并流转 cancelled） | `DELETE /api/saas-tenants/delete` | `id int` → 无 |
| `Suspend` | 暂停（active → suspended，即时生效不设审批，reason 必填） | `POST /api/saas-tenants/suspend` | `id int, reason string` → `*StatusResult` |
| `Resume` | 恢复（suspended → active，即时生效，reason 必填） | `POST /api/saas-tenants/resume` | `id int, reason string` → `*StatusResult` |
| `Revoke` | 吊销（active/suspended → revoked，不可逆，reason 必填） | `POST /api/saas-tenants/revoke` | `id int, reason string` → `*StatusResult` |
| `Reissue` | 重签（以现载荷为基础按入参覆盖，空值沿用现载荷；直通不产生申请单） | `POST /api/saas-tenants/reissue` | `SaasTenantReissueInput` → `*SaasTenantNoResult` |
| `SyncMenus` | 按「当前 published 租户清单 + 套餐当前权益」收敛并原子重签（mode：`auto` 漂移感知 / `trim` 仅裁悬空码 / `rebase` 强制按套餐重物化）；tenantIds 为空处理全项目在营租户 | `POST /api/saas-tenants/sync-menus` | `projectId int, tenantIds []int, mode string` → `*licence.SyncTenantMenusResult`（runtime 包运行面共享类型，经根包门面镜像） |
| `BatchRenew` | 批量续期（仅 active/suspended 可续；member 逐租户生成 change 申请单走审批；platform 直通重签；ids 须全部处于写数据范围内否则整体拒绝） | `POST /api/saas-tenants/batch-renew` | `SaasTenantBatchRenewInput` → `*SaasTenantBatchRenewResult` |
| `Applications` | 我的申请分页 | `GET /api/saas-tenants/applications/find` | `*SaasTenantApplicationFindParams` → `*Page[SaasTenantApplication]` |
| `ApplicationTake` | 我的申请详情 | `GET /api/saas-tenants/applications/take?id=N` | `id int` → `*SaasTenantApplication` |
| `UsageFind` | 用量历史分页（按租户/额度项/时间段过滤） | `GET /api/saas-tenants/usage/find` | `*SaasTenantUsageFindParams` → `*Page[SaasTenantUsageRow]` |
| `UsageSummary` | 用量水位（每额度项最新上报值 vs 载荷 limits 上限） | `GET /api/saas-tenants/usage/summary?id=N` | `id int` → `*SaasTenantUsageSummary` |
| `HistoryExport` | 留痕导出（CSV 文本包裹在 JSON 内；tenantId/projectId 可选过滤，0=不过滤） | `GET /api/saas-tenants/history/export` | `tenantId int, projectId int` → `*SaasTenantHistoryExport` |

#### SaasReview - SaaS 租户申请审批（`/api/saas-review/*`）

| 方法 | 说明 | 路由 | 参数 → 返回 |
|---|---|---|---|
| `Find` | 审批队列分页（支持 status/bizType/userId/projectId 筛选；审批人 = 超管或持 `saas.review` 权限码用户） | `GET /api/saas-review/find` | `*SaasTenantApplicationFindParams` → `*Page[SaasTenantApplication]` |
| `Take` | 审批申请详情 | `GET /api/saas-review/take?id=N` | `id int` → `*SaasTenantApplication` |
| `Review` | 审批（approve 单事务生效并签发；reject 需填审批意见） | `POST /api/saas-review/review` | `SaasReviewInput` → `*SaasReviewResult` |

#### Apis - API 商城（管理面 55 条受控路由，7 个 gRPC 服务）

> 覆盖「目录维护（产品/套餐）→ 下单/支付/退款 → 订阅 → 平台钱包 → 账单/用量/监控」全链路。
> 钱包为平台级账户（一人一户），API 商城是首个消费方；充值申请/充值审核已整体下线
> （平台 wallet_recharges 表删除），余额只经管理员人工调账 `AdjustWallet` 变更并记钱包流水；
> gRPC 侧服务名与方法名（`ApisBalanceAdminService` 等）
> 是传输层内部标识，不随钱包改名而变化（SDK 方法名与 gRPC 方法名仅钱包组不一致）。
> member 侧路由由平台强制本人，platform 侧按 apis 域数据范围放行；稳定权限码与风险级别与平台 `GenRoute` 逐字一致。
> gRPC 侧是 **proto-less 服务**（`ApisMarketAdminService`/`ApisCatalogAdminService`/`ApisOrderAdminService`/
> `ApisSubscriptionAdminService`/`ApisBalanceAdminService`/`ApisUsageAdminService`/`ApisMonitorAdminService`，
> 由平台登记表装配 ServiceDesc，复用既有 `AdminRequest`/`AdminResponse` 信封）——SDK 经 full method 常量 +
> `conn.Invoke` 调用，对调用方完全透明：两种协议返回同一批 typed 结构，HTTP 仍是默认传输。
> 幂等键（`requestId`）一律由调用方生成并显式传入，SDK 不代为生成，失败后也不跨协议自动重试。
> 三向对账（SDK 方法 ↔ 传输层 case ↔ 平台 `ApisSpecs` 登记表）由 `admin/apis_reconcile_test.go` 强制守护。

**ApisMarketAdminService（商品浏览，2）**

| 方法 | 说明 | 路由 | 参数 → 返回 |
|---|---|---|---|
| `FindMarketProducts` | 在售商品分页（仅 `on_sale` 产品及其在售套餐；页元素是嵌套商品视图） | `GET /api/apis-market/find` | `*ApisProductQuery` → `*Page[ApisProductOffer]` |
| `GetMarketProduct` | 在售商品详情（含在售套餐；未上架返回 404） | `GET /api/apis-market/take?id=N` | `id int` → `*ApisProductOffer` |

**ApisCatalogAdminService（目录维护，10）**

| 方法 | 说明 | 路由 | 参数 → 返回 |
|---|---|---|---|
| `FindProducts` | 产品分页（平台视图，含 draft） | `GET /api/apis-products/find` | `*ApisProductQuery` → `*Page[ApisProduct]` |
| `GetProduct` | 产品详情 | `GET /api/apis-products/take?id=N` | `id int` → `*ApisProduct` |
| `CreateProduct` | 新建产品（status 缺省 draft；能力 + 名称同能力内唯一） | `POST /api/apis-products/create` | `ApisProductInput` → `*ApisProduct` |
| `UpdateProduct` | 修改产品（**全量替换**；version 冲突 409） | `PUT /api/apis-products/update` | `ApisProductInput` → `*ApisProduct` |
| `RemoveProduct` | 删除产品（软删；上架须先下架，风险 high） | `DELETE /api/apis-products/remove` | `id int` → `*IdResult` |
| `FindPlans` | 套餐分页（平台视图） | `GET /api/apis-plans/find` | `*ApisPlanQuery` → `*Page[ApisPlan]` |
| `GetPlan` | 套餐详情 | `GET /api/apis-plans/take?id=N` | `id int` → `*ApisPlan` |
| `CreatePlan` | 新建套餐（status 缺省 off_sale；上架按量套餐校验唯一性） | `POST /api/apis-plans/create` | `ApisPlanInput` → `*ApisPlan` |
| `UpdatePlan` | 修改套餐（**全量替换**；version 冲突 409） | `PUT /api/apis-plans/update` | `ApisPlanInput` → `*ApisPlan` |
| `RemovePlan` | 删除套餐（软删；上架须先下架，风险 high） | `DELETE /api/apis-plans/remove` | `id int` → `*IdResult` |

**ApisOrderAdminService（订单与退款，11）**

| 方法 | 说明 | 路由 | 参数 → 返回 |
|---|---|---|---|
| `FindOrders` | 我的订单分页（member 强制本人） | `GET /api/apis-orders/find` | `*ApisOrderQuery` → `*Page[ApisOrder]` |
| `GetOrder` | 我的订单详情（id 与单号二选一） | `GET /api/apis-orders/take` | `id int, orderNo string` → `*ApisOrder` |
| `CreateOrder` | 商城下单（`requestId` 幂等；余额通道同事务扣款并交付订阅） | `POST /api/apis-orders/create` | `ApisOrderInput` → `*ApisOrder` |
| `PayOrder` | 余额支付订单（仅余额通道待支付订单） | `POST /api/apis-orders/pay` | `ApisOrderTarget` → `*ApisOrder` |
| `CancelOrder` | 取消订单（仅待支付） | `POST /api/apis-orders/cancel` | `ApisOrderCancelInput` → `*ApisOrder` |
| `FindManageOrders` | 订单运营分页（平台全量） | `GET /api/apis-orders/manage/find` | `*ApisOrderQuery` → `*Page[ApisOrder]` |
| `GetManageOrder` | 订单运营详情 | `GET /api/apis-orders/manage/take` | `id int, orderNo string` → `*ApisOrder` |
| `ConfirmOrder` | 确认线下收款（同事务交付订阅，风险 high） | `POST /api/apis-orders/manage/confirm` | `ApisOrderConfirmInput` → `*ApisOrder` |
| `CloseOrder` | 关闭订单（平台侧；仅待支付订阅类订单） | `POST /api/apis-orders/manage/close` | `ApisOrderCancelInput` → `*ApisOrder` |
| `ApplyRefund` | 申请退款（首版全额；`requestId` 幂等） | `POST /api/apis-orders/refund-apply` | `ApisRefundApplyInput` → `*ApisOrder` |
| `ReviewRefund` | 退款审批（通过即退款并终止订阅，风险 high） | `POST /api/apis-orders/manage/refund-review` | `ApisRefundReviewInput` → `*ApisOrder` |

**ApisSubscriptionAdminService（订阅，4）**

| 方法 | 说明 | 路由 | 参数 → 返回 |
|---|---|---|---|
| `FindSubscriptions` | 我的订阅分页（member 强制本人） | `GET /api/apis-subscriptions/find` | `*ApisSubscriptionQuery` → `*Page[ApisSubscription]` |
| `GetSubscription` | 订阅详情 | `GET /api/apis-subscriptions/take?id=N` | `id int` → `*ApisSubscription` |
| `CancelSubscription` | 退订（仅生效中订阅；已付费用不退，退款走 `ApplyRefund`） | `POST /api/apis-subscriptions/cancel` | `id int, reason string` → `*ApisSubscription` |
| `SetSubscriptionAutoRenew` | 调整自动续费偏好（显式 `false` 同样上送） | `POST /api/apis-subscriptions/auto-renew` | `id int, autoRenew bool` → `*ApisSubscription` |

**ApisBalanceAdminService（平台钱包，8）**

| 方法 | 说明 | 路由 | 参数 → 返回 |
|---|---|---|---|
| `GetWallet` | 我的钱包账户（惰性建户，归属取登录态） | `GET /api/wallet-accounts/take` | 无 → `*WalletAccount` |
| `GetWalletSpent` | 本月已消费（万分；权威口径为钱包流水） | `GET /api/wallet-accounts/spent` | 无 → `*WalletSpentResult` |
| `FindWalletLogs` | 钱包流水分页 | `GET /api/wallet-accounts/logs` | `*WalletLogQuery` → `*Page[WalletLog]` |
| `SetWalletLimit` | 设置月度消费限制（0=关闭；负数由平台拒绝） | `POST /api/wallet-accounts/limit` | `userId int, limit int64` → `*WalletAccount` |
| `AdjustWallet` | 平台调整钱包余额（正数赠送/负数扣减，说明必填，风险 high） | `POST /api/wallet-accounts/adjust` | `WalletAdjustInput` → `*WalletState` |
| `SetWalletStatus` | 钱包账户风控状态流转（normal/frozen，风险 high） | `POST /api/wallet-accounts/status` | `userId int, status string, reason string` → `*WalletAccount` |
| `FindManageWallets` | 钱包账户运营分页（平台侧） | `GET /api/wallet-accounts/manage/find` | `*WalletAccountQuery` → `*Page[WalletAccount]` |
| `GetManageWallet` | 钱包账户运营详情（按 userId；不存在则惰性建户） | `GET /api/wallet-accounts/manage/take?userId=N` | `userId int` → `*WalletAccount` |

**ApisUsageAdminService（我的账务与用量，6）**

| 方法 | 说明 | 路由 | 参数 → 返回 |
|---|---|---|---|
| `FindBills` | 我的账单分页（member 强制本人） | `GET /api/apis-bills/find` | `*ApisBillQuery` → `*Page[ApisBill]` |
| `GetBill` | 账单详情 | `GET /api/apis-bills/take?id=N` | `id int` → `*ApisBill` |
| `ExportBills` | 导出我的账单（xlsx 双 sheet；筛选同 find、忽略分页） | `GET /api/apis-bills/export` | `*ApisBillQuery` → `(fileName string, content []byte, err error)` |
| `FindUsageRecords` | 我的用量流水分页 | `GET /api/apis-usage/find` | `*ApisUsageRecordQuery` → `*Page[ApisUsageRecord]` |
| `FindUsageDaily` | 我的用量日聚合分页（账单与看板数据源） | `GET /api/apis-usage/daily` | `*ApisUsageDailyQuery` → `*Page[ApisUsageDaily]` |
| `GetUsageDailySummary` | 我的用量看板汇总（含今日实时镜像条带） | `GET /api/apis-usage/daily/summary` | `*ApisUsageDailySummaryQuery` → `*ApisUsageDailySummary` |

**ApisMonitorAdminService（平台监控，7）**

| 方法 | 说明 | 路由 | 参数 → 返回 |
|---|---|---|---|
| `FindMonitorBills` | 账单监控分页（平台全量） | `GET /api/apis-monitor/bills/find` | `*ApisBillQuery` → `*Page[ApisBill]` |
| `GetMonitorBill` | 账单监控详情 | `GET /api/apis-monitor/bills/take?id=N` | `id int` → `*ApisBill` |
| `ExportMonitorBills` | 账单监控导出（xlsx；平台全量或按用户筛选） | `GET /api/apis-monitor/bills/export` | `*ApisBillQuery` → `(fileName string, content []byte, err error)` |
| `FindMonitorBalanceLogs` | 钱包流水监控分页（平台全量） | `GET /api/apis-monitor/logs/find` | `*WalletLogQuery` → `*Page[WalletLog]` |
| `FindMonitorUsageRecords` | 用量监控流水（平台全量） | `GET /api/apis-monitor/usage/find` | `*ApisUsageRecordQuery` → `*Page[ApisUsageRecord]` |
| `FindMonitorUsageDaily` | 用量监控日聚合（平台全量） | `GET /api/apis-monitor/usage/daily` | `*ApisUsageDailyQuery` → `*Page[ApisUsageDaily]` |
| `GetMonitorUsageSummary` | 用量看板汇总（平台全量视图 `TodayRealtime` 为 null） | `GET /api/apis-monitor/usage/summary` | `*ApisUsageDailySummaryQuery` → `*ApisUsageDailySummary` |

```go
// API 商城管理面示例（HTTP / gRPC 同一套调用）
product, _ := adm.Apis.GetProduct(ctx, 3)                     // 目录详情
autoRenew := true
order, _ := adm.Apis.CreateOrder(ctx, admin.ApisOrderInput{   // 下单（requestId 为调用方生成的幂等键）
	PlanId: 8, PayChannel: "balance", RequestId: "req-20260817-1", AutoRenew: &autoRenew,
})
_, _ = adm.Apis.ConfirmOrder(ctx, admin.ApisOrderConfirmInput{Id: order.Id, ReviewNote: "线下转账已到账"})
fileName, content, _ := adm.Apis.ExportMonitorBills(ctx, &admin.ApisBillQuery{BillType: "metered"}) // xlsx 原始字节
```

> `ApisProductInput` / `ApisPlanInput` 对应平台**全量替换**语义（未赋值字段按零值落库），SDK 侧不使用 `omitempty`；
> 其余写路径采用 `omitempty`，但 `ApisRefundReviewInput.Approve`、`SetSubscriptionAutoRenew` 的 `autoRenew`
> 与 `AdjustWallet` 的负数金额始终显式上送——平台按「是否提交」判定语义时不允许折叠。

### 10.6 主要 DTO 说明（`admin/admin-types.go` + `admin/apis-types.go`）

**输入结构**（json tag 与平台请求结构体逐一对齐）：

| 结构 | 关键字段与约束 |
|---|---|
| `QualificationApplyInput` | `Reason`（必填，最长 512）、`Contact`（必填，最长 128） |
| `QualificationReviewInput` | `Id`（必填）、`Action`（approve/reject）、`ReviewNote`（reject 必填）、`ProjectQuota`（个人配额，>=1 生效） |
| `ProjectInput` | `Id`（Update 必填）、`ProjectName`（Create 必填，最长 128）；归属用户由平台按登录态强制写入 |
| `InstanceInput` | `ProjectId`（Create 必填）、`ServerFingerprint`（原文提交，平台加盐哈希存储）、`NotifyUrl`（平台回调入口）、`IsBillableSet`（显式设置计费标记） |
| `LicenseApplyInput` | 套餐驱动签发：`ProjectId` / `PlanId` / `PlanBilling` 必填（项目归本人、套餐属该项目、档位须已启用）、`InstanceId`（可选，同实例已有有效证则原地重签） |
| `LicenseIssuePayload` | 签发参数：四个期限为毫秒时间戳，0=不限制（`ValidUntil` 0=永久）、`Entitlements` / `Binding` |
| `LicenseReviewInput` | `Id` / `Action` 必填、`IssuePayload`（approve 时可选，为空从申请的 requestPayload 回退解析） |
| `LicenseActionInput` | `Id` 必填、`Reason`（suspend/revoke 必填）、renew 传新期限、`IssuePayload`（reissue 生效） |
| `LicenseSeatReleaseInput` | `Id`（席位 ID）必填、`Reason` 必填（释放原因，平台留痕） |
| `VersionInput` | 新建仅允许 draft/testing 状态；发布与归档走专用接口；`OsArch` 平台架构**多值数组**（如 `["linux/amd64","linux/arm64"]`） |
| `ArtifactUploadInput` | `VersionId`（必填，版本须未发布/未归档）、`ArtifactType`（默认 full）、`SourceVersion` / `TargetVersion`（增量包）、`OsArch` |
| `SaasMenuSaveInput` | `Id`=0 新建分轨递增版本草稿、`ProjectId` / `MenuKind` / `Manifest` 必填 |
| `SaasFeatureSaveInput` | `Id`=0 登记、`FeatureCode`（小写字母/数字开头，段间可含 `. _ -`，登记后不可改） |
| `SaasPlanSaveInput` | `PlanCode`（创建后不可改）、`Features`（key 须命中功能字典 enabled）、`MenuCodes`（当前 published 租户清单编码，服务端物化祖先闭包） |
| `SaasTenantSubscribeInput` | `ProjectId` / `PlanId`（须 enabled）/ `TenantCode`（项目内唯一）/ `TenantName` / `SubscriptionType`（trial/official）/ `Environment` / `Reason` 必填；`Overrides.Menus` 只允许 `Remove` 裁剪 |
| `SaasTenantChangeInput` | `TenantId` / `PlanId` / `SubscriptionType` / `Environment` / `Reason` 必填 |
| `SaasTenantReissueInput` | `Id` 必填；其余字段非空覆盖（期限 0=保留原值） |
| `SaasTenantBatchRenewInput` | `Ids` 必填、`ValidUntil`（必填且须晚于当前时间）、`Reason` |
| `SaasReviewInput` | `Id` / `Action`（approve/reject）必填、`ReviewNote`（reject 必填） |
| `ProjectModuleInput` | `ProjectId` / `ModuleCode` / `ModuleName` 必填、`ParentCode`（父模块编码） |
| `ApisProductInput` / `ApisPlanInput` | 产品 / 套餐写路径入参，对应平台**全量替换**（未赋值数字按 0 落库，故 SDK 侧不使用 `omitempty`；`Version` > 0 时校验乐观锁，冲突 409） |
| `ApisOrderInput` | 下单：`PlanId` / `RequestId`（幂等键）必填、`PayChannel`（balance/offline）、`Remark`、`AutoRenew *bool`（nil=不设置偏好） |
| `ApisOrderTarget` / `ApisOrderCancelInput` | 订单目标（id 与单号二选一）/ 取消或关闭（附 `Reason`） |
| `ApisOrderConfirmInput` | 线下收款确认：`ReviewNote` 必填、`PayTxNo` 可选 |
| `ApisRefundApplyInput` / `ApisRefundReviewInput` | 退款申请（`RequestId` 幂等、`Reason` 必填）/ 退款审批（`Approve` **显式上送**、`ReviewNote` 必填） |
| `WalletAdjustInput` | 平台调整钱包余额：`Asset` 资产类型（amount 金额 / points 积分，缺省 amount）、`Amount` 可正可负（调用方保真传输，负数不被折叠）、`Reason` 必填、`RequestId` 幂等 |

**查询参数**（find/rows 类共用；数组字段（如 `Status []string`、`ProjectId []int`）序列化为 `key[]=v` 重复键；`Page` 默认 1，`Limit` 默认 10）：

| 结构 | 常用筛选字段 |
|---|---|
| `ProjectFindParams` | `ProjectName`（模糊）、`ProjectType` / `DeliveryMode` / `Status` / `LicenseMode`（IN）、`CreateTime` / `UpdateTime`（毫秒区间 Between）、`OnlyTrashed` / `WithTrashed`（仅管理员） |
| `InstanceFindParams` | `InstanceNo` / `Domain`（模糊）、`ProjectId` / `Environment` / `DeploymentType` / `NetworkMode` / `IsBillable`（IN）、`LastSeenAt`（区间） |
| `LicenseFindParams` | `Status`、`UserId`（审批视角）、`ProjectId` |
| `LicenseHistoryFindParams` | `LicenseId`（必填）、`Page`、`Limit` |
| `ActivationFindParams` | `LicenseId`、`Status`（审批视角生效） |
| `LicenseSeatFindParams` | `LicenseId`（必填）、`Status`（occupied/released）、`Page`、`Limit` |
| `VersionFindParams` | `Version` / `BuildNumber` / `PipelineNo`（模糊）、`ProjectId` / `Status` / `OsArch`（IN）、`ReleasedAt` / `SupportUntil`（区间） |
| `ArtifactFindParams` | `ArtifactNo` / `FileName` / `Sha256`（模糊）、`VersionId` / `ArtifactType` / `ScanStatus` / `KeyVersion` / `OsArch` / `IsLocked`（IN） |
| `SaasTenantFindParams` | `ProjectId`、`UserId`（仅平台视角）、`Status`（pending/active/suspended/revoked）、`Environment` |
| `SaasTenantApplicationFindParams` | `ProjectId`、`UserId`（审批视角）、`BizType`（subscribe/change）、`Status` |
| `SaasTenantUsageFindParams` | `TenantId` / `ProjectId` / `LimitKey`、`StartTime` / `EndTime`（毫秒） |
| `QualificationFindParams` / `SaasMenuFindParams` / `SaasFeatureFindParams` / `SaasPlanFindParams` | `Status` 等常规筛选 |
| `ApisProductQuery` / `ApisPlanQuery` | 产品（`Capability` / `Status` / `Keyword` 模糊）/ 套餐（`ProductId` / `BillingMode` / `Status`） |
| `ApisOrderQuery` / `ApisSubscriptionQuery` | 订单（`OrderType` / `PayChannel` / `PlanId` / `No`）/ 订阅（`SubNo` / `ProductId` / `PlanId`），均含 `Page` / `Limit` / `Order` / `CreateAt` 毫秒区间 |
| `ApisBillQuery` | 账单（`BillType` / `Status` / `No` / `CreateAt` 区间；两条导出接口按同口径筛选并忽略分页） |
| `WalletLogQuery` | 钱包流水（`Asset` 资产类型、`TxType` **多值 IN**、`RefNo`、`CreateAt` 区间） |
| `WalletAccountQuery` | 钱包账户运营（`UserId` / `Status`） |
| `ApisUsageRecordQuery` / `ApisUsageDailyQuery` | 用量（`Capability` / `ChargeMode` / `Result` / `CacheHit` 三态 / `ActivationNo` / `RequestId` + `CreateAt` 区间；日聚合按 `StatDate` 区间） |
| `ApisUsageDailySummaryQuery` | 看板汇总（`UserId` / `Capability` / `StatDate` 区间；缺省最近 30 天，跨度上限 92 天） |

**其它输入 / 结果辅助结构**（§10.5 签名中出现，本节补充定义）：

| 结构 | 说明 |
|---|---|
| `LicenseBindingInput` | 签发载荷绑定信息（`Type` / `Value`，供 `LicenseIssuePayload.Binding` 使用） |
| `LicenseApplicationFindParams` | 授权申请筛选（`Status` / `UserId`（审批视角生效）/ `Page` / `Limit`） |
| `ArtifactUpdateInput` | 发布物元数据更新（`Id` 必填、`ScanStatus` / `Remark`；已锁定记录仅放行扫描状态） |
| `SaasMenuSaveResult` | 菜单保存 / 发布结果（`Id` / `Version`） |
| `PlanNoResult` | 套餐编号结果（`Id` / `PlanNo`） |
| `SaasTenantPayloadView` | 租户授权原文视图（`TenantNo` / `Payload` / `Signature` / `KeyVersion`，可用运行面包 `TenantPayload` 解析验签） |
| `SaasTenantContact` | 租户联系人（`Name` / `Phone` / `Email`，仅备案非权益字段） |
| `SaasTenantInfoUpdateInput` | 非权益字段直改（`Id` / `TenantName` 必填、`Contact`） |
| `SaasTenantNoResult` | 租户编号结果（`Id` / `TenantNo`） |
| `SaasReviewResult` | SaaS 申请审批结果（`Id`（approve 时为目标租户 ID）/ `TenantNo` / `Action`） |
| `SaasTenantUsageItem` | 用量水位单项（`LimitKey`；`Limit` / `Value` / `ReportedAt` 为 `*int64`，nil = 未定义 / 未上报） |
| `SaasTenantBatchRenewItem` / `SaasTenantBatchRenewSummary` / `SaasTenantBatchRenewResult` | 批量续期：单租户结果（`TenantId` / `TenantNo` / `Result`（applied/submitted/skipped/failed）/ `Message` / `ApplyNo`）、汇总计数（`Applied` / `Submitted` / `Skipped` / `Failed`）、外层结果 |
| `SaasOverrideMenus` / `SaasOverrides` | 菜单裁剪（仅 `Remove`，双轨制只裁不加）；租户个性化覆盖（`Features` 加购/裁剪、`Limits`、`Menus`），供 `SaasTenantSubscribeInput.Overrides` 使用 |

**输出结构**（对齐平台 models/basic 各模型 json tag；时间戳除注明外均为毫秒）：

| 结构 | 说明 |
|---|---|
| `QualificationApplication` / `QualificationCurrent` | 资格申请 / 我的资格状态（状态：none/pending/approved/rejected/revoked） |
| `Project` / `DeploymentInstance` | 项目 / 部署实例（含 `LicenseStatus` 最近授权状态、`LastSeenAt` 心跳） |
| `License` | 许可证（`Payload` / `Signature` / `KeyVersion` 为签发快照，可用运行面包解析验签） |
| `LicenseApplication` / `LicenseHistory` / `Activation` | 授权申请（pending→issued/rejected/cancelled）/ 变更历史（issue/renew/suspend/revoke/reissue）/ 激活记录 |
| `LicensePayloadView` | 签发载荷视图（`LicenseNo` / `Payload` / `Signature` / `KeyVersion`） |
| `LicenseSeat` | 机器席位（`SeatNo` / `FingerprintHash` / `DeviceName` / `Status`（occupied/released）/ `CurrentActivationId` / `FirstActivatedAt` / `LastSeenAt` / `ReleasedAt` / `ReleasedBy` / `ReleaseReason`） |
| `SigningKeyPublic` | 公钥导出（`Purpose` / `KeyVersion` / `Algorithm` / `PublicKey`） |
| `LicensePublicKey` | 项目验签公钥表（`Algorithm` / `ProjectId` / `ProjectNo` / `Keys []SigningKeyItem`，全版本含历史轮换） |
| `SigningKeyItem` | 单版本验签公钥条目（`KeyVersion` / `PublicKey`） |
| `ProjectVersion` | 版本（状态：draft/testing/released/archived；灰度：`GrayMode` 空=全量/whitelist/percent + `GrayInstances` / `GrayPercent`）；`OsArch` 平台架构**多值数组**，运行时含客户端上报架构即命中 |
| `ProjectArtifact` | 发布物（`Url` / `Sha256` / `Signature` / `IsLocked`，签名即锁定） |
| `ArtifactVerifyResult` | 发布物验签结果（`HashMatch` / `SignatureValid` / `Valid`） |
| `SaasMenuManifest` / `SaasFeatureDict` / `SaasPlan` | 菜单清单（projectId+version 联合唯一，同一时刻仅一条 published）/ 功能字典 / 套餐（`Features` / `Limits` / `MenuCodes` 为 JSON 原文） |
| `SaasTenant` | 租户（状态机：pending → active ↔ suspended → revoked 不可逆；`Payload` / `Signature` 为签发快照） |
| `SaasTenantApplication` | 申请单（`BizType` subscribe/change、`RequestPayload` / `MergedPreview` 为 JSON 原文） |
| `SaasTenantSubscribeResult` / `SaasTenantChangeResult` | 开通/变更结果，三种形态：member 待审（`Id`=申请单 ID）/ 自动过单（`AutoApproved=true`）/ platform 直通 |
| `SaasTenantUsageRow` / `SaasTenantUsageSummary` / `SaasTenantHistoryExport` | 用量历史行（`HourBucket` 整点水位）/ 用量水位（`Limit`/`Value` 为指针，nil 表示未定义/未上报）/ 留痕 CSV 导出 |
| `ProjectModule` | 项目功能模块（`ModuleCode` 项目内唯一、`ParentCode` 父模块编码） |
| `ApisOfferProduct` / `ApisOfferPlan` / `ApisProductOffer` | 商品浏览白名单视图（剥离 `UpstreamConfig` / `Uid` 等内部字段）：`ApisProductOffer` = `product` + `plans`，商品浏览的两条路由（`find` 的**页元素**与 `take`）都返回它，组件类型分别是 `ApisOfferProduct` / `ApisOfferPlan` |
| `ApisProduct` / `ApisPlan` | 产品（draft/on_sale/off_sale/archived）/ 套餐（subscription 订阅制、metered 付费制按量；`Price` 单位随计费模式为「万分」每周期总价或按量兜底单价「万分/次」，同一标度） |
| `ApisOrder` / `ApisSubscription` | 订单（pending→paid→refunded / cancelled / closed；退款单 `OrderType=refund` + `RefundOrderNo`）/ 订阅（active ↔ expired/cancelled，含周期与自动续费偏好） |
| `WalletAccount` / `WalletLog` | 平台钱包账户（`Balance` / `Frozen` / `PointsBalance` 积分余额 / `PointsFrozen` / `MonthlySpendLimit` / `Status`）/ 流水（只追加，`Asset` 区分 amount 金额 / points 积分，`TxType` 为 recharge/consume/hold/release/refund/subscribe/adjust/split/exchange/commission，含 `OperatorId` 操作人） |
| `WalletState` / `WalletSpentResult` | 人工调账结果（含 `Available` / `Points` / `Replayed`）/ 本月已消费 `{monthSpent}`（万分） |
| `ApisBill` | 账单（subscription 周期账单 / metered 按量账单；`Detail` 为明细快照 JSON，生成后不可变） |
| `ApisUsageRecord` / `ApisUsageDaily` | 调用流水（`ChargeMode` / `Result` / `CacheHit` / `UpstreamMs` / `KeyId` sk-key 归因）/ 日聚合（账单与看板只读本表，不扫流水） |
| `ApisUsageDailySummary`（含 `ApisUsageDailySummaryTotals` / `Day` / `Group`） | 看板汇总（服务端 GROUP BY + 单用户视角今日实时条带；`Totals` 恒等于 `Days` 求和） |

---

## 11. 接口契约与兼容性约定

1. **信封版本与字段顺序**：所有签名载荷（`Payload` / `ManifestPayload` / `TenantPayload`）的字段顺序即签名内容——新增字段只允许追加到结构体末尾，禁止插入或调整既有字段顺序，否则历史签名全部失效。
2. **验签首选原文模式**：`ParseEnvelope` / `ParseManifest` / `ParseTenantEnvelope` 均返回载荷原始字节，`VerifyRaw` 基于原文验签。平台只追加新字段时重序列化会丢字段导致验签失败，原文验签天然兼容。
3. **签名算法与密钥**：固定 Ed25519，签名 hex 编码。自动模式以 `BootstrapPublicKeys` 验证 keyset，再从加锁快照选择 license/release 工作公钥；手动静态模式使用 `PublicKeys` / `ReleasePublicKeys`。候选 keyset 与业务信封全部通过才原子提交并加密持久化，私钥永不下发。
4. **时间戳约定**：运行面信封与租户载荷的期限字段为 RFC3339 字符串（空串 = 不限制）；管理面 DTO 与请求参数的时间戳均为**毫秒**；`Token.Expired` 为毫秒时间戳（平台注释误标为秒，以毫秒为准）。
5. **运行面请求签名**：每个请求自动携带 `X-License-Token` / `X-License-Timestamp` / `X-License-Nonce` / `X-License-Sign` 四头，签名内容 = `method\nuri\ntimestamp\nnonce\nsha256hex(body)`；gRPC 传输额外携带第 5 个头 `X-License-Sign-Version`（签名版本），签名内容 = `GRPC\nfullMethod\ntimestamp\nnonce\nsha256hex(确定性 protobuf 字节)`。时间戳用服务端校时（±5 分钟时间窗），nonce 防重放，开发者零感知。
6. **管理面协议**：HTTP 状态码恒为 200，业务结果看 `code`（200=成功；400 参数错误；401 未登录/登录失效；403 无权限；404 不存在；409 状态冲突）；GET 走 query，POST/PUT/DELETE 走 JSON body；数组查询参数序列化为 `key[]=v` 重复键；自动登录、令牌过期预判重登、业务 401 自动重登并重试一次。账密明文上送，必须 HTTPS；平台开启「API 签名验证」时管理面客户端不支持。
7. **降级策略**：运行面断网/服务端故障时按本地缓存信封 + 本地时间判定（`GRACE` → `EXPIRED`）；`CLOCK_TAMPERED` 只告警不停服务。SaaS 租户的 fail-open/fail-closed 由服务商依据 `TenantStatus` 自行决策。
8. **安全存储**：token、客户端私钥、信封缓存只允许经 `Store` 持久化（默认 AES-256-GCM 加密文件，密钥派生自 项目盐 + 实例指纹，权限 0600）；token 仅 activate 返回一次，丢失只能重新激活。
9. **多机席位**：席位身份键是实例指纹哈希（同机必须长期稳定、异机必须不同）；`SEAT_LIMIT_EXCEEDED`（仅 activate 返回）与 `SEAT_RELEASED`（validate/current 返回）均为非自动恢复终态——后台循环停摆，不自动重试/重激活；`SEAT_RELEASED` 只清除信封与派生缓存（项目/平台配置快照、配置同步水位、租户信封缓存），**保留** activation token、客户端私钥、席位号与状态文件，恢复只走显式 `Reactivate`/`Reset`。已知时滞语义：`SEAT_RELEASED` 经 updates/saas/config/events 通道到达时只 fail-closed 返回错误、不回写 `client.Status()`，授权状态收敛以 validate 循环为准（最长一个刷新周期）。

---

## 附：包内文件与能力映射

| 文件 / 子包 | 能力 |
|---|---|
| `doc.go` / `facade.go` | 根包纯门面：全部导出符号的别名镜像（下游 `import licence` 零改动），不承载实现 |
| `protocol/envelope.go` / `sign.go` / `licence.go` / `signature.go` / `keyset.go` | 平台契约镜像层：信封、keyset、签发验签、密钥对、nonce、canonical 助手 |
| `protocol/status.go` | 运行面状态码与本地时间判定 |
| `protocol/version-range.go` | 版本范围表达式判定 |
| `runtime/fingerprint*.go` | 实例指纹采集与哈希（按平台 build tags 分文件） |
| `runtime/store.go` | 安全存储接口与默认加密文件实现 |
| `runtime/client.go` | 运行面客户端：生命周期、动态公钥快照、后台刷新、权益闸门、事件拉取与消费上报、激活码换证入座（`ActivateByCode`） |
| `runtime/transport.go` / `runtime-transport.go` / `runtime-transport-grpc.go` | 统一请求出口、请求签名、keyset 与信封原子提交、HTTP/gRPC 双传输 |
| `runtime/update.go` | 在线更新查询：清单结构、检查、下载、升级上报（执行器在 `updater` 子包） |
| `runtime/saas.go` / `saas-menu.go` | SaaS 租户：信封结构、同步、校验、本地判定、菜单过滤与同步执行 |
| `runtime/platform-config.go` | 平台配置签名同步与本地快照（`PlatformConfigSync`/`PlatformConfig`/`PlatformConfigMust`） |
| `runtime/pushback.go` | 配置回推（`PushConfig`/`PushTenantConfig`）+ 定义反推（`PushConfigDefinitions`，403 开关闸门 / 400 errors 明细）+ `Client.ValidateConfig*` 薄壳（校验引擎与定义类型在 `config` 子包），HTTP/gRPC 双协议 |
| `runtime/auto.go` / `defaults.go` | `AutoStart` / `AutoStartWithOptions`、`auto.json`、官方地址与 bootstrap 根 |
| `runtime/provision.go` | sdk_auto 装机申领（projectNo + installSN，无 token，一次指纹挑战；可选 `ActivationCode` 入座既有许可证，响应可带已绑定客户视图 `Customer`，HTTP/gRPC 双协议） |
| `runtime/apis.go` | API 商城挂载：`Client.Apis` 字段 + `apisDoer` 适配器（未激活闸门，withSign=true 请求出口，幂等键经 context 传给传输层） |
| `runtime/plan.go` | 项目套餐运行面：在售目录 `PlansCatalog` + 套餐订单 `PlanOrderCreate` / `PlanOrderQuery` / `PlanOrderCancel` / `PlanOrderRows`（下单幂等键 = requestId、取消幂等键 = 订单号，未激活闸门 `ErrPlanNotActivated`，信封经 `apis/core.ParseEnvelope` 归一为 `*apis.Error`），HTTP/gRPC 双协议 |
| `config/` | 配置定义与 RuleSet 校验引擎（全系统唯一实现，licen-hub backend import 复用）：`ConfigRuleSet`/`ParseConfigRuleSet`/`ValidateConfigDefinition`/`ValidateConfigValue`/`ConfigValidationError`/`ConfigDefinitions`/`PushbackDiffStats` |
| `callback/` | 回调接收端 `CallbackHandler`（验签、防重放、幂等分发）+ 事件订阅器 `EventSubscriber`（水位推进，HTTP/gRPC 双传输） |
| `updater/` | 在线更新执行器 `Updater`（自更新 swap/unpack/restart/state，`EventUpdates()` 事件触发检查） |
| `admin/` | 管理面 AdminClient：`admin.go`（登录态、请求出口）/ `admin-response.go`（错误分层）/ `admin-types.go`（DTO）/ `apis-types.go`（API 商城 DTO）/ `admin-transport*.go`（HTTP/gRPC 传输）+ 15 个资源文件（`qualification.go`/`projects.go`/`instances.go`/`licenses.go`/`signingkeys.go`/`artifacts.go`/`versions.go`/`upgrade-records.go`/`projectmodules.go`/`saasmenus.go`/`saasfeatures.go`/`saasplans.go`/`saastenants.go`/`saasreview.go`/`apis.go`；`apis.go` 94 条商城受控路由 + 94 个 proto-less full method 常量（含法定节假日数据 11 条、行政区划代码数据 10 条），与平台 `ApisSpecs` 登记表三向对账见 `apis_reconcile_test.go`） |
| `apis/` | API 商城 typed 方法包（按能力子包分类）：根包 `Client{doer, IPLocate, Email, SignIn, Referral, Holiday, Region, Workday, USCC, IDCard, Postcode, Lunar, Country, Phone, SiteCheck, UAParse, OAuth}` + `New`（组装子资源）+ 跨能力方法 `Invoke`（通用兜底）/ `Usage`（只读对账）+ 共享件 re-export（`Receipt`/`Error`/业务码常量/`HTTPStatusByCode`/`ErrNotActivated`，别名自 `apis/core`）；`apis/core/` = 共享核心件（`Doer`/`Error`+17 业务码/`Receipt`/`ParseEnvelope` 唯一解析点/`ResolveRequestID` 幂等键助手，叶子包只依赖标准库）；`apis/iplocate/`、`apis/email/`、`apis/holiday/`、`apis/region/`、`apis/oauth/` 与 9 个扩展能力子包（`workday`/`uscc`/`idcard`/`postcode`/`lunar`/`country`/`phone`/`sitecheck`/`uaparse`）各自提供 Resource + 专属 DTO；只认 JSON，不 import runtime/proto |
| `proto/licence/v1/` / `proto/apis/v1/` | gRPC 权威契约与生成代码 + 协议矩阵（禁手改；apis 契约含 `ApisRuntimeService` 全量 38 个 RPC，含 20 个扩展能力 typed 方法与 3 个三方授权登录 RPC） |
