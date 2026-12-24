// custom_models.go —— 把 codebuddy CLI 的「自定义模型」(models.json) 并进 ACP 清单。
//
// 为什么 pieqi 要自己读这份文件：
//
//	codebuddy 的 ACP 出口只下发它 session/new 里 configOptions 给出的清单，而那份清单来自
//	`computeModels(agent)`：没有 agent 配置时直接返回空，随后回落**产品目录**（本机实测 18 个
//	带 credits 的平台模型）。用户自定义模型走的是另一条链（CustomModelsProductProvider），
//	只服务 TUI/Web 的选择器。结果是「TUI 能选，pieqi 一个都看不到」。
//
// 读哪份文件（事实来自实际运行的 @tencent-ai/codebuddy-code CLI）：
//
//	`getUserConfigPath()` 默认只读 ~/.codebuddy/models.json（只有 productName 含 workbuddy
//	才读 ~/.workbuddy）；`parseModelsJson()` 只认 {"models":[…]} 对象，顶层数组直接当空。
//	所以 pieqi 只读 CLI 实际读的那份（CODEBUDDY_CONFIG_DIR 覆盖 > ~/.codebuddy/models.json），
//	不再读 ~/.workbuddy、不再看 WORKBUDDY_CONFIG_DIR，也不做顶层数组兼容。IDE 里的别名
//	id 列出来也用不了，读了只会误导用户。
//
// 为什么新版 CLI 还要过滤（这是 2026-12 之后的行为，仍是闭源实现的事实）：
//
//	新版 CLI 自己会把本地自定义模型加 "custom-local:" 前缀放进 ACP configOptions。
//	pieqi 之前再把 models.json 读一遍并进清单，造成同一模型重复出现（平台列表一条
//	custom-local:*、自定义组一条 raw id），且 ACP 缓存过期时还残留已删模型的幽灵项。
//	现在合并时丢弃 ACP 下发的 custom-local:* 选项，统一由 models.json 的 raw id 以
//	「自定义」分组提供；ACP 已下发同 id 平台项时仍保留 ACP 那条。
//
// 为什么能绕过去（闭源实现的行为，不是协议契约）：
//
//  1. `session/set_config_option` 的 model 分支**不校验存在性** —— applyRuntimeSessionModel
//     直接 sessionManager.setRuntimeModel(session, value)，没有任何清单比对；
//
//  2. 运行时按 id 查 `currentModelMap`，那张表是 ProductProvider 合并后的结果，
//     CustomModelsProductProvider 读的 models.json 正在里面。
//
//     所以只要 pieqi 把这个 id 放进清单、并且不被自己的本地校验拦下，就能真的用起来。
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

// customLocalModelPrefix 新版 codebuddy CLI 给本地自定义模型加的前缀。
//
// ACP 清单里带这个前缀的选项由本文件按 models.json 的 raw id 重新提供；
// 历史保存的选择值可能仍带前缀，IsCustomModelID 会 strip 后再比对。
const customLocalModelPrefix = "custom-local:"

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
// 路径规则与 codebuddy CLI 的 getUserConfigPath() 同源：
//
//	① CODEBUDDY_CONFIG_DIR —— 显式覆盖，最高优先；指向不存在的文件**不**回退
//	② ~/.codebuddy/models.json
//
// 不再看 WORKBUDDY_CONFIG_DIR / ~/.workbuddy：那是 WorkBuddy IDE 的配置，实际运行的
// codebuddy CLI 不会读它。
func customModelsFile() (string, bool) {
	if v := strings.TrimSpace(os.Getenv("CODEBUDDY_CONFIG_DIR")); v != "" {
		p := filepath.Join(v, "models.json")
		return p, isRegularFile(p)
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return "", false
	}
	p := filepath.Join(home, ".codebuddy", "models.json")
	return p, isRegularFile(p)
}

func isRegularFile(path string) bool {
	st, err := os.Stat(path)
	return err == nil && st.Mode().IsRegular()
}

// parseCustomModelEntries 解析 models.json，只认 CLI 认的 {"models":[…]} 对象。
//
// 顶层数组、坏 JSON 都返回 nil：不做多格式兼容，避免又读出一批 CLI 自己都解析不了的
// 别名 id（列出来也用不了）。
func parseCustomModelEntries(b []byte) []customModelEntry {
	var doc struct {
		Models []customModelEntry `json:"models"`
	}
	if err := json.Unmarshal(b, &doc); err != nil {
		return nil
	}
	return doc.Models
}

// readCustomModels 读出可直接展示的自定义模型清单。
//
// 不做缓存：这是一份 2KB 的本地 JSON，读一次是微秒级，而 CLI/IDE 会重写它。
// 加缓存就要处理 mtime 失效，反而多一处会错的地方 —— ListAgentModels 本来就只在
// 页面打开/建会话时调用。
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
	entries := parseCustomModelEntries(b)
	var out []ModelOption
	seen := make(map[string]bool, len(entries))
	for _, e := range entries {
		id := strings.TrimSpace(e.ID)
		if id == "" {
			continue // 空 id 无法回传给 agent，跳过
		}
		if seen[id] {
			continue // 同 id 只保留第一次出现
		}
		seen[id] = true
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
// 新版 CLI 自己会下发带 custom-local: 前缀的本地模型项；这里把它丢弃，统一用
// models.json 的 raw id 提供，避免同一模型出现两条、也避免 ACP 缓存过期后的幽灵项。
// models.json 无条目时原样返回 cat（保留 CLI 自己的 custom-local 条目）。
//
// 去重方向：**ACP 清单优先**。同一个 raw id 若两边都有，保留 agent 自己下发的那条 ——
// 它的 name/description 是 agent 亲口说的，而 models.json 是用户手写的，可能过期。
// 注意新建切片而不是就地 append：调用方缓存与入参可能共享 cat.Options 的底层数组。
func mergeCustomModels(cat ModelCatalog) ModelCatalog {
	customs := readCustomModels()
	if len(customs) == 0 {
		return cat
	}
	opts := make([]ModelOption, 0, len(cat.Options)+len(customs))
	seen := make(map[string]bool, len(cat.Options)+len(customs))
	for _, o := range cat.Options {
		if strings.HasPrefix(o.Value, customLocalModelPrefix) {
			continue
		}
		opts = append(opts, o)
		seen[o.Value] = true
	}
	for _, c := range customs {
		if seen[c.Value] {
			continue
		}
		opts = append(opts, c)
		seen[c.Value] = true
	}
	cat.Options = opts
	return cat
}

// IsCustomModelID 判断某个选择值是否来自本地 models.json。
//
// 唯一的消费者是 acp.go 的 applyModel：清单里没有、但本地配置有的值要放行，
// 因为 codebuddy 的 set_config_option 不校验存在性（见文件头）。
// 放行 raw id 以及历史保存的 custom-local:<id>（strip 前缀后命中）。
func IsCustomModelID(id string) bool {
	if id == "" {
		return false
	}
	raw := strings.TrimPrefix(id, customLocalModelPrefix)
	for _, o := range readCustomModels() {
		if o.Value == raw {
			return true
		}
	}
	return false
}
