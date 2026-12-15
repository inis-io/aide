package types

// ============================= 播放助手 - 开始 =============================

// HLS 转码状态（PlayInfo.Hls.Status 取值；非 ready 一律用 Mp4 兜底）
const (
	// HlsStatusOff - 未开启/未转码（直接用 Mp4 直链）
	HlsStatusOff = "off"
	// HlsStatusPending - 转码排队中
	HlsStatusPending = "pending"
	// HlsStatusProcessing - 转码中
	HlsStatusProcessing = "processing"
	// HlsStatusReady - 已就绪（MasterURL/Variants 可用）
	HlsStatusReady = "ready"
	// HlsStatusFailed - 转码失败（冷却期内不自动重投）
	HlsStatusFailed = "failed"
)

// PlayPreferHls - 播放偏好：HLS 未就绪时补投懒触发转码（仅持凭证调用方生效，匿名播放不触发）
const PlayPreferHls = "hls"

// PlayInfoRequest - 播放助手请求
type PlayInfoRequest struct {
	// Bucket - 桶名（必填，限调用方本人）
	Bucket string `json:"bucket"`
	// Key - 对象键（必填，文件夹不支持播放）
	Key string `json:"key"`
	// Prefer - 播放偏好（可选；PlayPreferHls = 未就绪时补投懒触发转码）
	Prefer string `json:"prefer"`
	// BaseURL - 对外可达的站点基址（可选，形如 https://storage.example.com）。
	// 留空时由 Client.GetPlayInfo 按控制面 endpoint 自动补齐，平台据此生成 HLS/MP4 的绝对地址协议与主机
	BaseURL string `json:"base_url,omitempty"`
}

// HlsVariant - 单档清晰度地址
type HlsVariant struct {
	// Name - 档位名（1080p/720p/480p…）
	Name string `json:"name"`
	// Height - 竖直分辨率
	Height int `json:"height"`
	// URL - 该档 index.m3u8 地址
	URL string `json:"url"`
}

// HlsInfo - HLS 播放信息（Status != ready 时调用方一律用 Mp4 兜底）
type HlsInfo struct {
	// Status - 转码状态（HlsStatusOff/Pending/Processing/Ready/Failed）
	Status string `json:"status"`
	// MasterURL - 主播放列表地址（ready 才有，自适应码率入口）
	MasterURL string `json:"masterUrl"`
	// Variants - 各档地址（手动清晰度菜单用）
	Variants []HlsVariant `json:"variants"`
}

// PlayInfo - 播放助手结果（HLS 优先 + MP4 兜底直链）
type PlayInfo struct {
	// Hls - HLS 播放信息
	Hls HlsInfo `json:"hls"`
	// Mp4 - MP4 兜底直链（GET 预签名，有效期 1 小时）
	Mp4 string `json:"mp4"`
}

// ============================= 播放助手 - 结束 =============================
