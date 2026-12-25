package sandbox

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"pieqi/internal/agent"
)

// seedAgentPrivateConfig 把宿主上各 agent 的最小认证/配置文件复制到每任务私有根
// （宿主启动期 bootstrap，发生在沙箱进程启动前；只复制配置/凭据，不复制会话/缓存）。
//
// 仅当目标不存在时复制：私有根按 idle_ttl 保留，续问时沙箱内可能已刷新 token，
// 不应被宿主旧副本覆盖；新 Attempt/新任务重新从宿主播种。
// 宿主目录可能是 symlink/junction（本机 ~/.qoder 等），按宿主身份读取即可。
func seedAgentPrivateConfig(homeDir string, hostEnv []string, agentName string) error {
	hostHome := ""
	for _, k := range []string{"USERPROFILE", "HOME"} {
		if v, ok := envLookup(hostEnv, k); ok && strings.TrimSpace(v) != "" {
			hostHome = strings.TrimSpace(v)
			break
		}
	}
	if hostHome == "" {
		return nil
	}
	switch strings.ToLower(strings.TrimSpace(agentName)) {
	case agent.AgentQoder:
		return seedAgentFiles(filepath.Join(hostHome, ".qoder"), filepath.Join(homeDir, ".qoder"), []string{
			".auth/user", ".auth/machine_id", "settings.json", ".models/default",
		})
	case agent.AgentDsh:
		return seedAgentFiles(filepath.Join(hostHome, ".dsh"), filepath.Join(homeDir, ".dsh"), []string{
			".credentials.yaml", ".env", "settings.yaml", "cordis.patch.yml", "AGENTS.md", "profiles/acp",
		})
	case agent.AgentCursor:
		if err := seedAgentFiles(filepath.Join(hostHome, ".cursor"), filepath.Join(homeDir, ".cursor"), []string{
			"cli-config.json", "acp-config.json", "agent-cli-state.json", "argv.json", "mcp.json", "hooks.json",
		}); err != nil {
			return err
		}
		// CursorExtra ACP 代理读取 APPDATA\Cursor\auth.json（号池/认证状态）。
		appData := ""
		for _, k := range []string{"APPDATA"} {
			if v, ok := envLookup(hostEnv, k); ok && strings.TrimSpace(v) != "" {
				appData = strings.TrimSpace(v)
				break
			}
		}
		if appData == "" {
			appData = filepath.Join(hostHome, "AppData", "Roaming")
		}
		return seedAgentFiles(filepath.Join(appData, "Cursor"), filepath.Join(homeDir, "AppData", "Roaming", "Cursor"), []string{
			"auth.json",
		})
	case agent.AgentClaude:
		if err := seedAgentFiles(filepath.Join(hostHome, ".claude"), filepath.Join(homeDir, ".claude"), []string{
			"settings.json",
		}); err != nil {
			return err
		}
		// claude CLI 在 USERPROFILE 根读取 .claude.json（onboarding/项目状态）。
		return seedAgentFiles(hostHome, homeDir, []string{".claude.json"})
	}
	return nil
}

func seedAgentFiles(srcRoot, dstRoot string, rels []string) error {
	for _, rel := range rels {
		src := filepath.Join(srcRoot, filepath.FromSlash(rel))
		dst := filepath.Join(dstRoot, filepath.FromSlash(rel))
		st, err := os.Stat(src)
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return fmt.Errorf("sandbox agent seed: stat %s: %w", src, err)
		}
		if st.IsDir() {
			if err := copyDirIfAbsent(src, dst, 0); err != nil {
				return err
			}
			continue
		}
		if err := copyFileIfAbsent(src, dst, st.Mode().Perm()&0o600|0o400); err != nil {
			return err
		}
	}
	return nil
}

func copyFileIfAbsent(src, dst string, mode os.FileMode) error {
	if _, err := os.Stat(dst); err == nil {
		return nil
	} else if !os.IsNotExist(err) {
		return fmt.Errorf("sandbox agent seed: stat %s: %w", dst, err)
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		return fmt.Errorf("sandbox agent seed: mkdir %s: %w", filepath.Dir(dst), err)
	}
	in, err := os.Open(src)
	if err != nil {
		return fmt.Errorf("sandbox agent seed: open %s: %w", src, err)
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode)
	if err != nil {
		if os.IsExist(err) {
			return nil
		}
		return fmt.Errorf("sandbox agent seed: create %s: %w", dst, err)
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return fmt.Errorf("sandbox agent seed: copy %s: %w", src, err)
	}
	if err := out.Close(); err != nil {
		return fmt.Errorf("sandbox agent seed: close %s: %w", dst, err)
	}
	return nil
}

// copyDirIfAbsent 递归复制小配置目录（depth 上限防环/防误拷大目录）。
func copyDirIfAbsent(src, dst string, depth int) error {
	if depth > 4 {
		return nil
	}
	entries, err := os.ReadDir(src)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("sandbox agent seed: read dir %s: %w", src, err)
	}
	if err := os.MkdirAll(dst, 0o700); err != nil {
		return fmt.Errorf("sandbox agent seed: mkdir %s: %w", dst, err)
	}
	for _, e := range entries {
		if e.Type()&os.ModeSymlink != 0 {
			continue
		}
		s := filepath.Join(src, e.Name())
		d := filepath.Join(dst, e.Name())
		if e.IsDir() {
			if err := copyDirIfAbsent(s, d, depth+1); err != nil {
				return err
			}
			continue
		}
		st, serr := e.Info()
		if serr != nil {
			continue
		}
		if err := copyFileIfAbsent(s, d, st.Mode().Perm()&0o600|0o400); err != nil {
			return err
		}
	}
	return nil
}
