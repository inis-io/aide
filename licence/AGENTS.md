# AGENTS.md - Licence SDK 开发指南

> 本文件适用于 `github.com/inis-io/aide/licence` 独立 Go module。除本文件外，仍须遵守
> 上级 [`../AGENTS.md`](../AGENTS.md)；发生冲突时，以本文件中更具体的 licence 约束为准。

## 模块定位与当前状态

- 本目录是 Licen Hub 的 Go SDK，按职责拆为「门面根包 + 实现子包」：
  根包 = 纯门面（`doc.go` + `facade.go`，全部导出符号以别名镜像，无任何实现）；
  `runtime/` = 运行面 `Client` + `AutoStart` / `AutoStartWithOptions`（`auto.go`/`defaults.go`）+
  传输/指纹/安全存储/SaaS/在线更新/无 token 装机申领（`ProvisionByPlan`，支持一次性激活码
  `ActivationCode` 入座客户既有许可证席位）/账号绑定（`Client.CustomerBindPrepare` 预注册固定许可证、回跳地址与 state，门户只按 requestNo 确认；已绑定预注册返回 `CUSTOMER_BOUND + Customer`，不创建请求，供接入方自愈归属；`Client.CustomerBind` 消费门户授权票据，均为 activation-sign-v1 实例签名；`Client.CustomerUnbindOptions` 读取分级验证选项、`Client.CustomerUnbindChallenge` 按 email/sms 发码、`Client.CustomerUnbind` 以 `{Method,Code,ChallengeNo,Password}` 经 2FA/邮箱/短信/密码验证撤回套餐并释放席位）/激活码（仅未激活、未绑定的新实例首次申领入座；旧 `Client.ActivateByCode` 仅保留协议兼容，当前平台对 currentLicenseNo 一律拒绝且不消费码；首次缺指纹先挑战且不消费码，SDK 计算指纹后重试一次）/
  配置回推/套餐/实例指令；二进制完整性自校验（`integrity.go`：CheckUpdate 响应附带的当前版本
  签名清单 `currentManifest` 验签后与本机启动锚点 SHA-256 比对，三态状态机
  `BinaryIntegrity()`（unknown 无锚 fail-open / ok / violation 建议业务侧 fail-closed），
  锚点进程内只算一次避免在线更新换包窗口误判）；
  `protocol/` = 平台契约镜像层（信封/keyset/载荷/签发验签/状态码/版本范围/canonical 助手）；
  `admin/` = 管理面 `AdminClient`；`updater/` = 在线更新执行器；`callback/` = 回调接收端
  `CallbackHandler` + 事件订阅器 `EventSubscriber`（含事件常量）；`config/` = 配置定义与
  RuleSet 校验引擎；`apis/` = API 商城 typed 方法包（按能力子包分类：`Invoke`/`Usage` 跨能力
  方法在根包，`IPLocate`/`Email`/`Holiday`/`Region`、`Workday`/`USCC`/`IDCard`/`Postcode`/`Lunar`/
  `Country`/`Phone`/`SiteCheck`/`UAParse` 与 `OAuth`（三方授权登录中转）按能力子包挂载，见下）。
- 下游 `import licence "github.com/inis-io/aide/licence"` 零改动：门面别名对调用方透明
  （类型别名同一性、常量/函数签名全部保留）。模块内子包（admin/callback/updater）不经
  门面，直连 `runtime` 与 `protocol`。
- 本目录有独立 `go.mod`，不参与 aide 根模块的 `go build ./...`，必须在本目录单独构建测试。
- 依赖纪律：`runtime` 的 gRPC 传输层直接 import `google.golang.org/genproto/googleapis/rpc/errdetails`
  （apis 业务码取 `ErrorInfo.Reason`、闸门明细取 `Metadata`），故该模块位于 `require` 直接依赖块、
  不带 `// indirect` 标记**属正常，勿手动改回**；新增/移除直接 import 后在本目录执行 `go mod tidy` 归一。

## 目录结构与依赖方向

