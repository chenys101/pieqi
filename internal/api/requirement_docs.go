package api

import (
	"net/http"
	"strings"

	"pieqi/internal/core"
	"pieqi/internal/model"

	"github.com/gin-gonic/gin"
)

// postRequirementSession POST /api/requirements/:id/session
//
// 打开（必要时创建）这条需求的**规划会话** —— 用户说的「主会话」。
// 与 /suggest、/acceptance/draft 的区别：那两个是一次性编排会话，这个是一条可持续聊的
// 主会话，四章（Intent → Requirement → Design → Split，SSDD）都在这条会话里推进。
func (s *Server) postRequirementSession(c *gin.Context) {
	if s.requirements == nil || s.runner == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "requirements not wired"})
		return
	}
	var body struct {
		Agent string `json:"agent"`
		Model string `json:"model"`
	}
	_ = c.ShouldBindJSON(&body)
	agentName, err := s.resolveAgent(strings.TrimSpace(body.Agent))
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	task, err := s.requirements.StartPlanSession(c.Param("id"), agentName, strings.TrimSpace(body.Model))
	if err != nil {
		status := http.StatusBadRequest
		if strings.Contains(err.Error(), "not found") {
			status = http.StatusNotFound
		}
		c.JSON(status, gin.H{"error": err.Error()})
		return
	}
	// 三种情况分开处理，别混成一个「返回 200 完事」：
	//   - pending：新建出来的，正常 Start；
	//   - running / waiting_input：已经在跑或在等批，什么都不做（重复 Start 会撞死任务）；
	//   - completed / failed：复用到的旧会话，必须**续问一句**才算真的「继续」——
	//     只复用不续跑的话接口 200、会话一动不动，用户看到的就是「点了没反应」
	//     （上次配额耗尽把第 1 章跑成 failed 就是这种状态）。
	resumed := false
	switch task.Status {
	case model.TaskPending:
		s.runner.Start(c.Request.Context(), task)
	case model.TaskCompleted, model.TaskFailed:
		prompt, perr := s.requirements.PlanContinuePrompt(task.RequirementID)
		if perr == nil {
			if rerr := s.runner.ResumeRich(task.ID, prompt, "", nil); rerr != nil {
				c.JSON(http.StatusConflict, gin.H{"error": rerr.Error(), "task": task})
				return
			}
			resumed = true
			// ResumeRich 改的是 store 里的副本，上面那个 task 快照还停在 failed/completed。
			// 原样返回前端会先闪一下「失败」再跳成 running，所以重读一次。
			if s.store != nil {
				if fresh, ok := s.store.Get(task.ID); ok {
					task = fresh
				}
			}
		}
	}
	c.JSON(http.StatusOK, gin.H{"task": task, "resumed": resumed})
}

// importRequirementAcceptance POST /api/requirements/:id/acceptance/import
//
// 把 requirement.md 里的 `AC-n.m` 合并进需求的验收标准列表。
//
// 为什么要这个接口：第 2 章的产物是文档，但拆票（covers_ac）、验收分母、交付 tab
// 全都读系统里的 `Acceptance`。文档写了 31 条而库里 0 条时，界面是「零 AC」，
// 拆票 fail-closed 直接拒绝 —— 第 2 章写得再细也走不到第 4 章。
//
// body 的 prune 默认 false：库里有、文档里没有的会作为 orphan 返回，不删。
// 那些可能已被某张票 covers_ac 引用，删掉就是断链，由人决定。
func (s *Server) importRequirementAcceptance(c *gin.Context) {
	if s.requirements == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "requirements not wired"})
		return
	}
	var body struct {
		Prune bool `json:"prune"`
	}
	_ = c.ShouldBindJSON(&body)
	res, err := s.requirements.ImportAcceptanceFromDoc(c.Param("id"), body.Prune)
	if err != nil {
		status := http.StatusBadRequest
		if strings.Contains(err.Error(), "not found") {
			status = http.StatusNotFound
		}
		c.JSON(status, gin.H{"error": err.Error(), "result": res})
		return
	}
	c.JSON(http.StatusOK, gin.H{"result": res})
}

// ingestRequirementAcceptanceResults POST /api/requirements/:id/acceptance/ingest
//
// 重扫该需求下已完成的 test 票，把 worktree 里的 .pieqi/acceptance.json 读回 AC 证据。
//
// 为什么要有手动入口：自动回填只在 OnTaskCompleted 当场做（worktree 之后可能被回收）。
// 机制上线前跑完的票、或当时 agent 没交文件的情况，重取只能靠重跑整张票——代价太大。
// 这个端点不改任何文档、不派任务，只是重新读一份 agent 自己写的结论。
func (s *Server) ingestRequirementAcceptanceResults(c *gin.Context) {
	if s.requirements == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "requirements not wired"})
		return
	}
	applied, scanned := s.requirements.IngestAcceptanceResultsForRequirement(c.Param("id"))
	c.JSON(http.StatusOK, gin.H{"applied": applied, "scanned_tasks": scanned})
}

