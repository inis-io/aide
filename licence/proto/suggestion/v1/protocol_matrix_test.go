package suggestionv1

import (
	"os"
	"strings"
	"testing"
)

// 协议矩阵自检（范式照 proto/star/v1 与 proto/apis/v1 的同名测试）。
//
// P1（W1）覆盖两类断言：
//   - 生成代码注册的每个 RPC 必须在 protocol-matrix.yaml 有对应行（不允许多漏一）；
//   - 行形态固定 12 列、HTTP 路径前缀、gRPC full method、认证/数据域/操作/幂等等列取值合法。
//
// SDK 传输绑定门禁（P4/W3 已落地）：runtime/suggestion.go 的业务方法只写一份，gRPC 绑定在
// runtime/suggestion-transport-grpc.go（12 unary case + client-streaming 上传），HTTP 走
// runtime/suggestion.go 的路径字面量 —— 三者与矩阵逐行互锁，漏绑即红灯。

// matrixRows - 解析矩阵中的行（- [col0, col1, ..., col11]）。
func matrixRows(t *testing.T) [][]string {
	t.Helper()
	raw, err := os.ReadFile("protocol-matrix.yaml")
	if err != nil {
		t.Fatal(err)
	}
	rows := [][]string{}
	for _, line := range strings.Split(string(raw), "\n") {
		field := strings.TrimSpace(line)
		if !strings.HasPrefix(field, "- [") {
			continue
		}
		if !strings.HasSuffix(field, "]") {
			t.Fatalf("矩阵行缺少右括号：%s", field)
		}
		inner := strings.TrimSuffix(strings.TrimPrefix(field, "- ["), "]")
		cols := strings.Split(inner, ", ")
		if len(cols) != 12 {
			t.Fatalf("矩阵行应为 12 列，实际 %d 列：%s", len(cols), field)
		}
		rows = append(rows, cols)
	}
	return rows
}

// TestProtocolMatrixCoversEveryRPC - 矩阵覆盖自检：suggestion/v1 生成代码注册的
// 每个 RPC 必须在矩阵有对应行，且 SDK 方法列与 RPC 方法名逐字对应。
func TestProtocolMatrixCoversEveryRPC(t *testing.T) {
	rows := matrixRows(t)

	byMethod := map[string][]string{}
	for _, cols := range rows {
		byMethod[cols[0]] = cols
	}
	if len(rows) != 13 {
		t.Errorf("矩阵应为 13 行（13 RPC），实际 %d 行", len(rows))
	}

	services := File_suggestion_v1_suggestion_proto.Services()
	total := 0
	for index := 0; index < services.Len(); index++ {
		service := services.Get(index)
		for methodIndex := 0; methodIndex < service.Methods().Len(); methodIndex++ {
			method := service.Methods().Get(methodIndex)
			name := string(method.Name())
			total++
			cols, ok := byMethod["Client.Suggestion."+name]
			if !ok {
				t.Errorf("矩阵缺少 RPC 对应行：Client.Suggestion.%s", name)
				continue
			}
			needle := string(service.FullName()) + "/" + name
			if cols[3] != needle {
				t.Errorf("%s 的 gRPC full method 列不符：期望 %s，实际 %s", name, needle, cols[3])
			}
		}
	}
	if total != 13 {
		t.Errorf("service 应注册 13 RPC，实际 %d", total)
	}
}

// TestProtocolMatrixRowShape - 行形态与列取值合法性（12 列口径见矩阵头部注释）。
func TestProtocolMatrixRowShape(t *testing.T) {
	rows := matrixRows(t)
	if len(rows) == 0 {
		t.Fatal("矩阵无数据行")
	}
	for _, cols := range rows {
		label := cols[0]
		if !strings.HasPrefix(label, "Client.Suggestion.") {
			t.Errorf("%s：SDK 方法列应以 Client.Suggestion. 开头", label)
		}
		if cols[1] != "POST" {
			t.Errorf("%s：HTTP 方法应为 POST，实际 %s", label, cols[1])
		}
		if !strings.HasPrefix(cols[2], "/api/v1/suggestions/") {
			t.Errorf("%s：HTTP 路径前缀应为 /api/v1/suggestions/，实际 %s", label, cols[2])
		}
		if !strings.HasPrefix(cols[3], "licenhub.suggestion.v1.SuggestionRuntimeService/") {
			t.Errorf("%s：gRPC full method 不属 licenhub.suggestion.v1.SuggestionRuntimeService：%s", label, cols[3])
		}
		if cols[4] != "activation-sign-v1" {
			t.Errorf("%s：认证列应为 activation-sign-v1，实际 %s", label, cols[4])
		}
		if cols[5] != `""` {
			t.Errorf("%s：权限码列应为空（运行面不进 IAM），实际 %s", label, cols[5])
		}
		if cols[6] != "project" {
			t.Errorf("%s：数据域列应为 project，实际 %s", label, cols[6])
		}
		if cols[7] != "read" && cols[7] != "write" {
			t.Errorf("%s：操作列应为 read/write，实际 %s", label, cols[7])
		}
		if cols[8] != "normal" && cols[8] != "high" && cols[8] != "critical" {
			t.Errorf("%s：风险列应为 normal/high/critical，实际 %s", label, cols[8])
		}
		if cols[9] != "true" && cols[9] != "false" && cols[9] != "read-only" {
			t.Errorf("%s：幂等列应为 true/false/read-only，实际 %s", label, cols[9])
		}
		if !strings.HasPrefix(cols[10], `"`) || !strings.HasSuffix(cols[10], `"`) || len(cols[10]) <= 2 {
			t.Errorf("%s：关键业务码列应为非空引号串，实际 %s", label, cols[10])
		}
		if cols[11] != "pending" && cols[11] != "landed" {
			t.Errorf("%s：落地状态列应为 pending/landed，实际 %s", label, cols[11])
		}
	}
}

// TestGeneratedRPCsAreBoundBySDKTransport - SDK 传输绑定门禁（范式照 proto/star/v1 同名测试）：
//
//  1. 每个 rpc 的生成代码客户端方法在 SDK gRPC 传输层被调用（typed stub 绑定，防漏绑）；
//  2. 每个 rpc 的 FullMethodName 常量被引用（gRPC 签名 canonical 必须取常量原值，禁止手拼）；
//  3. 矩阵 landed 行的 HTTP 路径出现在传输层路由 switch 或流式上传方法中
//     （HTTP/gRPC 两协议对同一能力同批落地，任一侧缺失即未完成）。
func TestGeneratedRPCsAreBoundBySDKTransport(t *testing.T) {
	transport := ""
	for _, name := range []string{
		"../../../runtime/suggestion-transport-grpc.go",
		"../../../runtime/suggestion.go",
		"../../../runtime/runtime-transport.go",
	} {
		raw, err := os.ReadFile(name)
		if err != nil {
			t.Fatalf("读取 SDK 传输层失败（%s）：%v", name, err)
		}
		transport += string(raw) + "\n"
	}

	services := File_suggestion_v1_suggestion_proto.Services()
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

	for _, cols := range matrixRows(t) {
		if cols[11] != "landed" {
			continue
		}
		path := cols[2]
		if !strings.Contains(transport, path) {
			t.Errorf("landed 行的 HTTP 路径 %s 未出现在 SDK 传输层", path)
		}
	}
}
