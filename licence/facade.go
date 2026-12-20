package licence

import (
	LicenceProtocol "github.com/inis-io/aide/licence/protocol"
	LicenceRuntime "github.com/inis-io/aide/licence/runtime"
)

// ============================= 协议常量与状态码（镜像 protocol 包） =============================

const (
	Algorithm               = LicenceProtocol.Algorithm
	BindingPolicySeats      = LicenceProtocol.BindingPolicySeats
	BindingPolicySingle     = LicenceProtocol.BindingPolicySingle
	EnvelopeVersion         = LicenceProtocol.EnvelopeVersion
	StatusClockTampered     = LicenceProtocol.StatusClockTampered
	StatusError             = LicenceProtocol.StatusError
	StatusExpired           = LicenceProtocol.StatusExpired
	StatusExpiring          = LicenceProtocol.StatusExpiring
	StatusFeatureNotAllowed = LicenceProtocol.StatusFeatureNotAllowed
	StatusGrace             = LicenceProtocol.StatusGrace
	StatusInstanceMismatch  = LicenceProtocol.StatusInstanceMismatch
	StatusLimitExceeded     = LicenceProtocol.StatusLimitExceeded
	StatusNotFound          = LicenceProtocol.StatusNotFound
	StatusRevoked           = LicenceProtocol.StatusRevoked
	StatusSeatLimitExceeded = LicenceProtocol.StatusSeatLimitExceeded
	StatusSeatReleased      = LicenceProtocol.StatusSeatReleased
	StatusSuspended         = LicenceProtocol.StatusSuspended
	StatusValid             = LicenceProtocol.StatusValid
	StatusVersionNotAllowed = LicenceProtocol.StatusVersionNotAllowed
	CapabilityPlanClockV1   = LicenceProtocol.CapabilityPlanClockV1
	MetadataCapabilities    = LicenceProtocol.MetadataCapabilities
)

// ============================= 信封、载荷与签发（镜像 protocol 包） =============================

type (
	Binding         = LicenceProtocol.Binding
	Envelope        = LicenceProtocol.Envelope
	KeysetEnvelope  = LicenceProtocol.KeysetEnvelope
	KeysetPayload   = LicenceProtocol.KeysetPayload
	KeysetPublicKey = LicenceProtocol.KeysetPublicKey
	LicenceClass    = LicenceProtocol.LicenceClass
	Payload         = LicenceProtocol.Payload
	PayloadPlan     = LicenceProtocol.PayloadPlan
	PayloadBasePlan = LicenceProtocol.PayloadBasePlan
)

var CompareVersion = LicenceProtocol.CompareVersion
var MarshalPayload = LicenceProtocol.MarshalPayload
var ParseEnvelope = LicenceProtocol.ParseEnvelope
var ParseKeyset = LicenceProtocol.ParseKeyset
var VerifyKeyset = LicenceProtocol.VerifyKeyset
var VersionInRange = LicenceProtocol.VersionInRange

var Licence = LicenceProtocol.Licence

// ============================= 客户端、传输与设备指纹（镜像 runtime 包） =============================

const (
	TransportGRPC = LicenceRuntime.TransportGRPC
	TransportHTTP = LicenceRuntime.TransportHTTP
)

type (
	Client                    = LicenceRuntime.Client
	CustomerUnbindInput       = LicenceRuntime.CustomerUnbindInput
	CustomerUnbindOptions     = LicenceRuntime.CustomerUnbindOptions
	CustomerUnbindDestination = LicenceRuntime.CustomerUnbindDestination
	CustomerUnbindChallenge   = LicenceRuntime.CustomerUnbindChallenge
	FingerprintProvider       = LicenceRuntime.FingerprintProvider
	GRPCOptions               = LicenceRuntime.GRPCOptions
	Options                   = LicenceRuntime.Options
	Store                     = LicenceRuntime.Store
	SubscribedEvent           = LicenceRuntime.SubscribedEvent
	Transport                 = LicenceRuntime.Transport
)

var FingerprintHash = LicenceRuntime.FingerprintHash
var LookupPublicKey = LicenceRuntime.LookupPublicKey
var New = LicenceRuntime.New
var NewGRPCConn = LicenceRuntime.NewGRPCConn

// ============================= 二进制完整性自校验（镜像 runtime 包） =============================

