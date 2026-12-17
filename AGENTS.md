# AGENTS.md

> 本文件面向 AI 编码代理，介绍本项目的结构、约定与常用命令。阅读前无需任何项目背景知识。

## 项目概览

- 项目名称：`aide`，模块路径 `github.com/inis-io/aide`（见 `go.mod`）。
- 定位：一个 **Go 工具包（library，不是可执行应用）**，收录常用函数与通用服务封装，用于简化业务开发中的重复性工作。仓库根目录的 `main.go` 是空的占位文件（`func main() {}`），项目本身不产出可运行程序。
- 安装方式：`go get github.com/inis-io/aide`。
- Go 版本要求：`go 1.27.3`（`go.mod` 中声明）。

## 技术栈与主要依赖

纯 Go 实现，无 cgo、无前端、无代码生成。主要第三方依赖（均为 `go.mod` 直接依赖）：

- 配置/解析：`spf13/viper`、`spf13/cast`、`spf13/afero`、`json-iterator/go`
- 缓存：`redis/go-redis/v9`
- 日志：`go.uber.org/zap` + `natefinch/lumberjack.v2`（日志切割）
- 存储：`aliyun/aliyun-oss-go-sdk`（阿里云 OSS）、`tencentyun/cos-go-sdk-v5`（腾讯云 COS）
- 短信：`alibabacloud-go/dysmsapi-20170525`（阿里云）、`tencentcloud-sdk-go/sms`（腾讯云）、`gomail.v2`（邮件）
- 其他：`golang-jwt/jwt/v5`、`bwmarrin/snowflake`、`google/uuid`、`mholt/archives`、`fsnotify`

## 目录结构与模块划分

```
├── main.go      # 空占位 main，无实际逻辑
├── utils/       # 工具函数集合（36 个文件）：校验、加解密、JWT、日期、HTTP、文件、数组、掩码等（**嵌套独立模块** `github.com/inis-io/aide/utils`，依赖 ../dto）
├── dto/         # 数据传输对象：各服务的配置与响应结构体（JwtBody 等），纯 struct，无行为（**嵌套独立模块** `github.com/inis-io/aide/dto`，零依赖）
├── pushx/       # 消息推送：以接口模式封装短信 / 邮件验证码推送，注册表 + 链式调用，可扩展服务商（**嵌套独立模块**）
├── cachex/      # 缓存：以接口模式封装文件 / 内存 / Redis 缓存，注册表 + 链式调用，可扩展后端（**嵌套独立模块**）
├── storagex/    # 存储：以接口模式封装本地 / OSS / COS 文件存储，注册表 + 链式调用，可扩展后端（**嵌套独立模块**）
├── logx/        # 日志：zap + lumberjack 结构化日志，按级别分文件精确收录，单例 + 独立实例（**嵌套独立模块**）
├── taskx/       # 异步队列：统一 Engine + file / Redis 双 Broker，支持重试、租约、死信、周期任务与检视管理（**嵌套独立模块**，依赖 logx）
├── pay/         # 支付能力工厂（**嵌套独立模块** `github.com/inis-io/aide/pay`，有自己的 go.mod，不参与父模块 `go build ./...`）：支付协议 + 统一 Driver + 多网关 Pool，providers/ 内置支付宝 / 微信 V3 / PayPal 适配，约定详见 pay/AGENTS.md
├── licence/     # 授权平台 Go SDK（**嵌套独立模块** `github.com/inis-io/aide/licence`，有自己的 go.mod，不参与父模块 `go build ./...`）：根包 = 纯门面别名层（下游 `import licence` 零改动）；实现子包 `runtime/`（运行面客户端：激活/滑动刷新/请求签名/离线降级/权益闸门/指纹采集/加密存储 + 在线更新 + SaaS 租户 + 项目套餐目录与订单 + 实例指令通道）、`protocol/`（契约镜像：信封/签发验签/状态码/版本范围/canonical 助手）；另有 `admin/`（管理面 AdminClient）、`updater/`（自更新执行器）、`callback/`（回调接收 + 事件订阅）、`config/`（配置校验引擎，licen-hub backend 复用）、`apis/`（API 商城 typed 方法包，按能力子包分类：根包挂载 `lic.Apis.IPLocate.Query` / `Email.Send` / `Holiday.Check` / `Region.Lookup` / `OAuth.Providers/Authorize/Exchange` 及 `Workday`/`USCC`/`IDCard`/`Postcode`/`Lunar`/`Country`/`Phone`/`SiteCheck`/`UAParse` 能力子资源并 re-export 共享件，`Invoke`/`Usage` 跨能力方法留根包，共享核心件在 `apis/core`；另有 `apis/llm` LLM 网关独立轻客户端——sk-key Bearer 认证、不挂 `lic.Apis`、只依赖标准库）
├── openpay/     # inis-pay 开放平台商户 SDK（**嵌套独立模块** `github.com/inis-io/aide/openpay`，有自己的 go.mod，不参与父模块 `go build ./...`）：根目录只有门面入口 `openpay.go`（`Client` + 七个业务方法（含 `VerifyCredentials` 凭据验证探针）+ 全部类型别名/转发），实现分区 `types/`（零依赖模型与错误）+ `sign/`（公开签名器，与服务端 `utils.Md5.GenSign` 逐字节等价）+ `notify/`（Webhook 验签）+ `internal/transport/`（HTTP/gRPC 双链路，默认 gRPC，`WithTransportHTTP()` 切换）；`proto/openpay/merchant/v1/merchant.proto` 为契约唯一出处，生成桩提交入库，约定详见 openpay/AGENTS.md
└── ios/         # inis 对象存储平台 Go SDK（**嵌套独立模块** `github.com/inis-io/aide/ios`，有自己的 go.mod，不参与父模块 `go build ./...`）：一个模块覆盖控制面（密钥自检/桶管理/分享/回收站/用量/播放助手，HTTP+gRPC 双链路签名，默认 HTTP，`WithTransportGRPC()` 切换）与数据面（S3 兼容网关轻客户端，自实现 SigV4 + 分片上传/断点续传 + 批量删除/拷贝 + 桶配置族 + 事件通知配置 + STS + 预签名（含叠加查询参数签入）+ 图片处理链接拼装，纯标准库）；根目录只有门面入口 `ios.go`（`Client` + 控制面 14 方法 + 数据面 36 方法 + 全部类型别名/转发），实现分区 `types/`（零依赖模型与错误）+ `sign/`（公开控制面签名器）+ `notify/`（公开事件通知验签：ParseEvent/VerifyEvent，constant-time，验签无跳过开关）+ `internal/transport/`（控制面双链路）+ `internal/s3/`（数据面）；`proto/ios/open/v1/open.proto` 为控制面契约唯一出处，生成桩提交入库，`examples/fullchain` 为全链联调 demo、`examples/webhook` 为事件通知接收器 demo，约定详见 ios/AGENTS.md
```

