package core

import (
	"testing"

	"pieqi/internal/model"
)

// path 是包的标签，不是独立真相：同一份 id 必须推出同一个 path，
// 否则列表页角标会和实际跑的流程打架。
func TestPathForPack(t *testing.T) {
	cases := map[string]model.ExecutionPath{
		"s2-dag":         model.PathS2,
		"S2-Custom":      model.PathS2,
		"s0-single":      model.PathS0,
		"s1-plan-serial": model.PathS1,
		"g1-light":       model.PathS1, // 自定义包名不带 s 前缀 → 当 S1 处理
		"":               model.PathS1,
		"  s2-dag  ":     model.PathS2,
	}
	for id, want := range cases {
		if got := PathForPack(id); got != want {
			t.Errorf("PathForPack(%q) = %q, want %q", id, got, want)
		}
	}
}