// 三态状态机：Unknown（无锚/未评估）与 OK 不拦截；Violation = 自哈希与平台签名发布物
// 不一致（疑似 patch），业务侧按无授权/免费版回落（fail-closed）。
const (
	BinaryIntegrityUnknown   = LicenceRuntime.BinaryIntegrityUnknown
	BinaryIntegrityOK        = LicenceRuntime.BinaryIntegrityOK
	BinaryIntegrityViolation = LicenceRuntime.BinaryIntegrityViolation
)

type BinaryIntegrityState = LicenceRuntime.BinaryIntegrityState

// ============================= SaaS 租户与菜单（镜像 runtime 包） =============================

type (
	SaasMenuImpactItem    = LicenceRuntime.SaasMenuImpactItem
	SaasMenuImpactReport  = LicenceRuntime.SaasMenuImpactReport
	SaasMenuWriteInput    = LicenceRuntime.SaasMenuWriteInput
	SaasMenuWriteResult   = LicenceRuntime.SaasMenuWriteResult
	SyncTenantMenusResult = LicenceRuntime.SyncTenantMenusResult
	TenantEnvelope        = LicenceRuntime.TenantEnvelope
	TenantInfo            = LicenceRuntime.TenantInfo
	TenantManifest        = LicenceRuntime.TenantManifest
	TenantManifests       = LicenceRuntime.TenantManifests
	TenantMenuSyncSkip    = LicenceRuntime.TenantMenuSyncSkip
	TenantPayload         = LicenceRuntime.TenantPayload
	TenantSearchItem      = LicenceRuntime.TenantSearchItem
	TenantValidateOptions = LicenceRuntime.TenantValidateOptions
)

var FilterManifestMenus = LicenceRuntime.FilterManifestMenus
var ParseTenantEnvelope = LicenceRuntime.ParseTenantEnvelope

// ============================= 平台配置同步（镜像 runtime 包） =============================

type (
	PlatformConfigEnvelope = LicenceRuntime.PlatformConfigEnvelope
	PlatformConfigGroup    = LicenceRuntime.PlatformConfigGroup
	PlatformConfigItem     = LicenceRuntime.PlatformConfigItem
	PlatformConfigPayload  = LicenceRuntime.PlatformConfigPayload
)

var ParsePlatformConfigEnvelope = LicenceRuntime.ParsePlatformConfigEnvelope

// ============================= 在线更新与发布清单（镜像 runtime 包） =============================

const (
	UpgradeDownloading = LicenceRuntime.UpgradeDownloading
	UpgradeFailed      = LicenceRuntime.UpgradeFailed
	UpgradeInstalling  = LicenceRuntime.UpgradeInstalling
	UpgradePending     = LicenceRuntime.UpgradePending
	UpgradeRolledBack  = LicenceRuntime.UpgradeRolledBack
	UpgradeSuccess     = LicenceRuntime.UpgradeSuccess
)

type (
	ArtifactPayload      = LicenceRuntime.ArtifactPayload
	Manifest             = LicenceRuntime.Manifest
	ManifestArtifact     = LicenceRuntime.ManifestArtifact
	ManifestMenu         = LicenceRuntime.ManifestMenu
	ManifestMenuRoute    = LicenceRuntime.ManifestMenuRoute
	ManifestPayload      = LicenceRuntime.ManifestPayload
	ManifestUpdatePolicy = LicenceRuntime.ManifestUpdatePolicy
	UpdateInfo           = LicenceRuntime.UpdateInfo
	UpgradeReport        = LicenceRuntime.UpgradeReport
)

var MarshalManifestPayload = LicenceRuntime.MarshalManifestPayload
var ParseManifest = LicenceRuntime.ParseManifest

// ============================= 装机自动申领（镜像 runtime 包） =============================

type (
	ProvisionError            = LicenceRuntime.ProvisionError
	ProvisionOptions          = LicenceRuntime.ProvisionOptions
	ProvisionResult           = LicenceRuntime.ProvisionResult
	CustomerView              = LicenceRuntime.CustomerView
	CustomerBindResult        = LicenceRuntime.CustomerBindResult
	CustomerBindPrepareResult = LicenceRuntime.CustomerBindPrepareResult
	ActivationConflictError   = LicenceRuntime.ActivationConflictError
	ActivationConflictPlan    = LicenceRuntime.ActivationConflictPlan
)

