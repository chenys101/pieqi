package core

import (
	"strings"
	"testing"
)

// TestBotRoleTemplates 覆盖 AC-20.1：预置 3 个模板，各含人设 / 职责 / 工具引导三段，
// 可一键落到 SysPrompt（返回的 Prompt 即落点）。
func TestBotRoleTemplates(t *testing.T) {
	templates := BotRoleTemplates()
	if len(templates) != 3 {
		t.Fatalf("templates = %d, want 3", len(templates))
	}
	wantNames := map[string]bool{"数据问答": false, "代码审查": false, "需求助手": false}
	seenIDs := map[string]bool{}
	for _, tpl := range templates {
		if tpl.ID == "" || tpl.Name == "" {
			t.Errorf("template missing id/name: %+v", tpl)
		}
		if seenIDs[tpl.ID] {
			t.Errorf("duplicate template id %q", tpl.ID)
		}
		seenIDs[tpl.ID] = true
		if _, ok := wantNames[tpl.Name]; ok {
			wantNames[tpl.Name] = true
		} else {
			t.Errorf("unexpected template name %q", tpl.Name)
		}
		for _, part := range []string{tpl.Persona, tpl.Duties, tpl.ToolGuide} {
			if strings.TrimSpace(part) == "" {
				t.Errorf("template %s has empty section", tpl.ID)
			}
		}
		for _, heading := range []string{"## 人设", "## 职责", "## 工具引导"} {
			if !strings.Contains(tpl.Prompt, heading) {
				t.Errorf("template %s prompt missing %q", tpl.ID, heading)
			}
		}
		// 一键选用：按 id 取到的 Prompt 与模板一致。
		got, err := ApplyBotRoleTemplate(tpl.ID)
		if err != nil {
			t.Errorf("ApplyBotRoleTemplate(%q): %v", tpl.ID, err)
		}
		if got != tpl.Prompt {
			t.Errorf("ApplyBotRoleTemplate(%q) mismatch", tpl.ID)
		}
	}
	for name, found := range wantNames {
		if !found {
			t.Errorf("missing template %q", name)
		}
	}
	// 未知模板明确报错（API 层映射 400）。
	if _, err := ApplyBotRoleTemplate("no-such-template"); err == nil {
		t.Error("unknown template should error")
	}
	if _, ok := BotRoleTemplateByID("no-such-template"); ok {
		t.Error("unknown template lookup should be false")
	}
}