// importPlanFromTasksDoc POST /api/requirements/:id/plan/import-tasks
//
// 把 tasks.md 的票表 + 节点表落成 PlanDraft（SSDD 第 4 章的产物进执行侧）。
//
// 与 syncPlanDraftFromDocs 是同一个实现（core.SyncDraftFromTasksDoc），差别只在失败表达：
// 手动点的时候解析失败要当场 4xx，自动同步则把它当状态回报（红横幅常驻）。
//
// 仍然不做自动物化：draft 要人在泳道编辑器里看一眼角色，再走「发布 → 物化」两步。
// 但「文档 → 节点」这一跳已经不需要人点了（会话收尾与页面轮询都会自动跑一次）。
func (s *Server) importPlanFromTasksDoc(c *gin.Context) {
	s.respondPlanDocSync(c, true)
}

// syncPlanDraftFromDocs POST /api/requirements/:id/plan/sync-docs
//
// 幂等同步：文档没变就什么都不写（applied=none），所以可以放心轮询。
// 前端在「四章齐 && draft 还没有节点」以及「规划会话刚收尾」时各调一次。
func (s *Server) syncPlanDraftFromDocs(c *gin.Context) {
	s.respondPlanDocSync(c, false)
}

// respondPlanDocSync 两个入口共用的响应体。
//
// strict=true 时解析失败返回 4xx（有人正等着结果，必须当场报错）；
// strict=false 时返回 200 + parse_error（这是状态，不是异常，界面自己决定怎么显示）。
func (s *Server) respondPlanDocSync(c *gin.Context, strict bool) {
	if s.requirements == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "requirements not wired"})
		return
	}
	rid := c.Param("id")
	res, err := s.requirements.SyncDraftFromTasksDoc(rid)
	if err != nil {
		status := http.StatusBadRequest
		if strings.Contains(err.Error(), "not found") {
			status = http.StatusNotFound
		}
		c.JSON(status, gin.H{"error": err.Error()})
		return
	}
	draft, _, _, blockers, verr := s.requirements.GetPlanView(rid)
	out := gin.H{
		"applied":     res.Applied,
		"nodes":       res.Nodes,
		"tickets":     res.Tickets,
		"kept_roles":  res.KeptRoles,
		"dropped":     res.Dropped,
		"stage":       res.Stage,
		"docs_ready":  res.DocsReady,
		"parse_error": res.ParseError,
		"blockers":    blockers,
	}
	if verr == nil && draft != nil {
		out["draft"] = draft
	}
	if strict && res.ParseError != "" {
		out["error"] = res.ParseError
		c.JSON(http.StatusUnprocessableEntity, out)
		return
	}
	c.JSON(http.StatusOK, out)
}

// getRequirementDocs GET /api/requirements/:id/docs
//
// 四份规划文档的落盘状态。不存在不报错：前端要区分「未生成」与「生成失败」。
func (s *Server) getRequirementDocs(c *gin.Context) {
	if s.requirements == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "requirements not wired"})
		return
	}
	docs, err := s.requirements.ReadPlanDocs(c.Param("id"))
	if err != nil {
		status := http.StatusBadRequest
		if strings.Contains(err.Error(), "not found") {
			status = http.StatusNotFound
		}
		c.JSON(status, gin.H{"error": err.Error()})
		return
	}
	dir, _ := s.requirements.PlanDocsDirFor(c.Param("id"))
	generated := 0
	for _, d := range docs {
		if d.Exists {
			generated++
		}
	}
	c.JSON(http.StatusOK, gin.H{
		"dir":       dir,
		"docs":      docs,
		"generated": generated,
		"total":     len(core.PlanDocNames),
	})
}

// getRequirementDoc GET /api/requirements/:id/docs/:name
//
// 读一份文档全文。返回 text/markdown：前端直接渲染，不需要额外包一层 JSON。
func (s *Server) getRequirementDoc(c *gin.Context) {
	if s.requirements == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "requirements not wired"})
		return
	}
	name := c.Param("name")
	if !core.IsPlanDocName(name) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "unknown doc: " + name})
		return
	}
	body, err := s.requirements.ReadPlanDoc(c.Param("id"), name)
	if err != nil {
		status := http.StatusBadRequest
		if strings.Contains(err.Error(), "not found") {
			status = http.StatusNotFound
		}
		if strings.Contains(err.Error(), "not generated yet") {
			status = http.StatusNotFound
		}
		c.JSON(status, gin.H{"error": err.Error()})
		return
	}
	c.Header("Cache-Control", "no-cache")
	c.Data(http.StatusOK, "text/markdown; charset=utf-8", []byte(body))
}
