package starv1

import (
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/inis-io/aide/licence/apis/core"
)

// TestProtocolMatrixCoversEveryRPC - 矩阵覆盖自检（范式照 proto/licence/v1 同名测试）：
// star/v1 生成代码注册的每个 RPC 必须在 protocol-matrix.yaml 有对应行。
// 矩阵第 3 列书写 gRPC full method 真名（不含前导 /，如
// licenhub.star.v1.StarDirectoryService/Join），此处按服务全名 + 方法名拼针匹配。
func TestProtocolMatrixCoversEveryRPC(t *testing.T) {
	raw, err := os.ReadFile("protocol-matrix.yaml")
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	services := File_star_v1_star_proto.Services()
	for index := 0; index < services.Len(); index++ {
		service := services.Get(index)
		for methodIndex := 0; methodIndex < service.Methods().Len(); methodIndex++ {
			method := service.Methods().Get(methodIndex)
			needle := string(service.FullName()) + "/" + string(method.Name())
			if !strings.Contains(text, needle) {
				t.Errorf("矩阵缺少 %s/%s", service.Name(), method.Name())
			}
		}
	}
}

// TestGeneratedRPCsAreBoundBySDKTransport - SDK 传输绑定门禁（范式照 proto/apis/v1 同名测试，
// 星链无管理面、无独立 admin 传输文件，只守护 runtime 运行面传输）：
//
//  1. 每个 rpc 的生成代码客户端方法在 SDK gRPC 传输层被调用（typed stub 绑定，防漏绑）；
//  2. 每个 rpc 的 FullMethodName 常量被引用（gRPC 签名 canonical 必须取常量原值，禁止手拼）；
//  3. 矩阵中每条 landed 行的 HTTP 路径都出现在传输层路由 switch 中
//     （HTTP/gRPC 两协议对同一能力同批落地，任一侧缺失即未完成）。
func TestGeneratedRPCsAreBoundBySDKTransport(t *testing.T) {

	raw, err := os.ReadFile("../../../runtime/runtime-transport-grpc.go")
	if err != nil {
		t.Fatalf("读取 SDK gRPC 传输层失败：%v", err)
	}
	transport := string(raw)

	services := File_star_v1_star_proto.Services()
	for index := 0; index < services.Len(); index++ {
		service := services.Get(index)
		for methodIndex := 0; methodIndex < service.Methods().Len(); methodIndex++ {
			method := service.Methods().Get(methodIndex)
			name := string(method.Name())
			if !strings.Contains(transport, "."+name+"(") {
				t.Errorf("SDK gRPC transport 未绑定 %s/%s（缺少 typed stub 调用）", service.Name(), name)
			}
			if !strings.Contains(transport, name+"_FullMethodName") {
				t.Errorf("%s/%s 未引用生成代码 FullMethodName 常量（gRPC 签名 canonical 必须取常量原值）", service.Name(), name)
			}
		}
	}

	// landed 行的 HTTP 路径必须出现在传输层路由 switch（矩阵行格式：- [SDK 方法, POST, 路径, ...]）
	matrix, err := os.ReadFile("protocol-matrix.yaml")
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range strings.Split(string(matrix), "\n") {
		field := strings.TrimSpace(line)
		if !strings.HasPrefix(field, "- [") || !strings.HasSuffix(field, ", landed]") {
			continue
		}
		start := strings.Index(field, "/api/v1/star/")
		end := strings.Index(field[start:], ",")
		if start < 0 || end <= 0 {
			t.Errorf("landed 矩阵行缺少 HTTP 路径：%s", field)
			continue
		}
		path := field[start : start+end]
		if !strings.Contains(transport, path) {
			t.Errorf("landed 行的 HTTP 路径 %s 未出现在 SDK gRPC 传输层路由 switch", path)
		}
	}
}

// ============================= 矩阵行硬校验 =============================

// starMatrixColumns - 星链协议矩阵固定列数（列序见 protocol-matrix.yaml 头部注记）。
const starMatrixColumns = 12