> **模块拆分说明**：除空占位 `main.go` 外，`utils`/`dto`/`pushx`/`cachex`/`storagex`/`logx`/`taskx` 均为嵌套独立模块（各自有 `go.mod` 与 `AGENTS.md`）。子模块经 `replace` 引用本地路径：`utils` 引用 `../dto`；`pushx`/`cachex`/`storagex`/`logx` 引用 `../utils` 与 `../dto`；`taskx` 额外引用 `../logx`。修改子模块依赖时必须同步维护其 `go.mod` 的 `require` / `replace` 列表。子模块的 `AGENTS.md` 与根文件同构，变更对应包时优先阅读子目录的 `AGENTS.md`。

### utils 包约定

- 大部分能力以「无状态工具类」形式暴露：文件中声明 `var Is *IsClass` 这类**全局 nil 指针变量**，方法全部挂在指针接收者上但不解引用 `this`，因此 nil 接收者也能正常调用。调用方式如 `utils.Is.Empty(x)`、`utils.Hash.Sum32(s)`、`utils.Json.Encode(v)`。
- 现有全局工具类（部分）：`Is`、`Has`、`In`、`Hash`、`AES`、`RSA`、`Json`、`Date`、`Rand`、`File`、`Net`、`Get`、`Gen`、`Mask`、`Lang`、`Format`、`Struct`、`Mime`、`Parse`、`Unity`、`Identify`、`Version`。
- 需要携带状态的功能改用**构造函数 + 链式调用**：`utils.Http(...)`、`utils.Viper(...)`、`utils.NewFile(...)`、`utils.Env()`、`utils.NewFileCache(...)`。
- 新增工具方法时优先挂到已有工具类上，保持与现有文件一致的命名（文件名即能力名，如 `mask.go` 对应 `Mask`）。

### 子包门面约定

- `pushx` / `cachex` / `storagex` / `logx` / `taskx` 均有一对全局入口：**配置控制器单例**（`XxxInst`）+ **全局活动实例**（如 `cachex.Cache`、`logx.Log`、`taskx.Queue`）。
- 统一生命周期：包 `init()` 时以默认配置初始化；调用方通过 `XxxInst.Init(Config{...})` 注入配置；`ReloadIfChanged()` 依据配置 Hash 判断是否需要热重载；`normConfig()` 负责补齐默认值，保证不同接入方行为一致。热重载在单次临界区内原子替换全局实例，`logx` 额外对旧实例 `Close()` 释放文件句柄。

### cachex 包约定（缓存）

- 接口模式封装文件 / 内存 / Redis 缓存。**`Store` 接口是唯一扩展点**：`Has` / `Get` / `Set(key, value, expired)` / `Delete` / `Clear` 五个读写方法 + `Incr` / `IncrBy` / `Decr` / `SetNX` / `TTL` 五个原子方法（固定窗口增减计数、占位不续期、存活查询，返回 `error` 暴露后端故障，支撑安全限流与并发闸门等 fail-closed 场景）。内置驱动在 `cachex.go` 的 `registry` **变量初始化时登记**（不依赖文件 init 顺序）；外部驱动在自己包内 `init()` 中 `Register("名称", 工厂)` 注册，同名注册会覆盖先注册者。仓库内新增内置驱动：新建一个文件实现 `Store`，并在 `registry` 中登记一行。
- `Store` 契约：键由 `Driver` 层命名（`前缀-MD5前16位(key)`，64 位哈希降低碰撞；与 Sum32 时代的旧键不兼容，旧键随默认过期自然淘汰），驱动按原名持久化；`Set` 的 value 须可 JSON 序列化，**`expired <= 0` 表示永不过期**；`Get` 未命中或已过期返回 `nil`。
- `Driver` 是 `Store` 之上的链式包装（`Tag` / `Key` / `Expired` / `Has` / `Get` / `Set` / `Remember` / `Delete` / `DeleteByTag` / `Clear` / `Incr` / `IncrBy` / `Decr` / `SetNX` / `TTL`），**值语义**：每次链式调用返回副本，天然隔离上下文。**标签簿记统一收敛在 Driver 层**（标签列表键 `前缀-TAG-大写标签名`，成员列表永不过期；簿记读-改-写带**键控锁**，进程内并发安全），后端不感知标签，新后端接入即免费获得标签能力；`Incr`/`IncrBy`/`Decr`/`SetNX` 不参与标签簿记。`cachex.New("redis", config)` 创建独立实例，`Driver.Store()` 可取底层驱动做类型断言。
- 配置自包含在包内：`cachex.Config`（含 `file` / `memory` / `redis` 三组内置驱动配置，外部扩展驱动的自定义配置放 `Config.Options`）；`normConfig()` 补齐默认值（引擎名未注册时回退 `file`，默认前缀 `AIDE`、默认过期 7200 秒），`defaultContext()` 按引擎取对应分段的前缀与过期时间。
- 全局门面与其他子包同构：控制器单例 `cachex.Inst`（`Init` / `ReloadIfChanged`，`sync.RWMutex` 保护）+ 全局实例 `cachex.Cache`。驱动初始化失败时全局位用 `storeError` 占位，所有操作返回失败。
- 内置驱动文件：`file.go`（afero 文件缓存，落盘 `存储目录/键名.后缀` JSON，过期为秒级时间戳，**目录创建收敛在 `write` 内**（Set/Incr/IncrBy/Decr 首次写全新根目录自动建目录），**临时文件 + Rename 原子写入**，Windows 下 Rename 不允许覆盖会删目标重试，**后台 janitor 按 `File.SweepInterval`（默认 300 秒）定期清扫过期/损坏/残留临时文件**，实现 `io.Closer` 供门面热重载停止清扫器，可注入 `afero.NewMemMapFs` 测试）、`memory.go`（ristretto v2，`MaxCost` 语义 = 最大条目数，写路径 `Wait()` 同步可见）、`layered.go`（L1 内存 + L2 文件，cache-aside：读回源回灌、写权威层后失效 L1，重启不丢）、`redis.go`（go-redis，`Clear` 按前缀扫描删除，前缀为空时回退 `FlushDB`）。

### pushx 包约定（消息推送）