```text
licence/
├── doc.go + facade.go # 根包 licence：纯门面别名（客户项目接入的唯一必引包）
├── runtime/          # 运行面 Client、传输（HTTP/gRPC）、指纹、存储、SaaS、更新、装机申领、回推、套餐目录与订单
├── protocol/         # 平台契约镜像层（信封/签名/状态码/版本范围；licen-hub backend 直接 import）
├── admin/            # 管理面 AdminClient（admin.go + admin-types.go/apis-types.go + admin-transport*.go + 15 个资源文件）
├── updater/          # 在线更新执行器（自更新 swap/unpack/restart/state）
├── callback/         # 回调接收端 CallbackHandler + 事件订阅器 EventSubscriber
├── config/        # 配置定义与 RuleSet 校验引擎（licen-hub backend 共享复用的叶子包）
├── apis/             # API 商城 typed 方法包（按能力子包分类：core 共享件 + iplocate/email 能力子包；
│                     #   根包 Client 挂载能力子资源并 re-export 共享件，Invoke/Usage 跨能力方法留根包；
│                     #   llm/ 为 LLM 网关独立轻客户端——sk-key Bearer 认证不挂 lic.Apis，见下）
└── proto/            # gRPC 权威契约与生成代码（禁手改）
```

依赖方向铁律（改动后必须 `go list -deps` 复核）：

- 根包（门面）**只允许** import `runtime` 与 `protocol` 两个子包做别名，**禁止**新增任何实现；
- `runtime` → `protocol`（限定引用 `LicenceProtocol.X`，不再导出）、`config`、
  `apis`、`proto/licence/v1`；**禁止** import 根包 / `admin` / `updater` / `callback`；
- `protocol` 为叶子包：不 import 模块内任何包（契约镜像语义唯一权威）；
- `admin` / `updater` / `callback` → `runtime` + `protocol`（共享 `Transport`/`GRPCOptions`、
  验签纯函数、`ManifestArtifact`/`Upgrade*` 等运行面类型一律留 `runtime`）；
- `apis/core` / `config` / `apis/llm` 为叶子包，不 import 根包与 `runtime`。apis 面向自声明的
  `core.Doer` 窄接口编程，由 `runtime/apis.go` 的 `apisDoer` 适配器注入 `doRequest`
  （withSign=true）调用能力，未激活闸门返回 `apis.ErrNotActivated`；
  **apis 按能力子包分类**：共享核心件（`core.Doer`/`Error` + 17 业务码常量 + `ErrNotActivated`/
  `Receipt`/`ParseEnvelope` 唯一解析点/`ResolveRequestID` 幂等键助手）下沉 `apis/core`（只依赖
  标准库，打破根包 ↔ 子包依赖环）；每个能力一个子包（`apis/iplocate`/`apis/email`/`apis/holiday`/`apis/region`/`apis/oauth`……，包内
  `Resource` + 能力专属类型，共享件一律用 `apis/core`），根 `Client` 把能力 Resource 挂载为
  `lic.Apis` 同名字段（`lic.Apis.IPLocate.Query(ctx, ip)` / `lic.Apis.Email.Send(ctx, input)` / `lic.Apis.Holiday.Check(ctx, date)` /
  `lic.Apis.Region.Lookup(ctx, code)` / `lic.Apis.OAuth.Authorize(ctx, oauth.AuthorizeInput{…})`），
  共享件由根包以 type alias re-export（既有 `apis.Error`/`apis.Receipt`/`apis.Doer`/业务码/
  `ErrNotActivated`/`HTTPStatusByCode` 引用零改动），能力专属类型不 re-export；
  跨能力语义（`Invoke` 通用兜底 / `Usage` 只读对账）留根包；新增能力的落点与子包施工步骤见
  licen-hub `docs/plan/apis/08` 能力接入指南；
  **例外：`apis/llm`（LLM 统一网关客户端）不是能力子包、不挂 `lic.Apis`**——网关只认
  sk-key Bearer 认证（≠ 许可证签名 Doer），且调用方可能无许可证；形态为独立轻客户端
  `llm.NewClient(baseURL, apiKey, …)`（Chat/ChatStream/Models/Model + `*llm.Error` 错误归一），
  只依赖标准库、HTTP-only（SSE 不经 protobuf 信封，属 protocol-matrix.yaml 登记的
  双协议豁免行），设计依据 licen-hub `docs/plan/apis/10`；
  **API 商城全部能力已双协议 typed 落地（阶段 4；MailSend T23；Holiday/Region；2026-12 扩展 9 能力 20 动作；三方授权登录 OAuth 3 动作）**：typed 方法
  `Client.Apis.{Invoke, Usage, Account, Products, IPLocate.Query, Email.Send, Holiday.Check/Year, Region.Lookup/Children/Provinces/Search, Workday.Check/Next/Add/Diff, USCC.Validate/Parse, IDCard.Validate/Parse, Postcode.Lookup/Adcode/Search, Lunar.Convert/Day/Terms, Country.Lookup/Search/List, Phone.Lookup, SiteCheck.Check, UAParse.Parse, OAuth.Providers/Authorize/Exchange}`
  （`apis/` 只处理 JSON 与业务码，信封解析是唯一错误归一入口），gRPC 侧绑定在
  `runtime-transport-grpc.go` 的 `RoundTrip` switch（proto 响应 → 与 HTTP 同形信封；
  gRPC 错误经 `errdetails.ErrorInfo.Reason` 合成失败信封，取不到 Reason 时按 status 反查业务码）；
  调用级幂等键由 typed 方法生成/透传，经 context 传到传输层后放 `X-Request-Id` 头 /
  metadata `x-request-id`（`LicenceProtocol.MetadataRequestID`），**不进任何签名 canonical**；
  **自然过期与 API 商城解耦**：套餐五方法与事件订阅（`PullEvents`，续费/建议回执等事件通道不中断）
  接受 `EXPIRED`；授权过期仅限制套餐功能权益，API 商城全部能力（含 Account、Products、签到、推广、
  邮件代发、IP 定位、Invoke、Usage 与全部 typed 能力）在自然过期 `EXPIRED` 时同样放行，
  吊销/暂停/席位释放等非放行终态仍本地 fail-closed；