var ProvisionByPlan = LicenceRuntime.ProvisionByPlan

// ============================= projectNo-only 自动授权（镜像 runtime 包） =============================

var (
	// DefaultServerURL - 官方授权平台默认地址。
	DefaultServerURL = LicenceRuntime.DefaultServerURL
	// DefaultBootstrapPublicKeys - 官方 bootstrap 根公钥表。
	DefaultBootstrapPublicKeys = LicenceRuntime.DefaultBootstrapPublicKeys
	// AutoStart - 官方平台 projectNo-only 自动授权入口。
	AutoStart = LicenceRuntime.AutoStart
	// AutoStartWithOptions - 自定义平台自动授权入口。
	AutoStartWithOptions = LicenceRuntime.AutoStartWithOptions
)

type (
	AutoOptions = LicenceRuntime.AutoOptions
	AutoResult  = LicenceRuntime.AutoResult
)

// ============================= 配置回推与定义反推（镜像 runtime 包） =============================

type (
	PushbackDefinitionsError  = LicenceRuntime.PushbackDefinitionsError
	PushbackDefinitionsResult = LicenceRuntime.PushbackDefinitionsResult
	PushbackResult            = LicenceRuntime.PushbackResult
)

// ============================= 星链中枢（Star Hub，镜像 runtime 包） =============================

const (
	StarStatusActive      = LicenceRuntime.StarStatusActive
	StarStatusSuspended   = LicenceRuntime.StarStatusSuspended
	StarStatusLeft        = LicenceRuntime.StarStatusLeft
	StarStatsAccepted     = LicenceRuntime.StarStatsAccepted
	StarStatsQuarantined  = LicenceRuntime.StarStatsQuarantined
	StarContentTypeNote   = LicenceRuntime.StarContentTypeNote
	StarContentTypeMoment = LicenceRuntime.StarContentTypeMoment
	StarOutcomePending    = LicenceRuntime.StarOutcomePending
	StarOutcomeUpheld     = LicenceRuntime.StarOutcomeUpheld
	StarOutcomeRejected   = LicenceRuntime.StarOutcomeRejected
)

var ErrStarNotActivated = LicenceRuntime.ErrStarNotActivated

type (
	StarService                  = LicenceRuntime.StarService
	StarJoinInput                = LicenceRuntime.StarJoinInput
	StarJoinResult               = LicenceRuntime.StarJoinResult
	StarPeer                     = LicenceRuntime.StarPeer
	StarPeersResult              = LicenceRuntime.StarPeersResult
	StarHotIndexItem             = LicenceRuntime.StarHotIndexItem
	StarPushHotIndexInput        = LicenceRuntime.StarPushHotIndexInput
	StarPullGlobalHotInput       = LicenceRuntime.StarPullGlobalHotInput
	StarGlobalHotItem            = LicenceRuntime.StarGlobalHotItem
	StarContentItem              = LicenceRuntime.StarContentItem
	StarPushContentsInput        = LicenceRuntime.StarPushContentsInput
	StarPullGlobalContentsInput  = LicenceRuntime.StarPullGlobalContentsInput
	StarPullGlobalContentsResult = LicenceRuntime.StarPullGlobalContentsResult
	StarPullRouteSnapshotInput   = LicenceRuntime.StarPullRouteSnapshotInput
	StarPullRouteSnapshotResult  = LicenceRuntime.StarPullRouteSnapshotResult
	StarFetchContentInput        = LicenceRuntime.StarFetchContentInput
	StarContentStat              = LicenceRuntime.StarContentStat
	StarReportContentStatsInput  = LicenceRuntime.StarReportContentStatsInput
	StarSubmitContentReportInput = LicenceRuntime.StarSubmitContentReportInput
	StarContentReport            = LicenceRuntime.StarContentReport
	StarCreditPurchaseInput      = LicenceRuntime.StarCreditPurchaseInput
	StarCreditPurchaseResult     = LicenceRuntime.StarCreditPurchaseResult
	StarGrantOutInput            = LicenceRuntime.StarGrantOutInput
	StarGrantOutResult           = LicenceRuntime.StarGrantOutResult
	StarPromoteOrderCreateInput  = LicenceRuntime.StarPromoteOrderCreateInput
	StarPromoteOrderCreateResult = LicenceRuntime.StarPromoteOrderCreateResult
	StarPromoteOrderSettleInput  = LicenceRuntime.StarPromoteOrderSettleInput
	StarSettleBill               = LicenceRuntime.StarSettleBill
	StarSettleTargetLine         = LicenceRuntime.StarSettleTargetLine
	StarPromoteOrderCancelInput  = LicenceRuntime.StarPromoteOrderCancelInput
	StarPromoteOrderCancelResult = LicenceRuntime.StarPromoteOrderCancelResult
	StarReportPromoteStatsInput  = LicenceRuntime.StarReportPromoteStatsInput
	StarReportOutcomeInput       = LicenceRuntime.StarReportOutcomeInput
)