- 接口模式封装短信 / 邮件验证码推送。**`Sender` 接口是唯一扩展点**：只含 `Send(Message) (*Response, error)` 一个方法。内置驱动在 `pushx.go` 的 `registry` **变量初始化时登记**（不依赖文件 init 顺序）；外部驱动在自己包内 `init()` 中 `Register("名称", 工厂)` 注册，同名注册会覆盖先注册者（可借此替换内置实现）。仓库内新增内置驱动：新建一个文件实现 `Sender`，并在 `registry` 中登记一行。
- 各驱动只发自己通道，发送前校验目标类型（邮件驱动校验邮箱、短信驱动校验手机号），不合法立即报错；跨通道路由由 `Router` 统一负责（按 `utils.Identify.EmailOrPhone` 分发），驱动不做跨通道路由。
- `Driver` 是 `Sender` 之上的链式包装（`Target` / `Code` / `Len` / `Expired` / `Subject` / `Template` / `Param` / `SetMessage` / `Send`），**值语义**：每次链式调用返回副本，天然隔离上下文，无需 clone。`pushx.New("aliyun", config)` 创建独立实例。
- 模板与变量替换：调用方通过 `Message.Template` 或链式 `Template(...)` 自定义模板，占位符格式 `${变量名}`，统一由 **`Message.Render`** 渲染（内置变量：`${target}` `${code}` `${length}` `${expired}` `${subject}` `${nickname}` `${username}` `${title}` `${address}` `${year}`；未识别占位符保留原样）。**只有本地渲染的驱动（email / smsbao）支持自定义模板；阿里云、腾讯云为云端控制台模板，本地仅传模板 ID 与参数，`Template` 对其无效。** 新增本地渲染驱动时必须走 `Render`，不得自写替换 map。
- 自定义模板变量 `Message.Params`（链式 `Param(key, value)`）：本地渲染驱动在 `Render` 中以 `${键名}` 使用（覆盖顺序：内置变量 < Params < 驱动级 extra）；**阿里云**按键名合并进模板变量 JSON（默认含 `code` / `time`，同名覆盖）；**腾讯云**为位置参数，按数字键名（`"1"`、`"2"`...，对应云端模板 `{1}`、`{2}`）升序组装为参数数组，提供后完全接管（不再自动附带验证码）。参数组装逻辑收敛在 `aliYunTemplateParams` / `tencentTemplateParams` 纯函数中，便于测试。
- 配置与消息体自包含在包内：`pushx.Config`（含 `email` / `aliyun` / `tencent` / `smsbao` 四组内置驱动配置，外部扩展驱动的自定义配置放 `Config.Options`，key 为驱动名）、`pushx.Message` / `pushx.Response`；`normConfig()` 补齐默认值（引擎名未注册时回退 `email` / `aliyun`），`normMessage()` 统一验证码长度（6）、有效期（5 分钟）并在验证码为空时自动生成，**链式入口由 `Driver.Send` 统一调用**（内置驱动各自兜底，保证直接使用 Sender 的场景同样归一）。
- 全局门面与其他子包同构：控制器单例 `pushx.Inst`（`Init` / `ReloadIfChanged`，`sync.RWMutex` 保护）+ 全局实例 `pushx.Push`（链式智能路由）、`pushx.Email` / `pushx.SMS`（当前驱动）。驱动初始化失败时全局位用 `senderError` 占位，`Send` 时返回原始初始化错误。
- 内置驱动文件：`email.go`（gomail 邮件）、`aliyun.go`、`tencent.go`、`smsbao.go`；邮件 HTML 模板常量在 `template.go`（`TempEmailCode`）。

### storagex 包约定（存储）

- 接口模式封装本地 / OSS / COS 文件存储。**`Store` 接口是唯一扩展点**：只含 `Root` / `Domain` / `Put` / `List` / `MakeDir` / `Remove` / `Move` 七个方法，均带 `context.Context`。内置驱动在 `storagex.go` 的 `registry` **变量初始化时登记**（不依赖文件 init 顺序）；外部驱动在自己包内 `init()` 中 `Register("名称", 工厂)` 注册，同名注册会覆盖先注册者。仓库内新增内置驱动：新建一个文件实现 `Store`，并在 `registry` 中登记一行。
- `Store` 契约：所有方法的 key / dir / src / dst 均为**相对存储根**的路径（不含根目录名），由 Driver 层完成公开路径换算与路径穿越校验后传入，驱动按原名直接使用；`List` 返回条目只需填 `Name` / `IsDir` / `Size` / `ModTime`，`Path` / `Url` 由 Driver 层组装。
- `Driver` 是 `Store` 之上的链式包装（`Ctx` / `Dir` / `Name` / `Ext` / `Put` / `List` / `MakeDir` / `Remove` / `Move` / `Root`），**值语义**：每次链式调用返回副本，天然隔离上下文。**对象命名统一收敛在 Driver 层**（缺省目录 `年-月/日/`、缺省文件名 `毫秒时间戳-随机后缀` 防同毫秒撞名）；`Name` 统一 `path.Base` 去目录成分。`storagex.New("oss", config)` 创建独立实例，`Driver.Store()` 可取底层驱动做类型断言。
- 公开路径语义：根为 `store.Root()`（local 取根目录最后一段，如 `public/storage` → `/storage`；OSS/COS 为配置的 `Path`，如 `/AIDE`），`Put` 响应与 `List` 条目的 `Path` 带前导 `/`，`Url = Domain + Path`；`List` 的 `Prefix` 为 Driver 层页内过滤（云端分页场景命中数量可能少于 Limit）。
- **云驱动不自动建桶**：OSS/COS 的 Bucket 需预先创建，配置不完整（缺 AK/SK/Bucket 等）在工厂阶段直接报错，不做静默降级；初始化失败时全局位用 `storeError` 占位，所有操作返回原始初始化错误。
- 配置自包含在包内：`storagex.Config`（含 `local` / `oss` / `cos` 三组内置驱动配置，外部扩展驱动的自定义配置放 `Config.Options`）；`normConfig()` 补齐默认值（引擎名未注册时回退 `local`，本地根目录默认 `public/storage`、域名默认 `http://localhost:2000`）。
- 全局门面与其他子包同构：控制器单例 `storagex.Inst`（`Init` / `ReloadIfChanged`，`sync.RWMutex` 保护）+ 全局实例 `storagex.Storage`。
- 内置驱动文件：`local.go`（os 落盘，`List` 内存分页 Marker 为偏移量）、`oss.go`（aliyun-oss-go-sdk，云端 Marker 分页，目录为 `/` 结尾占位对象，Move 为复制后删源）、`cos.go`（cos-go-sdk-v5，同 OSS 语义）。

### logx 包约定（日志）

