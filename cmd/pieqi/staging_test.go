package main

import (
	"os"
	"path/filepath"
	"testing"
)

// resolveStagingDir 的回归测试组。
//
// 背景（2026-10-14 实测事故，后来 2026-10-22 改为 dataRoot 契约，值得写清楚）：
// 交付目录原先由 filepath.Dir(os.Executable()) 推导，运行副本放到
// %USERPROFILE%\.pieqi\bin 后服务会去那里找 pieqi.new.exe —— 那是受限令牌写不到
// 的地方，失败是静默的（GET /api/admin/restart 恒为 staged:false）。
//
// 现行约定：交付目录 = <dataRoot>/bin（默认 ~/.pieqi/bin），只依赖 dataRoot
// （= PIEQI_HOME 或 ~/.pieqi），与 config.yaml 位置、execPath 均无关。

// stagingFixture 造一个 dataRoot：含 bin/ 子目录（交付目录约定 <dataRoot>/bin）。
func stagingFixture(t *testing.T) (dataRoot, configPath, wantStage string) {
	t.Helper()
	dataRoot = t.TempDir()
	configPath = filepath.Join(dataRoot, "config.yaml")
	if err := os.WriteFile(configPath, []byte("server:\n  port: 3000\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	wantStage = filepath.Join(dataRoot, "bin")
	if err := os.MkdirAll(wantStage, 0o755); err != nil {
		t.Fatal(err)
	}
	return dataRoot, configPath, wantStage
}

// TestResolveStagingDir_DerivesFromDataRoot 交付目录必须是 <dataRoot>/bin。
func TestResolveStagingDir_DerivesFromDataRoot(t *testing.T) {
	dataRoot, _, wantStage := stagingFixture(t)

	got := resolveStagingDir(dataRoot)
	if got != wantStage {
		t.Fatalf("resolveStagingDir()=%q, want %q", got, wantStage)
	}
	// 反向断言：不得是运行产物所在目录，也不得是 dataRoot 本身。
	execDir := t.TempDir()
	if got == execDir {
		t.Fatalf("resolveStagingDir() 落在了 execDir，正是修复前的坏行为")
	}
	if got == dataRoot {
		t.Fatalf("resolveStagingDir() 应指向 bin/ 子目录，而不是 dataRoot")
	}
}

// TestResolveStagingDir_IndependentOfExecPath 交付目录与运行产物位置无关。
func TestResolveStagingDir_IndependentOfExecPath(t *testing.T) {
	dataRoot, _, wantStage := stagingFixture(t)
	if got := resolveStagingDir(dataRoot); got != wantStage {
		t.Fatalf("resolveStagingDir()=%q, want %q（与 execPath 无关）", got, wantStage)
	}
}

// TestResolveStagingDir_EmptyDataRootIsEmpty 拿不到 dataRoot 时返回空串，
// 由调用方明确报错并关闭自重启 —— 不瞎猜一个目录。
func TestResolveStagingDir_EmptyDataRootIsEmpty(t *testing.T) {
	if got := resolveStagingDir(""); got != "" {
		t.Fatalf("resolveStagingDir(\"\")=%q, want \"\"", got)
	}
	if got := resolveStagingDir("   "); got != "" {
		t.Fatalf("resolveStagingDir(空白)=%q, want \"\"", got)
	}
}

// TestResolveStagingDir_MissingBinDirIsEmpty 尚未部署过时返回空串。
//
// 为什么不代为创建 bin/：它是运行产物目录，由构建/部署流程建立。服务替它建目录
// 只会掩盖"根本没部署过"，让问题推迟到 agent 投递失败时才暴露。
func TestResolveStagingDir_MissingBinDirIsEmpty(t *testing.T) {
	dataRoot := t.TempDir()
	if err := os.WriteFile(filepath.Join(dataRoot, "config.yaml"), []byte("x: 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// 刻意不建 bin/。
	if got := resolveStagingDir(dataRoot); got != "" {
		t.Fatalf("resolveStagingDir()=%q, want \"\"（bin/ 不存在时不可用）", got)
	}
	// 再确认它没有替我们创建：副作用检测。
	if _, err := os.Stat(filepath.Join(dataRoot, "bin")); !os.IsNotExist(err) {
		t.Fatalf("resolveStagingDir 不应创建 bin/（会让'从未部署'被掩盖）")
	}
}

// TestResolveStagingDir_BinIsFileNotDir bin 是文件（而非目录）时不可用。
func TestResolveStagingDir_BinIsFileNotDir(t *testing.T) {
	dataRoot := t.TempDir()
	if err := os.WriteFile(filepath.Join(dataRoot, "bin"), []byte("not a dir"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := resolveStagingDir(dataRoot); got != "" {
		t.Fatalf("resolveStagingDir()=%q, want \"\"（bin 是文件时不可用）", got)
	}
}

// TestResolveStagingDir_RelativeDataRootIsAbsolutized 相对 dataRoot 也要能
// 算出绝对交付目录（SelfRestart 用它拼 pieqi.new.exe 的完整路径）。
func TestResolveStagingDir_RelativeDataRootIsAbsolutized(t *testing.T) {
	dataRoot, _, wantStage := stagingFixture(t)
	parent := filepath.Dir(dataRoot)
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(parent); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Chdir(wd) }()

	got := resolveStagingDir(filepath.Base(dataRoot))
	if !filepath.IsAbs(got) {
		t.Fatalf("resolveStagingDir()=%q, want 绝对路径", got)
	}
	if got != wantStage {
		t.Fatalf("resolveStagingDir()=%q, want %q", got, wantStage)
	}
}

// TestStagingDirSource 报告推导依据，供启动日志取证。
func TestStagingDirSource(t *testing.T) {
	dataRoot, _, _ := stagingFixture(t)
	if got, want := stagingDirSource(dataRoot), "convention:dataRoot/bin"; got != want {
		t.Fatalf("stagingDirSource()=%q, want %q", got, want)
	}
	if got, want := stagingDirSource(""), "unresolved:empty data root"; got != want {
		t.Fatalf("stagingDirSource(\"\")=%q, want %q", got, want)
	}
}

// TestUsableStagingDir_AcceptsRealDir 正常目录被接受，且返回绝对路径。
func TestUsableStagingDir_AcceptsRealDir(t *testing.T) {
	dir := t.TempDir()
	got := usableStagingDir(dir)
	if got == "" {
		t.Fatalf("usableStagingDir(%q) 返回空，want 非空", dir)
	}
	if !filepath.IsAbs(got) {
		t.Fatalf("usableStagingDir()=%q, want 绝对路径", got)
	}
}

// TestUsableStagingDir_RejectsFile 必须是目录。
func TestUsableStagingDir_RejectsFile(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "not-a-dir")
	if err := os.WriteFile(file, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := usableStagingDir(file); got != "" {
		t.Fatalf("usableStagingDir(file)=%q, want \"\"", got)
	}
}

// TestUsableStagingDir_RejectsSymlink 符号链接/junction 一律拒绝。
//
// Windows 上创建符号链接需要权限（或开发者模式）；拿不到权限时跳过。
func TestUsableStagingDir_RejectsSymlink(t *testing.T) {
	real := t.TempDir()
	linkParent := t.TempDir()
	link := filepath.Join(linkParent, "link-to-stage")

	if err := os.Symlink(real, link); err != nil {
		t.Skipf("无法创建符号链接（权限不足，属预期）：%v", err)
	}

	if got := usableStagingDir(link); got != "" {
		t.Fatalf("usableStagingDir(symlink)=%q, want \"\"（链接必须被拒绝）", got)
	}
}

// TestAbsolutizeConfigPath 相对路径钉成绝对，绝对路径原样（含 Windows 反斜杠形态）。
func TestAbsolutizeConfigPath(t *testing.T) {
	cwd := func() (string, error) { return `D:\code\go\pieqi`, nil }

	got := absolutizeConfigPath("config.yaml", cwd)
	if want := filepath.Join(`D:\code\go\pieqi`, "config.yaml"); got != want {
		t.Fatalf("absolutizeConfigPath(相对)=%q, want %q", got, want)
	}
	abs := filepath.Join(`D:\code\go\pieqi`, "config.yaml")
	if got := absolutizeConfigPath(abs, cwd); got != abs {
		t.Fatalf("绝对路径不应被改写：%q", got)
	}
	if got := absolutizeConfigPath("", cwd); got != "" {
		t.Fatalf("空路径应原样返回，got %q", got)
	}
	// cwd 取不到：原样返回，由调用方告警兜底（绝不猜一个目录）。
	failing := func() (string, error) { return "", os.ErrPermission }
	if got := absolutizeConfigPath("config.yaml", failing); got != "config.yaml" {
		t.Fatalf("cwd 失败时应原样返回，got %q", got)
	}
}

// TestResolveStagingDir_RelativeDataRootDoesNotLandInCwd 反向断言：相对
// dataRoot 推导出的目录必须在 dataRoot 下，绝不能落在当前 cwd 下。
func TestResolveStagingDir_RelativeDataRootDoesNotLandInCwd(t *testing.T) {
	runDir := t.TempDir()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(runDir); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Chdir(wd) }()

	if got := resolveStagingDir("missing-data-root"); got != "" {
		t.Fatalf("resolveStagingDir(缺失相对 dataRoot)=%q, want \"\"", got)
	}
	dataRoot := t.TempDir()
	wantStage := filepath.Join(dataRoot, "bin")
	if err := os.MkdirAll(wantStage, 0o755); err != nil {
		t.Fatal(err)
	}
	rel, err := filepath.Rel(runDir, dataRoot)
	if err != nil {
		t.Fatal(err)
	}
	got := resolveStagingDir(rel)
	if got != wantStage {
		t.Fatalf("resolveStagingDir(相对 dataRoot)=%q, want %q", got, wantStage)
	}
	if got == filepath.Join(runDir, "bin") {
		t.Fatalf("交付目录落在运行位 cwd 下：%q", got)
	}
}
