package core

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"pieqi/internal/model"
	"pieqi/internal/store"
	"pieqi/internal/workflow"

	"github.com/google/uuid"
	"go.uber.org/zap"
)

// RequirementStore 需求 CRUD + SplitProposal/confirm（ADR-0021）。
// 与 Task 共用同一个 store.Store，禁止双真相。
type RequirementStore struct {
	mu        sync.RWMutex
	backend   store.Store
	tasks     *TaskStore                      // confirm 时创建 planned Task
	proposals map[string]*model.SplitProposal // requirementID → 暂存提案（不落盘）
	blocks    map[string]*model.SplitBlock    // requirementID → blocked 打磨（不落盘；与 proposal 互斥）
	workflows *workflow.Registry              // 流程包；nil = 拆分/DoD 走内置硬编码回落
	// launch 启动会话（Runner.Start）；nil = 只建 Task 不跑（测试/未接线）。
	// 自动起草 AC 要能自己把链子走完，否则「补 AC → 重拆」还得人手点两下。
	launch func(ctx context.Context, t *model.Task)
	// logger 只用于**本来会被静默吞掉**的诊断：AC 闸门 fail-open 与跳过留痕。
	logger *zap.Logger
	// sandboxFS 沙箱任务 Filesystem Service 提供者（M2-9f：需求/项目 worktree 管理面写）。
	sandboxFS sandboxFSProvider
}

// NewRequirementStore 包装已打开的 Store（通常来自 TaskStore.Backend()）。
func NewRequirementStore(backend store.Store) *RequirementStore {
	return &RequirementStore{backend: backend}
}

// SetLogger 注入日志（main 启动时接线）；未接线时用 Nop，闸门行为不变。
func (s *RequirementStore) SetLogger(l *zap.Logger) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.logger = l
}

// ErrDuplicateRequirement 同文案 active/draft 已存在。
type ErrDuplicateRequirement struct {
	Existing *model.Requirement
}

func (e *ErrDuplicateRequirement) Error() string {
	if e == nil || e.Existing == nil {
		return "duplicate active requirement"
	}
	return fmt.Sprintf("duplicate active requirement %s (%q)", e.Existing.ID, e.Existing.Title)
}

// Create 新建 draft 需求并持久化。
func (s *RequirementStore) Create(r *model.Requirement) (*model.Requirement, error) {
	if s == nil || s.backend == nil {
		return nil, fmt.Errorf("requirement store not wired")
	}
	if r == nil {
		return nil, fmt.Errorf("nil requirement")
	}
	if strings.TrimSpace(r.ProjectPath) == "" {
		return nil, fmt.Errorf("project_path required")
	}
	if dup := s.FindDuplicateActive(r.ProjectPath, r.Title, r.Body, ""); dup != nil {
		return nil, &ErrDuplicateRequirement{Existing: dup}
	}
	if r.ID == "" {
		r.ID = uuid.New().String()
	}
	// 钉死流程包：有 Registry 时解析 version；S0 可不带 pack。
	if r.Path == "" {
		r.Path = model.PathS1
	}
	if r.Path != model.PathS0 {
		if reg := s.WorkflowRegistry(); reg != nil {
			wid := strings.TrimSpace(r.WorkflowID)
			if wid == "" {
				wid = reg.DefaultID()
			}
			p, err := reg.Get(wid)
			if err != nil {
				return nil, err
			}
			r.WorkflowID = p.ID
			r.WorkflowVersion = p.EffectiveVersion()
			// path 跟着包对齐（见 PathForPack）：调用方显式传的值只在能对上包时才有意义，
			// 对不上就是以包为准 —— 别让库里留下两个互相矛盾的字段。
			r.Path = PathForPack(r.WorkflowID)
		}
	} else {
		r.WorkflowID = ""
		r.WorkflowVersion = ""
	}
	now := time.Now()
	r.Status = model.RequirementDraft
	r.CreatedAt = now
	r.UpdatedAt = now
	r.GraphVersion = 0
	if r.Events == nil {
		r.Events = []model.RequirementEvent{{
			Seq:  1,
			Type: model.ReqEventCreated,
			Text: "created",
			At:   now,
		}}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.backend.UpsertRequirement(r); err != nil {
		return nil, err
	}
	cp := *r
	return &cp, nil
}

// Get 返回需求副本。
func (s *RequirementStore) Get(id string) (*model.Requirement, bool) {
	if s == nil || s.backend == nil {
		return nil, false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	r, ok, err := s.backend.GetRequirement(id)
	if err != nil || !ok {
		return nil, false
	}
	cp := *r
	return &cp, true
}

// List 按 CreatedAt 升序。
func (s *RequirementStore) List() []*model.Requirement {
	if s == nil || s.backend == nil {
		return nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	list, err := s.backend.ListRequirements()
	if err != nil {
		return nil
	}
	sort.Slice(list, func(i, j int) bool {
		return list[i].CreatedAt.Before(list[j].CreatedAt)
	})
	return list
}

// Update 用 mutator 改需求并落盘。
func (s *RequirementStore) Update(id string, mutator func(*model.Requirement) bool) (*model.Requirement, error) {
	if s == nil || s.backend == nil {
		return nil, fmt.Errorf("requirement store not wired")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	r, ok, err := s.backend.GetRequirement(id)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, fmt.Errorf("requirement not found: %s", id)
	}
	if !mutator(r) {
		cp := *r
		return &cp, nil
	}
	r.UpdatedAt = time.Now()
	if err := s.backend.UpsertRequirement(r); err != nil {
		return nil, err
	}
	cp := *r
	return &cp, nil
}

// Delete 删除需求。
func (s *RequirementStore) Delete(id string) error {
	if s == nil || s.backend == nil {
		return fmt.Errorf("requirement store not wired")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.backend.DeleteRequirement(id)
}