- 基于 zap + lumberjack 的结构化日志，**单 Logger + Tee Core**：`debug` / `info` / `warn` / `error` 四个级别文件**精确匹配收录**（error 档含 panic/fatal），日志不重复写盘，落盘结构 `根目录/日期/级别.log`；lumberjack 首次写入才创建文件，import 无副作用。
- `Logger` 方法：`Info` / `Warn` / `Error` / `Debug`（`msg` 为空回退级别名，字段传 `map[string]any`，多表按序合并覆盖、输出按键排序）；`With(map)` 派生带固定字段的子实例（原实例不受影响）；`Error` 自动附带堆栈；`Zap()` 暴露底层实例对接 zap 生态；`Sync()` 刷缓冲、`Close()` 刷缓冲并释放 lumberjack 文件句柄（热重载或退出前调用，**With 派生实例不持有句柄**，由原实例统一关闭）。
- 配置自包含在包内：`logx.Config` 零值即可用（`Disable` 零值 false 即启用，替代旧 `Enable` 的默认值推断 hack）；`normConfig()` 补齐默认值（`Root=runtime/logs`、`Level=debug`、`Size=10MB`、`Age=7天`、`Backups=20`）；`Console=true` 时彩色文本同步输出到 stdout；`Level` 控制最低写入级别（低于阈值的级别文件不创建）；`Disable=true` 构建 Nop Logger 零开销。
- caller 定位：`zap.AddCaller` + `AddCallerSkip(2)`（跳过 `write` 分发与级别方法两层包装，指向业务调用方）。
- 全局门面与其他子包同构：控制器单例 `logx.Inst`（`Init` / `ReloadIfChanged`，`sync.RWMutex` 保护）+ 全局实例 `logx.Log`；热重载原子替换后 `Close()` 旧实例释放句柄。`logx.New(config)` 创建独立实例。

### taskx 包约定（异步队列）

- `Broker` 是唯一扩展点，内置 `file` / `redis`，只提供原子存储原语；worker、加权队列、重试退避、超时、租约续期与回收、优雅退出均由唯一 `Engine` 编排，禁止在后端复制消费语义。
- `Driver` 提供值语义链式入队（`New` / `Queue` / `In` / `At` / `MaxRetry` / `Timeout` / `Deadline` / `Retention` / `Unique` / `TaskID` / `Enqueue`）与消费生命周期（`Handle` / `Use` / `Run` / `Shutdown`）。包级 `Queue` 是可调用函数门面，同时支持 `taskx.Queue("low")` 选项和 `taskx.Queue.New(...)` 链式入口。
- 投递保证为 at-least-once：认领即加租约，成功才 Ack，租约过期自动重投；Handler 必须业务幂等。TaskID 冲突返回 `ErrTaskIdConflict`，内容去重冲突返回 `ErrDuplicateTask`。失败钩子 `ErrorHandler` 在每次失败时触发（含重试中的失败），死信钩子 `ArchiveHandler` 仅在归档（重试耗尽进死信）成功后触发一次。
- file 后端用 afero 六状态目录、`O_EXCL` 锁与原子 Rename，默认根目录 `./runtime/queue`，推荐单进程且单队列千级以内；redis 后端用 LIST/ZSET/HASH + Lua 原子迁移，建议独立逻辑库，连接失败不静默降级。
- `Inspect` / `Manage` 提供计数、分页、重跑、删除与终态清空；`Scheduler` 只内置 `Every` 与 `NextFunc`，不自行解析 cron。全局门面为 `taskx.Inst` + `taskx.Queue`，热重载保留已注册 Handler/Middleware，并在替换前优雅关闭旧引擎。

### licence 包约定（licen-hub 授权平台 Go SDK）

> 面向接入方的使用教程见 [`licence/README.md`](licence/README.md)（材料清单、快速开始、在线更新、SaaS 租户、管理面、FAQ）。

- **子包划分**（2026 门面化重构）：根包 = 纯门面（`doc.go` + `facade.go`，全部导出符号以别名镜像，无实现）；`runtime/` = 运行面 Client + 传输/指纹/存储/SaaS/在线更新/装机自动申领（`ProvisionByPlan`）/配置回推/项目套餐目录与订单/实例指令通道（`command.go`：平台远程操作实例，长轮询领取 + 执行回执，内置动作白名单 `runtime_info`/`license_refresh`/`config_refresh`/`update_check`）；`protocol/` = 平台契约镜像层（信封/签发验签/状态码/版本范围/canonical 助手）；`admin/` 管理面 AdminClient、`updater/` 自更新执行器、`callback/` 回调接收端 + 事件订阅器、`config/` 配置校验引擎（叶子包，licen-hub backend 复用）、`apis/` API 商城 typed 方法包（按能力
  子包分类：`core/` 共享核心件 + `iplocate`/`email`/`holiday`/`region`/`oauth` 与 9 个扩展能力子包，根包挂载能力子资源并 re-export
  共享件，`Invoke`/`Usage` 跨能力方法留根包））。依赖方向：根包（门面）→ `runtime`/`protocol`；`runtime` → `protocol`/`config`/`apis`；`admin`/`updater`/`callback` → `runtime` + `protocol`，编译期保证无环；详见 `licence/AGENTS.md`。
