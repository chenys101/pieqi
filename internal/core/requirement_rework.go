package core

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"pieqi/internal/model"
)

// RecordRework 把一次人工返工写成 requirement 事件（M2）。
//
// 为什么新增事件类型而不是复用 status：返工是集成合入之后的人工修复，
// 与状态流转不是一件事；单独 `rework` 类型可被复盘/度量直接筛选，且旧数据
// 没有该类型完全兼容（append-only，不改既有事件）。
func (s *RequirementStore) RecordRework(requirementID, reason string, commits []string, actor string) (*model.Requirement, error) {
	reason = strings.TrimSpace(reason)
	if reason == "" {
		return nil, fmt.Errorf("reason required")
	}
	if s == nil || s.backend == nil {
		return nil, fmt.Errorf("requirement store not wired")
	}
	if _, ok := s.Get(requirementID); !ok {
		return nil, fmt.Errorf("requirement not found: %s", requirementID)
	}
	now := time.Now()
	payload, _ := json.Marshal(map[string]any{
		"reason":  reason,
		"commits": commits,
		"actor":   strings.TrimSpace(actor),
	})
	return s.Update(requirementID, func(req *model.Requirement) bool {
		appendReqEvent(req, model.ReqEventRework, "rework: "+reason, string(payload), now)
		return true
	})
}

// PlatformFixTrailer 是平台修复提交的机器可检标记（约定写在提交正文 trailer）。
const PlatformFixTrailer = "Platform-Fix: true"

// HasPlatformFixTrailer 判断提交正文是否带 `Platform-Fix: true` trailer。
func HasPlatformFixTrailer(message string) bool {
	for _, line := range strings.Split(message, "\n") {
		if strings.TrimSpace(strings.ToLower(line)) == strings.ToLower(PlatformFixTrailer) {
			return true
		}
	}
	return false
}