- `proto/licence/v1` 被各包引用，自身不 import 模块内任何包。
- **截至 2026-10-28，运行面与管理面现有全资源均已实现 HTTP + gRPC**（运行面含许可证、
  激活码入座（provision 激活码分支，`activation_code` 仅限未激活、未绑定的新实例匿名入座；
  旧 `Client.ActivateByCode` 仅保留协议兼容，当前平台对 currentLicenseNo 一律拒绝）、在线更新、
  SaaS 租户、平台配置、事件订阅与配置回推 `ConfigPushbackRuntimeService/Push`、实例指令通道
  `CommandRuntimeService/Pull|Report`——实例长轮询领取 + 执行回执，动作白名单
  `runtime_info`/`license_refresh`/`config_refresh`/`update_check`/`theme_sync`/`license_revoke`/
  `update_apply`/`logs_collect`/`maintenance_mode`/`cache_clear`/`notice_push`/`restart`
  （license_revoke 内置后置抹除本机凭证——回执发出后再 Reset，防签名材料丢失死循环；
  restart 内置转发 Options.RestartHandler；其余宿主侧动作经 CommandHandlers 注册），
  回执幂等 command_no 终态先入先赢；
  另有项目建议收集体系 `SuggestionRuntimeService`（13 RPC，含 client-streaming `UploadImage`；
  运行面凭证族与模糊 NotFound 同许可证口径，业务码含 GROUP_INVALID/TODO_INVALID/CONTENT_INVALID/
  EDIT_EXPIRED/STATUS_LOCKED/BLACKLISTED/RATE_LIMITED）、配置定义反推 `ConfigPushbackRuntimeService/PushDefinitions`（仅项目级，403 开关闸门 /
  400 errors 明细）与配置校验引擎 `config` 子包（全系统唯一实现，licen-hub backend import
  复用；`runtime` 包仅留 `Client` 方法薄壳））。**API 商城运行面 `ApisRuntimeService`（Invoke /
  IPLocate / MailSend / Usage / Products（API 产品目录与定价，只读无回执） / HolidayCheck / HolidayYear / RegionLookup / RegionChildren / RegionSearch；
  扩展能力 WorkdayCheck/Next/Add/Diff、USCCValidate/Parse、IDCardValidate/Parse、PostcodeLookup/Adcode/Search、
  LunarConvert/Day/Terms、CountryLookup/Search/List、PhoneLookup、SiteCheck、UAParse、OAuthProviders/OAuthAuthorize/OAuthExchange）已双协议落地（T17 契约 / T18 服务端 / T19 SDK 传输绑定；
  `MailSend` 邮件代发的契约 → licen-hub 服务端 → SDK typed 与双协议用例全链路随 T23 补齐——
  服务端固定能力 mail-send / 动作 send；声明计量数 = 剔除空白后的上送条数（去重前，上限 20）、
  实际计量数 = 去重后实际投递人数，正文原样投递不做模板替换；`HolidayCheck` / `HolidayYear`
  随 cn-holiday 法定节假日查询能力补齐 typed 全链路——服务端固定能力 cn-holiday / 动作 check|year；
  `RegionLookup` / `RegionChildren` / `RegionSearch` 随 cn-region 行政区划代码查询能力补齐 typed 全链路——服务端固定
  能力 cn-region / 动作 lookup|children|search、SDK 子包 `apis/region` 另带 `Provinces` 便捷方法与层级常量/`LevelName` 助手；`OAuthProviders` / `OAuthAuthorize` / `OAuthExchange` 随三方授权登录中转能力补齐 typed 全链路——服务端固定能力 oauth-login / 动作 providers|authorize|exchange，SDK 子包 `apis/oauth` 带 10 家渠道常量，第三方浏览器回调 `GET /api/v1/apis/oauth/callback` 为 HTTP-only 例外不进矩阵）**。
  **API 商城管理面 94 条受控路由（12 个 proto-less `Apis*AdminService`，含法定节假日数据 11 条、行政区划代码数据 10 条）同步双协议落地，SDK 侧入口为
  `admin.AdminClient.Apis`（`admin/apis.go` + `admin/apis-types.go`）：方法名与平台 `ApisSpecs.Method`
  逐字一致，gRPC 走 full method 常量 + `conn.Invoke`（无生成 stub），三向对账（SDK 方法 ↔ 传输层 case ↔
  平台登记表）由 `admin/apis_reconcile_test.go` 强制守护，穷尽 94 条路由的 HTTP 假平台与 gRPC bufconn 用例。**
  **区块内容互联 `StarContentService` 7 条 RPC（PushContents / PullGlobalContents / PullRouteSnapshot / FetchContent / ReportContentStats / SubmitContentReport / PullContentReports）已双协议落地**：统一 `note`/`moment` 快照，按实例 + 类型整批替换，卡片/正文/首屏评论 JSON 以 bytes 原样透传，聚合反馈按上报实例 + 内容 + 小时覆盖；内容级举报按举报实例内 `requestId` 幂等建单，源站与举报站只拉取本方相关记录及仲裁结果；`PullRouteSnapshot` 为路由表自描述分页快照（`page_token/page_size/known_digest` → `project_no/snapshot_digest/total/item_count/truncated/unchanged/items/next_page_token/pulled_at`，`unchanged` 时 `items=[]`，分页期间快照变化返回 `CONFLICT`，gRPC 逐字段白名单 `starRouteSnapshotMap` 在 `runtime/star_content_grpc.go`），`PullGlobalContents` 保留旧链路兼容；SDK 内容快照实现在 `runtime/star_content.go`，举报协议在 `runtime/star_content_report.go`，`ReportOutcomeRequest.content_type` 空值按 `note` 兼容。
  HTTP 保持默认值；gRPC 必须通过 `TransportGRPC` 显式选择，且不做跨协议自动回退。