- **纯函数层**（`protocol/` 包：`envelope.go` / `sign.go` / `licence.go` / `keyset.go`）：`Issue`、`VerifyRaw`、`ParseEnvelope`、`VerifyKeyset`、`GenerateKeyPair`、`Nonce`。`Payload` 与 `KeysetPayload` 字段顺序即签名内容，禁止插入或重排。
- **验签首选原文模式**：`ParseEnvelope` / `ParseKeyset` 返回载荷原始字节，`VerifyRaw` / `VerifyKeyset` 基于原文验签，兼容平台只追加的新字段。
- **projectNo-only 自动授权**（`runtime/` 包 `auto.go` / `defaults.go`）：官方只需 `AutoStart(ctx, projectNo, appVersion...)`；内置 `DefaultServerURL` 与 `DefaultBootstrapPublicKeys`。`auto.json` 仅存非机密元数据，首次才 provision；强制指纹自动挑战一次，返回已启动 `AutoResult`（`Client`，以及申领响应附带的 `Customer` 脱敏视图，恢复路径为 nil）。可选 `AutoOptions.ActivationCode`（一次性激活码，首次申领即入座客户既有许可证席位、不签发新证，仅首次申领生效，`auto.json` 已存在时静默忽略）；已激活实例经 `Client.ActivateByCode(ctx, code, confirmReplace)` 用一次性激活码换证入座（activation-sign-v1 签名 provision 分支；付费证冲突返回 `*ActivationConflictError` 且平台不消费码，确认后重发；同证幂等短路为 Reactivate；业务拒绝按 `ACTIVATION_INVALID` 透传；404 是唯一凭证终态锚点），经 `Client.CustomerBind(ctx, code)` 用门户授权票据绑定客户账号（activation-sign-v1 签名，绑定不改变席位或套餐）。迁移码入口已删除，旧迁移请求只返回 `MIGRATION_REMOVED`，换机/重装统一「门户解绑旧席位 → 新实例激活码入座」。`CustomerBindPrepare` 对已绑定证幂等返回 `CUSTOMER_BOUND + Customer`（`CustomerBindPrepareResult.Customer`），不创建 requestNo，供接入方自动同步脱敏归属。`Client.CustomerUnbindOptions` 按 2FA → 邮箱 → 短信 → 密码返回实际可用方式，`Client.CustomerUnbindChallenge(ctx, channel)` 只按指定 email/sms 发码，`Client.CustomerUnbind(ctx, CustomerUnbindInput{Method,Code,ChallengeNo,Password})` 经 activation-sign-v1 分级验证后释放席位并回退免费套餐，客户端随后重新激活；优先级只是默认选择，可显式切换。挑战仅存 SHA-256 哈希、10 分钟单次有效、错码 5 次失效，凭据只过内存且 HTTP/gRPC 语义一致。
- **运行面客户端**（`runtime/` 包 `client.go` / `transport.go`）：`Options.PublicKeys` 或 `BootstrapPublicKeys` 至少一种；动态模式必须提供 `ProjectNo`。候选 keyset 与业务信封全部通过才原子提交并加密持久化，所有验签点读取最新加锁快照。
- **在线更新**（`runtime/` 包 `update.go`）：`CheckUpdate` 使用动态或静态 release 公钥验证清单与发布物；空 `Version` 必须明确报「当前版本不能为空」，不得猜测或上报 0.0.0。
- **SaaS 租户**（`runtime/` 包 `saas.go`）：租户信封为原文验签，license-key 来自当前动态快照或静态 `Options.PublicKeys`。
- **状态码**（`protocol/` 包 `status.go`）与平台 `app/common/license-status.go` 逐一对应；`LocalStatus` 是离线本地时间维度判定（服务端判定的镜像）。
- **版本范围**（`protocol/` 包 `version-range.go`）与平台 `app/common/version-range.go` 语义逐一对应，改动必须双侧同步。
- **实例指纹**（`runtime/` 包 `fingerprint*.go`）：机器 ID + 系统 UUID + 主板序列号多因子加盐 SHA-256，按平台分文件采集（build tags），禁止单用 IP/MAC；`FingerprintProvider` 与 `Options.Fingerprint` 为注入/覆盖入口。
- **安全存储**（`runtime/` 包 `store.go`）：`Store` 接口 + 默认 AES-256-GCM 加密文件（密钥派生自 盐+指纹，权限 0600）；token、客户端私钥、信封缓存只允许经 `Store` 持久化。
- **测试**：`protocol/golden_test.go` 的 canonical/签名向量由平台签发端原样生成，是双仓库字节兼容的验收线——改 `Payload` 或序列化语义后必须重新生成向量（方法见 licen-hub `docs/md/开发者SDK设计方案.md`）；`runtime/client_test.go` 用 httptest 假平台做端到端（含请求验签镜像），禁止联网测试。

#### 管理面（AdminClient，`licence/admin` 子包）

- **定位**：面向商户自有运维系统/CI 的管理面 typed client（`admin/admin.go`/`admin/admin-response.go`/`admin/admin-types.go`），与运行面（根包 `Client`）协议完全不同——管理面是后台登录态接口，统一 `{code,msg,data}` 信封（HTTP 状态码恒为 200，业务结果看 code），路由统一 `/api/{table}/{key}`（GET 走 query，POST/PUT/DELETE 走 JSON body），与 licen-hub/backend 的 `GenRoute` 逐一对齐，禁止发明平台没有的路由。
- **登录态**（`admin/admin.go`）：`admin.NewAdmin(AdminOptions)` 创建（`Transport`/`GRPC` 复用 `runtime` 子包的 `LicenceRuntime.Transport`/`LicenceRuntime.GRPCOptions`）；`AdminOptions.ServerURL` 是平台 URI 唯一入口；账密登录（`POST /api/comm/sign-in`）换取 JWT，以 `Authorization: Bearer <token.value>` 携带；token 仅内存保管（`Token()`/`SetToken()` 供 CI 复用会话）；首次请求自动登录、令牌过期（毫秒）预判重登、业务 401 自动重登并重试一次。登录账密按平台现状以明文 JSON 上送（平台的 AES 加密上送通道未实现），依赖 HTTPS 保护；平台若开启「API 签名验证」（safety.api.sign）管理面客户端不支持。
- **错误分层**（`admin/admin-response.go`）：传输层（非 200 状态码）返回 `*HTTPError`，业务 code != 200 返回 `*APIError`（含 Code/Msg/Data，登录 2FA 闸门触发时 `Require2FA=true`），网络错误原样包装；分页结果用泛型 `Page[T]`（对应信封 data 内的 `{data,count,page}`）。
- **资源分文件**（均在 `admin/` 子包）：`projects.go` / `instances.go` / `licenses.go` / `qualification.go` / `signingkeys.go` / `artifacts.go` / `versions.go` / `upgrade-records.go` / `projectmodules.go` / `saasmenus.go` / `saasfeatures.go` / `saasplans.go` / `saastenants.go` / `saasreview.go` / `apis.go`（API 商城 94 条受控路由：市场/目录/订单/订阅/钱包/账务/监控 55 条 + LLM 统一网关渠道/观测/sk-key 17 条 + 调账用户选项 1 条 + 法定节假日数据 11 条 + 行政区划代码数据 10 条，DTO 独立在 `apis-types.go`），以 `client.Projects.Rows(ctx, ...)` 形式挂在 AdminClient 的资源组字段上；DTO（`admin/admin-types.go`）的 json tag 与平台模型/请求结构体逐一对齐（camelCase），查询数组参数按平台约定序列化为 `key[]=v` 重复键。SaaS 定义层只有 find/take 无 rows、套餐 update/status 用 POST、租户 subscribe/change 的 data 随审批路径有三种形态——以平台 GenRoute 实际为准，禁止套通用 CRUD 惯性。商城管理面是 proto-less gRPC 服务（12 个 `Apis*AdminService`），gRPC 侧经 full method 常量 + `conn.Invoke` 调用（无生成 stub），SDK 方法 ↔ 传输层 case ↔ 平台 `ApisSpecs` 登记表的三向对账由 `admin/apis_reconcile_test.go` 强制守护，禁止只改一侧。
- **测试**：httptest 假平台（`utils.Resp` 写信封保证结构一致），覆盖登录、自动带 token、过期/401 重登、错误分层、分页解析、公钥导出、发布物代验与 multipart 上传，禁止联网测试。