var ErrSuggestionNotActivated = LicenceRuntime.ErrSuggestionNotActivated

type (
	SuggestionService           = LicenceRuntime.SuggestionService
	SuggestionGroup             = LicenceRuntime.SuggestionGroup
	SuggestionTodoRef           = LicenceRuntime.SuggestionTodoRef
	SuggestionItem              = LicenceRuntime.SuggestionItem
	SuggestionImage             = LicenceRuntime.SuggestionImage
	SuggestionStatusLog         = LicenceRuntime.SuggestionStatusLog
	SuggestionDetail            = LicenceRuntime.SuggestionDetail
	SuggestionList              = LicenceRuntime.SuggestionList
	SuggestionComment           = LicenceRuntime.SuggestionComment
	SuggestionCommentList       = LicenceRuntime.SuggestionCommentList
	SuggestionVoteResult        = LicenceRuntime.SuggestionVoteResult
	SuggestionRoadmapSuggestion = LicenceRuntime.SuggestionRoadmapSuggestion
	SuggestionRoadmapTodo       = LicenceRuntime.SuggestionRoadmapTodo
	SuggestionRoadmap           = LicenceRuntime.SuggestionRoadmap
	SuggestionCreateInput       = LicenceRuntime.SuggestionCreateInput
	SuggestionCreateResult      = LicenceRuntime.SuggestionCreateResult
	SuggestionUpdateInput       = LicenceRuntime.SuggestionUpdateInput
	SuggestionListInput         = LicenceRuntime.SuggestionListInput
	SuggestionCommentInput      = LicenceRuntime.SuggestionCommentInput
	SuggestionCommentResult     = LicenceRuntime.SuggestionCommentResult
	SuggestionVoteInput         = LicenceRuntime.SuggestionVoteInput
	SuggestionMyListInput       = LicenceRuntime.SuggestionMyListInput
	SuggestionRoadmapInput      = LicenceRuntime.SuggestionRoadmapInput
	SuggestionUploadInput       = LicenceRuntime.SuggestionUploadInput
	SuggestionUploadResult      = LicenceRuntime.SuggestionUploadResult
)

// ============================= 实例指令通道（镜像 runtime 包） =============================

const (
	CommandActionRuntimeInfo     = LicenceRuntime.CommandActionRuntimeInfo
	CommandActionLicenseRefresh  = LicenceRuntime.CommandActionLicenseRefresh
	CommandActionConfigRefresh   = LicenceRuntime.CommandActionConfigRefresh
	CommandActionUpdateCheck     = LicenceRuntime.CommandActionUpdateCheck
	CommandActionThemeSync       = LicenceRuntime.CommandActionThemeSync
	CommandActionLicenseRevoke   = LicenceRuntime.CommandActionLicenseRevoke
	CommandActionUpdateApply     = LicenceRuntime.CommandActionUpdateApply
	CommandActionLogsCollect     = LicenceRuntime.CommandActionLogsCollect
	CommandActionMaintenanceMode = LicenceRuntime.CommandActionMaintenanceMode
	CommandActionCacheClear      = LicenceRuntime.CommandActionCacheClear
	CommandActionNoticePush      = LicenceRuntime.CommandActionNoticePush
	CommandActionRestart         = LicenceRuntime.CommandActionRestart

	CommandResultSuccess = LicenceRuntime.CommandResultSuccess
	CommandResultFailed  = LicenceRuntime.CommandResultFailed
)

type (
	CommandHandler = LicenceRuntime.CommandHandler
	CommandTask    = LicenceRuntime.CommandTask
)

// ============================= 项目套餐目录与订单（镜像 runtime 包） =============================

