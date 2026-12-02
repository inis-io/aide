package protocol

import (
	"testing"
)

// TestVersionInRange - 版本范围表达式（与平台语义一致的判定表）
func TestVersionInRange(t *testing.T) {

	cases := []struct {
		version string
		expr    string
		expect  bool
	}{
		{"2.3.1", "", true},
		{"2.3.1", ">=2.0.0 <3.0.0", true},
		{"3.0.0", ">=2.0.0 <3.0.0", false},
		{"1.9.9", ">=2.0.0 <3.0.0", false},
		{"2.0.0", ">=2.0.0", true},
		{"2.0.0", ">2.0.0", false},
		{"2.0.0", "<=2.0.0", true},
		{"2.0.0", "==2.0.0", true},
		{"2.0.0", "!=2.0.0", false},
		{"2.0.0", ">=2.0.0, <3.0.0", true},
		{"v2.3.1", ">=2.0.0", true},
		{"2.3", ">=2.0.0 <3.0.0", true},
		{"abc", ">=2.0.0", false},
		{"2.0.0", "=>2.0.0", false},
		// || 或组：任一组命中即通过，组内仍为 AND
		{"5.2.0", ">=2.0.0 <3.0.0 || >=5.0.0", true},
		{"2.5.0", ">=2.0.0 <3.0.0 || >=5.0.0", true},
		{"4.0.0", ">=2.0.0 <3.0.0 || >=5.0.0", false},
		{"5.0.0", ">=5.0.0 || ", false},   // 尾部空组不得 vacuously true
		{"5.0.0", " || >=5.0.0", false},   // 头部空组同样拒绝
		{"5.0.0", "||", false},            // 裸 || 非法
		{"2.5.0", ">=2.0.0 <3.0.0||>=5.0.0", true}, // 无空格同样识别
	}
	for _, item := range cases {
		if got := VersionInRange(item.version, item.expr); got != item.expect {
			t.Fatalf("VersionInRange(%q, %q) = %v，期望 %v", item.version, item.expr, got, item.expect)
		}
	}
}