### openpay 包约定（inis-pay 开放平台商户 SDK）

> 面向商户的接入教程见 [`openpay/README.md`](openpay/README.md)，模块细节见 [`openpay/AGENTS.md`](openpay/AGENTS.md)。

- **双链路对称**：默认 gRPC（`/openpay.merchant.v1.MerchantService/*`），`openpay.WithTransportHTTP()` 一键切到 HTTP 开放端点；业务方法只组装强类型请求，签名器、默认值注入与错误模型两链路共用（实现都在 `openpay/internal/transport/`，新增能力须同时补 `httpRoutes` 与 `grpcOperations`，并同步 proto 契约）。
- **签名算法**与服务端 `utils.Md5.GenSign` 逐字节等价，但**不复用** `utils.Md5`（包级单例携带可变字段、并发不安全）：剔除 `sign` → 剔除「字符串形式为空」的值 → 键字典序拼 `k=v&...` → 追加 `&secret=<密钥>` → MD5 大写。注意数值 `0`/`false` 会参与签名（格式化 `"0"`/`"false"`），只有空串与 `nil` 被剔除；金额固定 `float64` + `FormatFloat(v,'f',-1,64)`（`12.30` → `"12.3"`）。
- **默认值先注入再签名**（服务端同样先按 `default` 标签注入后验签）：下单 `currency=CNY`/`expired=900`、转账 `currency=CNY`/`payeeType=ALIPAY_LOGON_ID`、收银 `scene=alipay`/`way=auto`/`genUrl=true`；默认值只写在 `types` 的 `Normalize()` 内，两条链路共用。
- **错误模型**：HTTP 状态恒 200（只看 `body.code`），`code!=200` → `*APIError{Code,Msg,Raw}`；gRPC `Unauthenticated` → `ErrInvalidSign`、其余 RPC 失败 → `ErrTransport`（文案带 `codes.Code`）、`OK + Envelope.code!=200` → `*APIError`。
- **端点不可自造**：`POST /api/trade/unity`、`GET /api/trade/query`、`GET /api/trade/unity`（公开端点，不签名、不带 mchId）、`POST /api/trans/send`、`GET /api/trans/query`、`GET /api/merchant/channels`。
- **分区与公开面**：根目录只有 `openpay.go` 一个入口（`Client`/`Option`/`NewClient`/`Close` + 七个业务方法（含 `VerifyCredentials` 凭据验证探针）+ 全部类型别名与函数转发），实现分区为 `types/`（零依赖模型与错误）、`sign/`（公开签名器）、`notify/`（公开 Webhook 验签）、`internal/transport/`（内部双链路）；依赖方向 `types ← sign ← notify ← internal/transport ← 根包`，禁止成环，`types` 不得导入其它子包。
- **契约与向量**：`openpay/proto/openpay/merchant/v1/merchant.proto` 是契约唯一出处，生成桩（`proto/gen/`，包名 `merchantv1`）提交入库，商户免 protoc；`openpay/sign/sign_test.go` 的 `golden*` 常量由 `utils.Md5.GenSign` 实测生成（`notify/notify_test.go` 另有报文向量，生成方法见 `openpay/AGENTS.md`「签名黄金向量」），改动签名逻辑必须重新生成。
- **安全**：`secret` 仅在内存参与签名，不落盘、不写日志、不进错误文案；Webhook 验签无跳过开关，README 强调「先验签 → 幂等落库 → 应答纯文本 `success`」。

### ios 包约定（inis 对象存储平台 Go SDK）

> 面向接入方的使用教程见 [`ios/README.md`](ios/README.md)，模块细节见 [`ios/AGENTS.md`](ios/AGENTS.md)。