const (
	PlanBillingBuyout  = LicenceRuntime.PlanBillingBuyout
	PlanBillingMonthly = LicenceRuntime.PlanBillingMonthly
	PlanBillingYearly  = LicenceRuntime.PlanBillingYearly

	PlanOrderStatusPending   = LicenceRuntime.PlanOrderStatusPending
	PlanOrderStatusPaid      = LicenceRuntime.PlanOrderStatusPaid
	PlanOrderStatusCancelled = LicenceRuntime.PlanOrderStatusCancelled
	PlanOrderStatusClosed    = LicenceRuntime.PlanOrderStatusClosed

	PlanOrderTypePurchase = LicenceRuntime.PlanOrderTypePurchase
	PlanOrderTypeRenew    = LicenceRuntime.PlanOrderTypeRenew
	PlanOrderTypeUpgrade  = LicenceRuntime.PlanOrderTypeUpgrade
)

var ErrPlanNotActivated = LicenceRuntime.ErrPlanNotActivated

// ErrPlatformUnavailable - 授权平台暂不可用（网关返回非 JSON 响应，如 HTML 错误页）：可恢复故障。
var ErrPlatformUnavailable = LicenceRuntime.ErrPlatformUnavailable

type (
	PlanCatalogItem       = LicenceRuntime.PlanCatalogItem
	PlanCatalogOption     = LicenceRuntime.PlanCatalogOption
	PlanCurrentSnapshot   = LicenceRuntime.PlanCurrentSnapshot
	PlanBaseSnapshot      = LicenceRuntime.PlanBaseSnapshot
	PlanClockSnapshot     = LicenceRuntime.PlanClockSnapshot
	PlanOrder             = LicenceRuntime.PlanOrder
	PlanOrderCreateInput  = LicenceRuntime.PlanOrderCreateInput
	PlanOrderCreateResult = LicenceRuntime.PlanOrderCreateResult
	PlanOrderRowsResult   = LicenceRuntime.PlanOrderRowsResult
	PlansCatalogResult    = LicenceRuntime.PlansCatalogResult
)

// ---- 主题商城运行面（08 设计方案 §6.7） ----

var ErrThemeNotActivated = LicenceRuntime.ErrThemeNotActivated

type (
	ThemeCatalogItem       = LicenceRuntime.ThemeCatalogItem
	ThemeCatalogResult     = LicenceRuntime.ThemeCatalogResult
	ThemeTakeVersion       = LicenceRuntime.ThemeTakeVersion
	ThemeTakeResult        = LicenceRuntime.ThemeTakeResult
	ThemeInstalled         = LicenceRuntime.ThemeInstalled
	ThemeGrant             = LicenceRuntime.ThemeGrant
	ThemeSyncItem          = LicenceRuntime.ThemeSyncItem
	ThemeSyncInput         = LicenceRuntime.ThemeSyncInput
	ThemeSyncResult        = LicenceRuntime.ThemeSyncResult
	ThemeReportInput       = LicenceRuntime.ThemeReportInput
	ThemePackageTarget     = LicenceRuntime.ThemePackageTarget
	ThemePackage           = LicenceRuntime.ThemePackage
	ThemeOrder             = LicenceRuntime.ThemeOrder
	ThemeOrderCreateInput  = LicenceRuntime.ThemeOrderCreateInput
	ThemeOrderCreateResult = LicenceRuntime.ThemeOrderCreateResult
	ThemeOrderRowsResult   = LicenceRuntime.ThemeOrderRowsResult
)

const (
	ThemeStateOK                  = LicenceRuntime.ThemeStateOK
	ThemeStateEntitlementRequired = LicenceRuntime.ThemeStateEntitlementRequired
	ThemeStateRevoked             = LicenceRuntime.ThemeStateRevoked
	ThemeStateIncompatible        = LicenceRuntime.ThemeStateIncompatible
	ThemeStateNotFound            = LicenceRuntime.ThemeStateNotFound

	ThemeOrderStatusPending   = LicenceRuntime.ThemeOrderStatusPending
	ThemeOrderStatusPaid      = LicenceRuntime.ThemeOrderStatusPaid
	ThemeOrderStatusCancelled = LicenceRuntime.ThemeOrderStatusCancelled
	ThemeOrderStatusClosed    = LicenceRuntime.ThemeOrderStatusClosed
	ThemeOrderStatusRefunded  = LicenceRuntime.ThemeOrderStatusRefunded
)
