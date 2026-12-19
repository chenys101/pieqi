package web

// 二进制嵌入守卫（UI 验收硬 Gate 的 Go 侧兜底）。
//
// guard-dist.mjs 保证「构建时」dist 是真产物；这里保证「编译时」嵌进二进制的
// dist 仍是真产物。缺了它，用陈旧/占位 dist 直接 go build 也不会被任何测试发现 ——
// 这正是 3001 曾返回 12 字节 placeholder 却一路绿灯的成因。

import (
	"io/fs"
	"strings"
	"testing"
)

func TestEmbeddedDistIsRealBuild(t *testing.T) {
	htmlBytes, err := fs.ReadFile(Dist, "dist/index.html")
	if err != nil {
		t.Fatalf("读取嵌入的 dist/index.html 失败（是否忘了先 npm run build？）: %v", err)
	}
	html := string(htmlBytes)
	if !strings.Contains(html, `id="app"`) {
		t.Fatalf("嵌入的 index.html 缺少 #app 挂载点")
	}
	if !strings.Contains(html, "/assets/") {
		t.Fatalf("嵌入的 index.html 未引用 /assets/")
	}
	if strings.Contains(strings.ToLower(html), "placeholder") {
		t.Fatalf("嵌入的 index.html 含 placeholder 标记（占位页被嵌进二进制了）")
	}

	entries, err := fs.ReadDir(Dist, "dist/assets")
	if err != nil {
		t.Fatalf("读取嵌入的 dist/assets 失败: %v", err)
	}
	var js, css int
	var total int64
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		info, err := e.Info()
		if err != nil {
			t.Fatalf("读取 %s 元信息失败: %v", e.Name(), err)
		}
		total += info.Size()
		switch {
		case strings.HasSuffix(e.Name(), ".js"):
			js++
		case strings.HasSuffix(e.Name(), ".css"):
			css++
		}
	}
	if js == 0 || css == 0 {
		t.Fatalf("嵌入的 dist/assets 不完整：js=%d css=%d", js, css)
	}
	if total < 10_000 {
		t.Fatalf("嵌入的 dist/assets 总体积 %d bytes 小于阈值 10000（疑似空产物）", total)
	}

	fp, err := fs.ReadFile(Dist, "dist/build-fingerprint.txt")
	if err != nil {
		t.Fatalf("读取嵌入的 build-fingerprint.txt 失败: %v", err)
	}
	if len(strings.TrimSpace(string(fp))) == 0 {
		t.Fatalf("嵌入的 build-fingerprint.txt 为空")
	}
	if !strings.Contains(string(fp), "sha256:") {
		t.Fatalf("嵌入的 build-fingerprint.txt 缺少 sha256 行")
	}
}