- **双平面单模块**：控制面（密钥自检 / 桶管理 / 分享 / 回收站 / 用量 / 播放助手，14 方法）走 HTTP+gRPC 双链路签名（默认 HTTP 开放端点，`ios.WithTransportGRPC()` 切到 `/ios.open.v1.OpenService/*`）；数据面（桶与对象读写删列、分片上传、断点续传、批量与拷贝、桶配置族、事件通知配置、STS、预签名，36 方法）直连平台 S3 兼容网关，与链路选择无关。
- **控制面签名算法**与服务端 `utils.Md5.GenSign` 逐字节等价，但**不复用** `utils.Md5`（包级单例携带可变字段、并发不安全）：剔除 `sign` → 剔除「字符串形式为空」的值 → 键字典序拼 `k=v&...` → 追加 `&secret=<密钥>` → MD5 大写。数值 `0`/`false` 参与签名（格式化 `"0"`/`"false"`），只有空串与 `nil` 被剔除；gRPC 签名参数集固定 `protojson.MarshalOptions{EmitUnpopulated: true}`，服务端拦截器同参数集。
- **默认值先注入再签名**：`ShareCreateRequest.Expires<0→0`、`RecycleListRequest.Page=1/Limit=20`；默认值只写在 `types` 的 `Normalize()` 内，两条链路共用。
- **错误模型**：控制面 HTTP 状态恒 200（只看 `body.code`），`code!=200` → `*APIError{Code,Msg,Raw}`；gRPC `Unauthenticated` → `ErrInvalidSign`、其余 RPC 失败 → `ErrTransport`、`OK + Envelope.code!=200` → `*APIError`；数据面 S3 XML 错误体解为 `*S3Error`（`IsNotFound` 等助手），哨兵错误与 `types` 同源（平面无关的 `errors.Is` 判定）。
- **控制面 14 端点不可自造**（`/api/open-accesskey/info`、`/api/open-bucket/list|empty`、`/api/open-share/create|list|remove`、`/api/open-object/recycle|restore|purge|clear|play-info`、`/api/open-usage/overview|buckets|egress-trend`），全部必签，gRPC metadata 键 `x-ios-sign`。
- **数据面约定**：SigV4 + `UNSIGNED-PAYLOAD`（流式直通，完整性靠流式 MD5 与 ETag 回核）；所有 `x-amz-*` 头（含 `x-amz-meta-*` / `x-amz-copy-source`）按小写字典序纳入 `SignedHeaders` 与 canonical headers（平台网关拒绝未签名的 `x-amz-*` 头）；`x-amz-meta-*` 键统一小写；`Upload` 分片编排「顺序读片 + 有界并发 + 失败自动 Abort」（阈值默认 8MB、并发默认 4）；`ResumeUpload` 复用同键进行中会话、已传分片按布局对齐本地跳过（Seek 优先否则读丢弃）、布局不一致报错且保留现场；`DeleteObjects` 超千自动分批、单键失败不阻断；`CopyObject` 源按「源桶/源键」原形态拼接不编码；桶配置族（CORS/Versioning/Lifecycle）PUT 整体覆盖、未配置读返回 S3 错误码（Versioning 为空串）；事件通知配置（`GetBucketNotification`/`PutBucketNotification`/`DeleteBucketNotification`）整组替换 0-100 条、空列表 = 清除（AWS 无独立 Delete）、未配置读返回空列表不 404、回读含服务端生成的 Id 与 Secret（限属主签名端点）、事件名仅 `s3:ObjectCreated:*` / `s3:ObjectRemoved:*` 两个常量；STS `GetSessionToken` 缺省 3600 秒钳制 [900, 43200]、临时凭证禁再签发且仅数据面可用；预签名本地产链零往返、硬上限 7 天，`PresignGetObjectWith` 可把额外查询参数（如网关图片处理串 `x-inis-process`）签入 canonical query（私有桶 blur-up 双 URL 必须走它，事后拼接会破坏签名），`ImageProcessURL` 纯本地拼公开桶处理链接零往返；数据面不套整体超时。
- **事件通知投递契约**：平台 Webhook 投递 `POST application/json`，头 `X-Inis-Event`（事件名）/ `X-Inis-Signature`（hex HMAC-SHA256(body, Secret)，小写）/ `X-Inis-Delivery`（投递号，同一逻辑投递重试间稳定，幂等键）；at-least-once（退避 1s/4s 最多 3 次，2xx 即成功）。`notify` 子包 `ParseEvent` 先验签后解析（密钥空 → `ErrInvalidRequest`，验签失败 → `ErrInvalidSign`，载荷非法 JSON → 普通错误），`VerifyEvent` constant-time 比对；**验签无跳过开关**，接收方纪律：先验签 → 按投递号幂等 → 先落库再 2xx。
- **分区与公开面**：根目录只有 `ios.go` 一个入口（`Client`/`Option`/`NewClient`/`Close` + 控制面 14 方法 + 数据面 36 方法 + 全部类型别名与函数转发），实现分区为 `types/`（零依赖模型与错误）、`sign/`（公开控制面签名器）、`notify/`（公开事件通知验签）、`internal/transport/`（控制面双链路）、`internal/s3/`（数据面，纯标准库）；依赖方向 `types ← sign ← internal/transport ← 根包`、`notify（types） ← 根包`、`internal/s3 ← 根包`，禁止成环，`types` 不得导入其它子包（s3 仅引用 `types` 哨兵错误一项例外）。
- **契约与向量**：`ios/proto/ios/open/v1/open.proto` 是控制面契约唯一出处，生成桩（`proto/gen/`，包名 `openv1`）提交入库，接入方免 protoc；`ios/sign/sign_test.go` 的 `golden*` 常量由 `utils.Md5.GenSign` 实测生成（密钥 `INIS-TEST-SECRET-0123456789abcdef`），`internal/s3/signv4_test.go` 锚定 AWS 官方 SigV4 向量，`notify/notify_test.go` 的 `golden*` 常量按服务端 `dispatcher` 同算法（hex HMAC-SHA256(body, secret)）实测生成；改动签名/验签逻辑必须重新生成。
- **安全**：`secret` 仅在内存参与签名，不落盘、不写日志、不进错误文案；控制面时间窗 ±15 分钟由平台判定，SDK 不做本地预检。

## 构建与测试命令

无 Makefile、无 CI 配置（仓库中没有 `.github/`），直接使用 Go 工具链：

```bash
go build ./...    # 编译全部包（不含各嵌套独立模块）
go vet ./...      # 静态检查
go test ./...     # 运行全部测试
cd dto && go build ./... && go vet ./... && go test ./...     # dto 模块单独执行
cd utils && go build ./... && go vet ./... && go test ./...   # utils 模块单独执行
cd pushx && go build ./... && go vet ./... && go test ./...   # pushx 模块单独执行
cd cachex && go build ./... && go vet ./... && go test ./...  # cachex 模块单独执行
cd storagex && go build ./... && go vet ./... && go test ./... # storagex 模块单独执行
cd logx && go build ./... && go vet ./... && go test ./...    # logx 模块单独执行
cd taskx && go build ./... && go vet ./... && go test ./...   # taskx 模块单独执行
cd licence && go build ./... && go vet ./... && go test ./...   # licence 模块单独执行
cd pay && go build ./... && go vet ./... && go test ./...       # pay 模块单独执行
cd openpay && go build ./... && go vet ./... && go test ./...   # openpay 模块单独执行
cd ios && go build ./... && go vet ./... && go test ./...       # ios 模块单独执行
```

> 一次性验证全部模块可依次执行上表命令；子模块的 `go.sum` 因 `replace` 指向本地路径，首次构建会自动补齐。