- **授权与套餐双时钟**（`protocol/plan_clock.go` + `runtime/plan_clock.go`，`licence/v0.9.88` 起）：载荷末尾只追加 `PayloadPlan.Kind/ValidFrom/ValidUntil/GraceDays` 与 `Payload.BasePlan`；所有运行面请求声明 `x-licence-capabilities: plan-clock-v1`，未声明能力的旧客户端由平台渲染旧模型安全信封。`Client.PlanClock()` 分离实例状态与套餐状态并按签名标准版回落，`TrustedNow()` 以加密持久化的 `LastTrustedTime` 高水位防回拨；旧平台时间戳不得拉低既有校时偏移，明显回拨时 fail-closed（v0.9.90 回归）。目录 `currentPlan/lastPlan/basePlan` 在 HTTP/gRPC 同构，套餐到期 `currentPlan=nil`。
- canonical proto、生成代码和机器可读协议矩阵位于 `proto/licence/v1/`（许可证运行面/管理面）与
  `proto/apis/v1/`（API 商城运行面，生成走 `proto/generate.ps1`，WKT 导入经 `proto/wkt.go` 导出描述符集）；
  服务端共同消费这些契约，禁止在 Licen Hub 仓库复制第二份 proto。
- 跨项目落地方案见
  [`../../licen-hub/docs/md/Licence-SDK-HTTP与gRPC双协议跨项目落地方案.md`](../../licen-hub/docs/md/Licence-SDK-HTTP与gRPC双协议跨项目落地方案.md)。

