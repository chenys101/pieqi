// custom_models.go —— 把 codebuddy/WorkBuddy 的「自定义模型」(models.json) 并进 ACP 清单。
//
// 为什么 pieqi 要自己读这份文件：
//
//	codebuddy 的 ACP 出口只下发它 session/new 里 configOptions 给出的清单，而那份清单来自
//	`computeModels(agent)`：没有 agent 配置时直接返回空，随后回落**产品目录**（本机实测 18 个
//	带 credits 的平台模型）。用户自定义模型走的是另一条链（CustomModelsProductProvider），
//	只服务 TUI/Web 的选择器。结果是「TUI 能选，pieqi 一个都看不到」。
//
// 为什么能绕过去（两条都是闭源实现的行为，不是协议契约）：
//
//	1. `session/set_config_option` 的 model 分支**不校验存在性** —— applyRuntimeSessionModel
//	   直接 sessionManager.setRuntimeModel(session, value)，没有任何清单比对；
//	2. 运行时按 id 查 `currentModelMap`，那张表是 ProductProvider 合并后的结果，
//	   CustomModelsProductProvider 读的 models.json 正在里面。
//
//	所以只要 pieqi 把这个 id 放进清单、并且不被自己的本地校验拦下，就能真的用起来。
//
// ⚠️ 失效症状（升级 codebuddy 后如果这两条变了）：
//
//	清单里能选，但第一轮 prompt 报 `Primary model not found: <id>, returning fallback model`。
//	那条日志就是本文件依赖失效的信号 —— 不要当成「模型被上游下架」去删配置。
//
// 安全：models.json 里同时有 url 和 apiKey。这里**只取展示字段**（id/name/description），
// 绝不写日志、绝不进 API 响应。codebuddy 自己的 ACP 出口也是这么做的
// （`let {url, apiKey, ...rest} = model`），两边口径一致。
package agent

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
)

// CustomModelsGroup 前端分组名。
//
// ModelPicker 按 group 分段渲染（见 web/src/features/session/components/ModelPicker.vue），
// 平台模型没有 group 会平铺，自定义模型单独归一段 —— 用户一眼能分清哪个不是官方目录里的。
const CustomModelsGroup = "自定义"

// customModelEntry models.json 的条目形状（只声明用得到的字段）。
//
// 刻意**不**声明 url/apiKey：JSON 反序列化会忽略未声明字段，等于从结构上保证它们
// 进不了内存里的可传播对象。
type customModelEntry struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
}

// customModelsFile 返回 models.json 的路径，第二个返回值表示文件是否真的存在。
//
// 路径规则与 TUI 同源（codebuddy 的 getUserConfigPath）：
//
//	① WORKBUDDY_CONFIG_DIR / CODEBUDDY_CONFIG_DIR —— 显式覆盖，最高优先
//	② ~/.workbuddy/models.json —— 产品身份是 WorkBuddy 时 TUI 读这份
//	③ ~/.codebuddy/models.json —— 独立 codebuddy CLI 读这份
//
// ②/③ 的判定用「文件存在」而不是复刻 codebuddy 的 branding 解析：productName 来自产品
// 配置（(0,AB.Gq)()），pieqi 拿不到，且会随发行包变化；而"哪份文件存在"是稳定事实。
// 本机凭据锁是 `.workbuddy.lock`，说明产品身份确实是 WorkBuddy，所以 workbuddy 优先。
func customModelsFile() (string, bool) {
	for _, k := range []string{"WORKBUDDY_CONFIG_DIR", "CODEBUDDY_CONFIG_DIR"} {
		if v := strings.TrimSpace(os.Getenv(k)); v != "" {
			p := filepath.Join(v, "models.json")
			return p, isRegularFile(p)
		}
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return "", false
	}
	for _, dir := range []string{".workbuddy", ".codebuddy"} {
		p := filepath.Join(home, dir, "models.json")
		if isRegularFile(p) {
			return p, true
		}
	}
	return "", false
}

func isRegularFile(path string) bool {
	st, err := os.Stat(path)
	return err == nil && st.Mode().IsRegular()
}

// readCustomModels 读出可直接展示的自定义模型清单。
//
// 不做缓存：这是一份 2KB 的本地 JSON，读一次是微秒级，而 IDE 会重写它（本机 12-09 15:17
// 写过一次）。加缓存就要处理 mtime 失效，反而多一处会错的地方 —— ListAgentModels 本来
// 就只在页面打开/建会话时调用。
//
// 任何解析失败都返回空清单而不是错误：模型清单是增强项，读不到只意味着"少几个选项"，
// 不该让整个 /api/agents/:name/models 变成 500。
func readCustomModels() []ModelOption {
	path, ok := customModelsFile()
	if !ok {
		return nil
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var entries []customModelEntry
	if err := json.Unmarshal(b, &entries); err != nil {
		return nil
	}
	out := make([]ModelOption, 0, len(entries))
	for _, e := range entries {
		id := strings.TrimSpace(e.ID)
		if id == "" {
			continue // 空 id 无法回传给 agent，跳过
		}
		name := strings.TrimSpace(e.Name)
		if name == "" {
			name = id
		}
		out = append(out, ModelOption{
			Value:       id,
			Name:        name,
			Group:       CustomModelsGroup,
			Description: strings.TrimSpace(e.Description),
		})
	}
	return out
}

// mergeCustomModels 把自定义模型并进 ACP 下发的清单，按 Value 去重。
//
// 去重方向：**ACP 清单优先**。同一个 id 若两边都有，保留 agent 自己下发的那条 ——
// 它的 name/description 是 agent 亲口说的，而 models.json 是用户手写的，可能过期。
func mergeCustomModels(cat ModelCatalog) ModelCatalog {
	customs := readCustomModels()
	if len(customs) == 0 {
		return cat
	}
	seen := make(map[string]bool, len(cat.Options)+len(customs))
	for _, o := range cat.Options {
		seen[o.Value] = true
	}
	for _, c := range customs {
		if seen[c.Value] {
			continue
		}
		cat.Options = append(cat.Options, c)
		seen[c.Value] = true
	}
	return cat
}

// IsCustomModelID 判断某个选择值是否来自本地 models.json。
//
// 唯一的消费者是 acp.go 的 applyModel：清单里没有、但本地配置有的值要放行，
// 因为 codebuddy 的 set_config_option 不校验存在性（见文件头）。
func IsCustomModelID(id string) bool {
	if id == "" {
		return false
	}
	for _, o := range readCustomModels() {
		if o.Value == id {
			return true
		}
	}
	return false
}