当前有测试的包：`licence` 模块各包（`runtime`：httptest 假平台端到端激活与刷新、请求验签、离线降级、加密存储、在线更新、SaaS 租户；`protocol`：golden 字节向量、签发/验签/防篡改、版本范围与本地状态判定；`admin`：管理面登录/401 重登/错误分层/分页/公钥导出/发布物代验与上传；`callback`/`updater`/`proto/licence/v1` 协议矩阵自检）、`pay`（核心校验/观测链路/DedupeKey 派生/注册表一致性/Pool，支付宝与微信用假 sdkClient、PayPal 用假 HTTP Transport、支付宝通知用真实 RSA2 自签 fixture，禁止联网）、`pushx`（注册表、链式实例、配置/消息体归一化、模板渲染、云端参数组装、智能路由、控制器热重载，用假驱动避免联网）、`cachex`（注册表、链式实例、配置归一化、过期解析、标签簿记、标签并发簿记回归、文件驱动内存文件系统实测、全新根目录首次原子方法回归（真实 OsFs 多级目录）、memory 驱动实测（读写/类型保留/TTL 三态/过期/Close）、layered 分层驱动实测（回源回灌/写失效一致性/重启恢复/计数连续）、file 与 memory 分段锁并发回归（同键串行、异键不错串、增减配平与不平衡累加）、控制器热重载（含关闭旧 memory/layered 实例）、原子方法 Incr/IncrBy/Decr/SetNX/TTL——Driver 透传、file 固定窗口与并发自增、增减配平并发回归、redis 经 miniredis 实测 Lua 路径、storeError 错误透传）、`storagex`（注册表、链式值语义、配置归一化、上传命名与响应组装、公开路径换算与穿越防护、列目录过滤、本地驱动临时目录全流程实测、控制器热重载，用假驱动避免联网）、`logx`（配置归一化、级别文件精确收录、最低级别阈值、Disable、With 派生、caller 定位、控制器热重载，临时目录真实落盘验证）与 `taskx`（file/redis Broker 契约、并发排他认领、状态搬运、租约、去重、引擎重试与 panic、死信归档钩子、优雅退出、Scheduler、Inspect/Manage；Redis 用 miniredis，禁止联网测试）与 `openpay`（签名黄金向量 12 组 + 独立复算实现交叉校验、httptest 假平台覆盖 6 个操作的端点/默认值/签名/错误分层、bufconn 内存 gRPC 覆盖 metadata 验签与 Unauthenticated/APIError 映射、双链路同请求同签名一致性、Webhook 验签与字段篡改、Client 默认链路与选项，禁止联网）与 `ios`（控制面签名黄金向量 17 组 + 独立复算交叉校验、httptest 假平台与 bufconn 内存 gRPC 双链路覆盖端点/默认值/签名/错误分层、双链路同请求同签名一致性、SigV4 锚定 AWS 官方向量、内存假 S3 网关覆盖桶/对象/分片/预签名与 XML 错误解析、P2 扩展假网关覆盖批量删除（含超千分批）/拷贝/会话列表/断点续传（跳过断言与布局不一致）/桶配置族读写删/STS（有效期钳制与临时凭证全链路签名）、P3 事件通知配置族假网关覆盖（未配置空列表不 404/写入回读含生成 Id 与 Secret/整组替换/清除回归）、notify 验签黄金向量与拒绝矩阵（篡改/缺头/坏密钥/坏 JSON 分层）、Client 默认链路与端点派生，禁止联网）。测试函数以 `Test` 开头、注释说明意图，使用标准库 `testing`。上述命令在 Go 1.27.3（windows/amd64）下均已验证通过。

## 代码风格指南

- 注释与文档一律使用**中文**；导出的类型、函数、方法必须有注释。
- 注释格式：行首 `// 名称 - 简述`；复杂方法使用块注释标注参数与示例：

  ```go
  // Compare - 版本号比对
  /**
   * @param v1 string - 小版本号
   * @return int - 0: 相等，1: v1 < v2，-1: v1 > v2
   * @example：
   * 	utils.Version.Compare("1.2.0", "1.0.0") // 1
   */
  ```
- 结构体字段逐行写中文注释；各包文件内用 `====...==== 模块名 - 开始/结束 ====...====` 分隔带划分功能区块。
- 方法接收者统一命名为 `this`（不用 `s`、`c` 等缩写）。
- 类型转换统一用 `github.com/spf13/cast`（`cast.ToString` 等），判空统一用 `utils.Is.Empty(...)`，不要手写零值判断。
- 错误处理风格：工具方法多返回带 `Error error` 字段的响应结构体（如 `StorageResp`、`ViperResponse`），而不是多返回值抛错；调用方检查 `.Error`。
- 并发：门面控制器用 `sync.RWMutex` 保护配置读写；链式操作通过值语义副本隔离参数，避免修改共享实例。

## 测试说明

- 测试与源码同包、同目录，文件名 `*_test.go`，使用标准库 `testing`，无第三方断言框架。
- 目前测试覆盖 `licence`、`pushx`、`cachex`、`storagex`、`logx` 与 `taskx` 包。在 `utils` 及各子包中新增可脱离外部服务运行的逻辑时，应补充同类单元测试；依赖外部凭据的能力不要做联网测试。

## 安全注意事项

- **凭据不入库**：OSS/COS 的 AccessKey、Secret 通过 `storagex.Config` 注入，Redis 凭据通过 `cachex.Config` 注入，短信/邮件推送凭据通过 `pushx.Config` 注入，全部在运行时由调用方传入，仓库中不得硬编码任何真实密钥。
- **路径穿越防护**：存储层的公开路径必须经过 `storagex` 包内 `cleanDir` / `splitPublicPath` 清理（`cleanDir` 显式拒绝 `..` 段，`splitPublicPath` 拒绝越出存储根），文件名用 `path.Base` 去除目录成分；三类校验统一收敛在 Driver 层，改动存储路径逻辑时不得绕过。
- **许可证签名兼容**：见上文 licence 包约定——`Payload` 字段只许追加，签名算法固定 Ed25519，信封版本号 `EnvelopeVersion = 1`。
- **日志脱敏**：`utils.Mask` 提供手机号/邮箱/身份证等脱敏能力，输出含个人信息的内容到日志前应使用它。
- 本地存储默认落在 `public/storage/`、文件缓存落在 `./runtime/cache/`，这些是运行时产物目录，不要把用户文件提交进仓库。

## 其他说明

- `README.md` 引用的 `./document/README.md` 文档目录当前**不存在**于仓库中，属已知的文档缺失。
- **发布 tag 必须保持 `v1.9.x` 线**（如 `v1.9.24`）：模块路径为 `github.com/inis-io/aide`、无 `/v2` 后缀，`v2.x` tag 与 Go 模块语义化导入版本规则不兼容；仓库中残留的 `v2` / `v2.0.0` / `v2.0.1` tag 不可使用，不要在 `v2.x` 上继续递增。
- **版本号递增默认 `+0.0.1`**：除非用户主动要求跨版本（如 `+0.1.0`、`+1.0.0`），否则每次发 tag 一律在当前版本末位 `+0.0.1`（patch 位），不自行跨版本。
- `.gitignore` 已忽略 IDE 目录（`.idea`、`.vscode`）与编译产物；项目无 vendor 目录，依赖由 Go modules 管理。

## AI 编程规范

- 以瞎猜接口为耻，以认真查询为荣。
- 以模糊执行为耻，以寻求确认为荣。
- 以臆想业务为耻，以人类确认为荣。
- 以创造接口为耻，以复用现有为荣。
- 以跳过验证为耻，以主动测试为荣。
- 以破坏架构为耻，以遵循规范为荣。
- 以假装理解为耻，以诚实无知为荣。
- 以盲目修改为耻，以谨慎重构为荣。

## 全局项目设定

- 文件编码：UTF-8
- 注释语言：中文
- 提交信息与 tag 注解：一律使用中文，**包括类型前缀**（`新功能/修复/文档/测试/构建/性能/重构/样式/杂务/回滚`，作用域标识符保留英文，如 `修复(licence): …`），**这是硬性要求**
- 时区：UTC+8（北京时间）
- local：简体中文
- 每次输出内容前，必须先问候：`🚀 你好，兔子！`
- 项目处于活跃开发期，允许 Breaking Changes。一切以清晰、一致、可维护的设计为准，不为了兼容旧写法牺牲代码质量。