// starMatrixRow - 协议矩阵单行（列序与 protocol-matrix.yaml 头部注记一致）。
type starMatrixRow struct {
	sdkMethod  string
	httpMethod string
	httpPath   string
	fullMethod string
	auth       string
	permission string
	domain     string
	action     string
	risk       string
	idempotent string
	keyErrors  string
	state      string
}

// starMatrixSplitCells - 按逗号切分行内单元格（双引号内的逗号不切分），并去掉包裹引号。
func starMatrixSplitCells(body string) []string {
	cells := []string{}
	var builder strings.Builder
	quoted := false
	for _, char := range body {
		switch {
		case char == '"':
			quoted = !quoted
		case char == ',' && !quoted:
			cells = append(cells, strings.TrimSpace(builder.String()))
			builder.Reset()
		default:
			builder.WriteRune(char)
		}
	}
	cells = append(cells, strings.TrimSpace(builder.String()))
	for index, cell := range cells {
		if len(cell) >= 2 && strings.HasPrefix(cell, `"`) && strings.HasSuffix(cell, `"`) {
			cells[index] = cell[1 : len(cell)-1]
		}
	}
	return cells
}

// starMatrixLoadRows - 读取并严格解析协议矩阵（必须恰好 12 列）。
func starMatrixLoadRows(t *testing.T) []starMatrixRow {
	t.Helper()
	raw, err := os.ReadFile("protocol-matrix.yaml")
	if err != nil {
		t.Fatalf("读取协议矩阵失败：%v", err)
	}
	rows := []starMatrixRow{}
	for number, line := range strings.Split(string(raw), "\n") {
		field := strings.TrimSpace(line)
		if !strings.HasPrefix(field, "- [") {
			continue
		}
		if !strings.HasSuffix(field, "]") {
			t.Fatalf("protocol-matrix.yaml 第 %d 行不是合法矩阵行（缺少结尾 ]）：%s", number+1, field)
		}
		cells := starMatrixSplitCells(strings.TrimSuffix(strings.TrimPrefix(field, "- ["), "]"))
		if len(cells) != starMatrixColumns {
			t.Fatalf("protocol-matrix.yaml 第 %d 行列数 = %d，应为 %d：%s", number+1, len(cells), starMatrixColumns, field)
		}
		rows = append(rows, starMatrixRow{
			sdkMethod: cells[0], httpMethod: cells[1], httpPath: cells[2], fullMethod: cells[3],
			auth: cells[4], permission: cells[5], domain: cells[6], action: cells[7],
			risk: cells[8], idempotent: cells[9], keyErrors: cells[10], state: cells[11],
		})
	}
	if len(rows) == 0 {
		t.Fatal("protocol-matrix.yaml 未解析出任何矩阵行")
	}
	return rows
}