## 权威契约与跨项目关系

- 运行面唯一权威契约：
  [`../../licen-hub/docs/md/许可证运行面接口契约.md`](../../licen-hub/docs/md/许可证运行面接口契约.md)。
- SDK 总体设计：
  [`../../licen-hub/docs/md/开发者SDK设计方案.md`](../../licen-hub/docs/md/开发者SDK设计方案.md)。
- 服务端实现位于兄弟仓库 `licen-hub/backend`。任何平台网络能力的新增、字段变更、鉴权变化、
  状态码变化或签名变化，均属于跨项目改动，必须同时核对服务端、SDK、契约文档和测试向量。
- 禁止凭经验发明路由、RPC、字段或状态语义；管理面以服务端实际 `GenRoute`、稳定权限码和
  数据范围规则为准，运行面以权威契约为准。

## HTTP + gRPC 双协议强制规则

### 覆盖范围

- 所有“SDK 客户端 → Licen Hub”平台能力都必须具备 HTTP 与 gRPC 两种实现，包括运行面、
  在线更新控制接口、SaaS 租户运行面、平台配置同步和管理面 `AdminClient` 资源能力。
- 新增或修改平台能力时，必须在同一个功能批次内同步完成：共享业务契约、HTTP 客户端适配、
  gRPC 客户端适配、Licen Hub HTTP/gRPC 服务端适配、协议一致性测试和文档。
- “同时支持”指 SDK 对同一公开方法提供可配置的传输实现；不是在一次业务调用中并发请求两种协议，
  也不得默认在写操作失败后跨协议自动重试。
- 以下能力不自动视为双协议缺口：更新清单中的对象存储/CDN 下载 URL、作为客户项目接收端的
  `CallbackHandler`。它们是外部文件传输或 webhook 协议，不是 SDK 到 Licen Hub 的同一 RPC。
  若新增类似例外，必须在设计文档和协议矩阵中明确原因，禁止静默只做 HTTP。

### 单一业务语义

- 业务状态机、权限、数据范围、参数校验、幂等、审计和数据库事务只能实现一次；HTTP 与 gRPC
  仅负责传输解析、元数据提取、错误映射和 DTO 转换，禁止复制两套业务逻辑。
- SDK 公共方法的返回值与副作用不得随传输协议变化。HTTP/gRPC 必须保持相同的状态判定、
  离线降级、滑动刷新、401 重登、分页、错误分层和回调时机。
- HTTP 是兼容默认值，gRPC 必须显式选择；未经单独设计，不实现按请求自动回退，避免非幂等操作
  因跨协议重试而重复执行。
- 每项能力必须进入可检查的协议矩阵，至少记录公开 SDK 方法、HTTP 方法与路径、gRPC full method、
  鉴权方式、权限码、数据域/操作、幂等性和错误映射。任一列缺失都不能视为功能完成。

### protobuf 与生成代码

- protobuf 契约采用版本化 package；字段号一经发布不得复用，删除字段必须 `reserved`，破坏性
  变更新开协议版本。生成的 `*.pb.go` / `*_grpc.pb.go` 禁止手改。
- canonical `.proto` 与生成配置必须只有一个权威来源，Licen Hub 服务端与本 SDK 共同消费；
  具体目录和生成流程以双协议落地方案为准。
- 许可证、租户、平台配置、更新清单等 Ed25519 签名信封必须以原始 JSON 字节在 protobuf `bytes`
  字段中传递。禁止转换为 protobuf message 后重新序列化验签，否则未知字段或字段顺序会破坏签名。
- gRPC 请求签名必须严格使用方案/契约规定的 full method、确定性 protobuf 字节、时间戳和 nonce；
  禁止沿用 HTTP path 拼凑或自行设计第二套签名内容。

### SDK 传输层

