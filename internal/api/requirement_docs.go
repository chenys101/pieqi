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
// 不做自动物化：draft 要人先在泳道编辑器里看一眼（角色/agent 文档里推不出来），
// 再走「发布 → 物化」两步。直接变任务会让一个写错列序的文档立刻派出一批活。
func (s *Server) importPlanFromTasksDoc(c *gin.Context) {
	if s.requirements == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "requirements not wired"})
		return
	}
	draft, nodes, err := s.requirements.ImportPlanDraftFromTasksDoc(c.Param("id"))
	if err != nil {
		status := http.StatusBadRequest
		if strings.Contains(err.Error(), "not found") {
			status = http.StatusNotFound
		}
		c.JSON(status, gin.H{"error": err.Error()})
		return
	}
	tickets := 0
	for _, n := range nodes {
		tickets += len(n.Tickets)
	}
	c.JSON(http.StatusOK, gin.H{
		"draft":    draft,
		"nodes":    len(nodes),
		"tickets":  tickets,
		"blockers": core.PublishBlockers(draft),
	})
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