// TestProtocolMatrixRowsAreValid - 矩阵行级门禁（对照 proto/apis/v1 同名先例）：
// 固定 12 列、列取值白名单、业务码只允许已登记真实码（空格分隔，禁止斜杠/逗号）、路径与 full method 不重复。
func TestProtocolMatrixRowsAreValid(t *testing.T) {
	rows := starMatrixLoadRows(t)
	httpMethods := map[string]bool{"GET": true, "POST": true}
	actions := map[string]bool{"read": true, "write": true}
	risks := map[string]bool{"normal": true, "high": true, "critical": true}
	idempotency := map[string]bool{"true": true, "false": true, "read-only": true}
	states := map[string]bool{"landed": true, "pending": true}
	// 业务码唯一事实源：apis/core 的 ErrorCode* 常量（平台 ServiceError.Code 逐字一致）；未登记即视为生造。
	businessCodes := []string{
		core.ErrorCodeInvalidArgument, core.ErrorCodeUnauthorized, core.ErrorCodeForbidden,
		core.ErrorCodeNoEntitlement, core.ErrorCodeQuotaExceeded, core.ErrorCodeInsufficientBalance,
		core.ErrorCodeSpendLimitExceeded, core.ErrorCodeAccountFrozen, core.ErrorCodeConcurrencyLimited,
		core.ErrorCodeRateLimited, core.ErrorCodeUpstreamError, core.ErrorCodeIPNotFound,
		core.ErrorCodeCapabilityNotFound, core.ErrorCodeNotFound, core.ErrorCodeConflict,
		core.ErrorCodeInvalidState, core.ErrorCodeInternal,
	}
	knownCode := map[string]bool{}
	for _, code := range businessCodes {
		knownCode[code] = true
	}
	codePattern := regexp.MustCompile(`^[A-Z][A-Z0-9_]*$`)
	seenPaths := map[string]string{}
	seenFullMethods := map[string]string{}
	for _, row := range rows {
		if row.sdkMethod == "" || row.fullMethod == "" || row.domain == "" {
			t.Errorf("矩阵行 %s 缺少必填列（SDK 方法 / full method / 数据域）", row.fullMethod)
		}
		if !strings.HasPrefix(row.sdkMethod, "Client.Star.") {
			t.Errorf("矩阵行 SDK 方法 %q 必须以 Client.Star. 开头", row.sdkMethod)
		}
		if !httpMethods[row.httpMethod] {
			t.Errorf("矩阵行 %s 的 HTTP 方法 %q 非法（仅 GET / POST）", row.sdkMethod, row.httpMethod)
		}
		if !strings.HasPrefix(row.httpPath, "/api/v1/star/") {
			t.Errorf("矩阵行 %s 的 HTTP 路径 %q 不在运行面前缀 /api/v1/star/ 下", row.sdkMethod, row.httpPath)
		}
		if !strings.HasPrefix(row.fullMethod, "licenhub.star.v1.") {
			t.Errorf("矩阵行 %s 的 gRPC full method %q 缺少 licenhub.star.v1. 服务名前缀", row.sdkMethod, row.fullMethod)
		}
		if row.auth != "activation-sign-v1" {
			t.Errorf("矩阵行 %s 的认证 %q 非法（运行面固定 activation-sign-v1）", row.sdkMethod, row.auth)
		}
		if row.permission != "" {
			t.Errorf("矩阵行 %s 登记了权限码 %q：运行面身份由许可证凭证推导，不进 IAM 权限码体系", row.sdkMethod, row.permission)
		}
		if row.domain != "star" {
			t.Errorf("矩阵行 %s 的数据域 %q 非法（固定 star）", row.sdkMethod, row.domain)
		}
		if !actions[row.action] || !risks[row.risk] || !idempotency[row.idempotent] || !states[row.state] {
			t.Errorf("矩阵行 %s 的取值非法（操作 %q / 风险 %q / 幂等 %q / 状态 %q）",
				row.sdkMethod, row.action, row.risk, row.idempotent, row.state)
		}
		if row.keyErrors == "" {
			t.Errorf("矩阵行 %s 未登记关键业务码", row.sdkMethod)
		} else if joined := strings.Join(strings.Fields(row.keyErrors), " "); joined != row.keyErrors {
			t.Errorf("矩阵行 %s 的业务码必须以单个空格分隔：%q", row.sdkMethod, row.keyErrors)
		}
		for _, code := range strings.Fields(row.keyErrors) {
			if !codePattern.MatchString(code) {
				t.Errorf("矩阵行 %s 的业务码 %q 形态非法（应为大写 + 下划线）", row.sdkMethod, code)
			} else if !knownCode[code] {
				t.Errorf("矩阵行 %s 登记了未定义/生造业务码 %q", row.sdkMethod, code)
			}
		}
		if previous, exists := seenPaths[row.httpPath]; exists {
			t.Errorf("矩阵行 %s 与 %s 共用 HTTP 路径 %s", row.sdkMethod, previous, row.httpPath)
		}
		seenPaths[row.httpPath] = row.sdkMethod
		if previous, exists := seenFullMethods[row.fullMethod]; exists {
			t.Errorf("矩阵行 %s 与 %s 重复登记 full method %s", row.sdkMethod, previous, row.fullMethod)
		}
		seenFullMethods[row.fullMethod] = row.sdkMethod
	}
}