- 运行面与管理面分别定义最小传输接口，`Client` / `AdminClient` 只依赖接口，不直接依赖
  `http.Client` 或生成的 gRPC client。两种实现必须有编译期接口断言。
- `context.Context`、deadline、取消、TLS、连接关闭与错误 cause 必须贯穿传输层；gRPC 连接由客户端
  生命周期统一复用和关闭，禁止每次调用重新拨号。
- 生产 gRPC 必须使用 TLS；明文 h2c 仅允许显式配置在开发或受控内网环境使用。
- 大文件上传/带文件验签使用 gRPC client-streaming，禁止把完整文件读入单个 message；对象存储/CDN
  下载继续按更新清单 URL 下载并执行大小、SHA-256 与 release-key 校验。

## 签名与安全兼容

- `Payload`、`TenantPayload`、`ManifestPayload`、`ConfigPayload` 等签名载荷字段顺序即签名内容；
  新字段只允许追加，禁止插入、重排或改名。信封验签始终优先使用解析得到的 payload 原文字节。
- **载荷 v2 破坏性例外**：双轨菜单重构已获准清表重建，`TenantPayload.manifestVersion`
  在 v2 中更名为 `tenantManifestVersion`；这是无正式存量信封前的一次性例外，后续仍恢复只追加纪律。
- bootstrap-root / license-key / release-key 私钥永远不进入 SDK；SDK 只持公钥。动态模式由
  `BootstrapPublicKeys` 验 keyset，再从加锁快照取工作公钥；provision token 已删除且不得恢复。
  客户端 Ed25519 私钥、`activationToken`、业务信封与 keyset 只允许经 `Store` 保存，不出本机、不进日志。
- HTTP 现有签名 canonical 不得因 gRPC 上线而改变；gRPC 使用独立、明确版本化的 canonical，
  两种协议共用同一激活记录、公钥、token 与 nonce 防重放存储。
- 日志不得输出完整 token、JWT、私钥、请求签名和指纹；指纹最多记录前 8 位。
- **一次性码只过内存**：激活码（`ProvisionOptions/AutoOptions.ActivationCode`、`Client.ActivateByCode`）
  与账号绑定票据（`Client.CustomerBind`）短时效、单次使用，禁止落盘、写日志或进错误文案；
  激活失败按 `ACTIVATION_INVALID`、绑定失败按 `BIND_INVALID` 模糊文案透传；旧迁移请求只返回
  `MIGRATION_REMOVED`，不会建证或落入普通申领。旧 `Client.ActivateByCode` 仅保留协议兼容，
  当前平台对 currentLicenseNo 一律拒绝且不消费码，不再产生 ACTIVATION_CONFLICT 或同证成功路径。
- **解绑凭据边界**：`CustomerUnbindOptions` 只返回脱敏目的地；`CustomerUnbindChallenge` 的 email/sms 挑战仅存 SHA-256 哈希、10 分钟单次有效、错码 5 次失效；`CustomerUnbindInput` 的密码、验证码与挑战号只在内存和签名请求中传递，禁止落盘、写日志或进错误文案。HTTP/gRPC 均使用 activation-sign-v1，未激活或本地校验失败不得触网。

## 多机席位约定

- 信封载荷含 `bindingPolicy`（`single` 单机 / `seats` 多机席位）与 `seatLimit`（席位上限，
  single 固定 1）；历史无席位字段的信封按 `single`/1 缺省解释（`normalizePayload`），
  与平台签发端字节级镜像。
- 席位身份键是实例指纹哈希（平台 `license_seats` 登记键）：同机必须长期稳定、异机必须
  不同；克隆镜像/容器等因子雷同场景必须注入 `Options.Fingerprint` 或 `Provider` 区分。
- `Options.DeviceName` 仅供平台席位列表展示（缺省 `os.Hostname()`，去空格限长 128）；
  proto 契约为 `ActivateRequest.device_name`（上送）与 `RuntimeResponse.seat_no`（回填），
  HTTP 对应字段 `deviceName`/`seatNo`，双协议映射必须同时维护。
- `Options.SiteDomain` 是客户端部署站点标识（去空白限长 256，缺省为空、不取主机名），
  供平台实例/许可证列表识别客户站点；随 activate 与 validate 心跳双通道上送，
  proto 契约为 `ActivateRequest.site_domain` 与 `ValidateRequest.site_domain`（字段 7），
  HTTP 对应字段 `siteDomain`；平台落库 `deployment_instances.domain`，心跳非空才覆盖，
  双协议映射必须同时维护。
- `SEAT_LIMIT_EXCEEDED`（仅 activate 返回）与 `SEAT_RELEASED`（validate/current 返回）是
  非自动恢复终态：后台循环停摆（tick 特判），SDK 不自动重试/重激活。
- `SEAT_RELEASED` 处置红线：只清除信封与派生缓存（项目/平台配置快照、配置同步水位、
  租户信封缓存），**保留** activation token、客户端私钥（ClientSeed）、SeatNo、ActivationNo
  与状态文件（restore/persist 有对应特判，重启后稳定停在该状态）；恢复只走显式
  `Reactivate`（通知平台重新绑席）或 `Reset`（只清本机态，不通知平台释放席位）。
  validate/current 两条路径必须共用同一处置（`seatReleased()`），清理范围禁止分叉。
- 已知时滞语义：`SEAT_RELEASED` 经 updates/saas/config/events 通道到达时只 fail-closed
  返回错误、不回写 `client.state.Status`，授权状态收敛以 validate 循环为准（最长一个
  刷新周期）。

## 测试与协议一致性

- 纯业务/签名 golden 测试只维护一套；传输测试必须以同一组用例分别跑 HTTP `httptest` 与 gRPC
  `bufconn`，覆盖成功、参数错误、未认证、无权限、模糊 NotFound、业务状态、网络故障和超时。
- 每个新增 SDK 网络方法必须有 HTTP 与 gRPC 双实现测试；只有一侧通过时不得合并。
- 管理面必须验证 JWT、`auth_version`、稳定权限码、数据范围和审计在两种协议下结果一致；
  运行面必须验证 token、时间窗、nonce 防重放、Ed25519 请求签名和离线降级一致。
- protobuf 变更必须执行 lint、生成漂移检查和兼容检查；签名载荷变化必须同步运行跨仓库 golden 向量。
- 禁止联网单元测试；HTTP 使用 `httptest`，gRPC 使用 `bufconn` 或进程内测试服务器。

## 开发与验证命令

当前基线：

```bash
go build ./...
go vet ./...
go test ./...
```

涉及 gRPC 时还必须执行 protobuf lint/generate 漂移检查。若改动同时涉及
`licen-hub/backend`，还必须在该目录执行 `go build ./...`，并运行双协议契约/集成测试。

## 版本发布

- **major 红线（≤ v1）**：本 SDK 是 Go module，`v2` 起必须在 import path 追加 `/v2` 后缀、
  全局改引用路径，属破坏性大改。因此 **最大版本号上限为 v1**：永远停留在 `v0.x` / `v1.x`，
  禁止发布 `v2.0.0` 及以上版本。
- **minor 位不随意递增**：`v0.7.0` 中间的 `7`（minor）不得在普通功能迭代中累加。默认建议版本号
  一律为当前版本 **patch 位 `+0.0.1`**（如 `v0.7.0` → `v0.7.1`），把 minor 增速压到最低，
  避免版本号快速逼近 `v1.0.0` 后被迫进入 v2 大改。
- **minor / major 递增仅限用户主动明确要求**：除非用户明说跨版本（如 `+0.1.0`、`+1.0.0`），
  否则每次发 tag 一律在当前版本末位 `+0.0.1`，不自行跨版本——**破坏性更新也不例外**
  （本项目处于活跃开发期，破坏性变更不构成升 minor 的理由）；major 递增上限为 `1`
  （最多到 `v1.0.0`），严禁越级到 v2。
- 发 tag 前先 `git tag --list 'licence/v*'` 核对当前最新版本号，在末位 patch `+1` 后打 tag，
  不凭记忆猜版本号。

## 完成定义

一个面向 Licen Hub 的新增或变更能力，只有同时满足以下条件才算完成：

1. 共享业务语义与版本化契约已确定；
2. HTTP 与 gRPC 的服务端、SDK 适配均已实现；
3. 鉴权、权限、数据范围、错误、幂等与审计语义一致；
4. 双协议测试、proto 检查、Go 构建与安全检查全部通过；
5. README、API/契约文档和协议矩阵已同步更新。
