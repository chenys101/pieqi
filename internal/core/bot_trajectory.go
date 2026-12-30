package core

import (
	"fmt"
	"io"
	"sort"
	"strings"
	"time"

	"pieqi/internal/model"
)

// TrajectorySegment 是轨迹导出中的一段（按执行顺序排列）。
//
// 纯文本导出与 JSON 分页接口共用同一份段模型：用户消息、思考、工具调用（观察）、
// 最终回答都在同一条执行序列里，superseded 的旧 Attempt 保留并显式标记。
type TrajectorySegment struct {
	// Index 是从 1 开始的全局段序号（分页后仍保持原始序号，便于续页拼接）。
	Index  int    `json:"index"`
	TaskID string `json:"task_id,omitempty"`
	Kind   string `json:"kind"` // user / thinking / tool_call / observation / final / text / status ...
	Title  string `json:"title"`
	Text   string `json:"text"`
	// DurationMs 该段到下一段之间的耗时（毫秒；最后一段到任务终态/更新时刻）。
	DurationMs int64     `json:"duration_ms"`
	Seq        int       `json:"seq,omitempty"`
	At         time.Time `json:"at,omitempty"`
	// Superseded 标记该段属于已被新 Attempt 接替的旧任务（叙述保留，不删除）。
	Superseded         bool   `json:"superseded,omitempty"`
	SupersededByTaskID string `json:"superseded_by_task_id,omitempty"`
	Attempt            int    `json:"attempt,omitempty"`
}

// TrajectoryExport 是一次轨迹导出（可带分页窗口）。
type TrajectoryExport struct {
	BotID          string              `json:"bot_id,omitempty"`
	TaskID         string              `json:"task_id,omitempty"`
	ConversationID string              `json:"conversation_id,omitempty"`
	GeneratedAt    time.Time           `json:"generated_at"`
	Segments       []TrajectorySegment `json:"segments"`
	Total          int                 `json:"total"`
	Offset         int                 `json:"offset"`
	Limit          int                 `json:"limit"`
	HasMore        bool                `json:"has_more"`
	NextOffset     int                 `json:"next_offset,omitempty"`
	ReadOnly       bool                `json:"read_only"`
}

// TrajectoryOptions 控制轨迹导出身份信息与分页窗口。
type TrajectoryOptions struct {
	BotID          string
	TaskID         string
	ConversationID string
	Offset         int
	Limit          int
}

const (
	// TrajectoryDefaultLimit 单页默认段数（长会话分页/流式用）。
	TrajectoryDefaultLimit = 500
	// TrajectoryMaxLimit 单页上限，防止一次请求拉爆内存/连接。
	TrajectoryMaxLimit = 2000
)

// BuildTaskTrajectory 把单个任务的事件流转换为有序轨迹段（只读）。
func BuildTaskTrajectory(task *model.Task) []TrajectorySegment {
	if task == nil {
		return nil
	}
	return buildTrajectoryForTasks([]*model.Task{task})
}

// BuildTrajectory 把一组任务（单任务 / 同一会话多轮）转成带分页窗口的导出。
// 只读：不修改任何任务、不写存储、不触发执行。
func BuildTrajectory(tasks []*model.Task, opts TrajectoryOptions) TrajectoryExport {
	all := buildTrajectoryForTasks(tasks)
	total := len(all)
	offset := opts.Offset
	if offset < 0 {
		offset = 0
	}
	if offset > total {
		offset = total
	}
	limit := opts.Limit
	if limit <= 0 {
		limit = TrajectoryDefaultLimit
	}
	if limit > TrajectoryMaxLimit {
		limit = TrajectoryMaxLimit
	}
	end := offset + limit
	if end > total {
		end = total
	}
	page := make([]TrajectorySegment, 0, end-offset)
	page = append(page, all[offset:end]...)
	hasMore := end < total
	next := 0
	if hasMore {
		next = end
	}
	return TrajectoryExport{
		BotID:          opts.BotID,
		TaskID:         opts.TaskID,
		ConversationID: opts.ConversationID,
		GeneratedAt:    time.Now(),
		Segments:       page,
		Total:          total,
		Offset:         offset,
		Limit:          limit,
		HasMore:        hasMore,
		NextOffset:     next,
		ReadOnly:       true,
	}
}

func buildTrajectoryForTasks(in []*model.Task) []TrajectorySegment {
	tasks := make([]*model.Task, 0, len(in))
	for _, t := range in {
		if t != nil {
			tasks = append(tasks, t)
		}
	}
	// 执行顺序：创建时间升序，同刻按 Attempt、ID 稳定排序。
	sort.SliceStable(tasks, func(i, j int) bool {
		if tasks[i].CreatedAt.Equal(tasks[j].CreatedAt) {
			if tasks[i].EffectiveAttempt() != tasks[j].EffectiveAttempt() {
				return tasks[i].EffectiveAttempt() < tasks[j].EffectiveAttempt()
			}
			return tasks[i].ID < tasks[j].ID
		}
		return tasks[i].CreatedAt.Before(tasks[j].CreatedAt)
	})

	var out []TrajectorySegment
	for _, task := range tasks {
		superseded := strings.TrimSpace(task.SupersededByTaskID) != ""
		events := append([]model.TaskEvent(nil), task.Events...)
		sort.SliceStable(events, func(i, j int) bool {
			if events[i].Seq > 0 && events[j].Seq > 0 && events[i].Seq != events[j].Seq {
				return events[i].Seq < events[j].Seq
			}
			if !events[i].At.Equal(events[j].At) && !events[i].At.IsZero() && !events[j].At.IsZero() {
				return events[i].At.Before(events[j].At)
			}
			return i < j
		})
		// 无事件的旧任务：用 Prompt / Output 兜底，不丢内容。
		if len(events) == 0 {
			if strings.TrimSpace(task.Prompt) != "" {
				events = append(events, model.TaskEvent{
					Type: model.EventUser, Text: task.Prompt, Seq: 1, At: task.CreatedAt,
				})
			}
			if strings.TrimSpace(task.Output) != "" {
				events = append(events, model.TaskEvent{
					Type: model.EventText, Text: task.Output, At: task.UpdatedAt,
				})
			}
		}
		lastTextIdx := -1
		for i, ev := range events {
			if ev.Type == model.EventText {
				lastTextIdx = i
			}
		}
		for i, ev := range events {
			seg := trajectorySegmentFromEvent(task, ev, i == lastTextIdx, superseded)
			seg.DurationMs = trajectoryDurationMs(task, events, i)
			seg.Index = len(out) + 1
			out = append(out, seg)
		}
	}
	return out
}

func trajectorySegmentFromEvent(task *model.Task, ev model.TaskEvent, isLastText, superseded bool) TrajectorySegment {
	seg := TrajectorySegment{
		TaskID:             task.ID,
		Seq:                ev.Seq,
		At:                 ev.At,
		Superseded:         superseded,
		SupersededByTaskID: task.SupersededByTaskID,
		Attempt:            task.EffectiveAttempt(),
	}
	switch ev.Type {
	case model.EventUser:
		seg.Kind = "user"
		seg.Title = "用户消息"
		seg.Text = ev.Text
	case model.EventThinking:
		seg.Kind = "thinking"
		seg.Title = "思考"
		seg.Text = ev.Text
	case model.EventToolUse:
		seg.Kind = "tool_call"
		title := "工具调用"
		if ev.ToolName != "" {
			title += " · " + ev.ToolName
		}
		seg.Title = title
		var parts []string
		if raw := strings.TrimSpace(string(ev.Input)); raw != "" {
			if ev.ToolName != "" {
				parts = append(parts, "工具："+ev.ToolName)
			}
			parts = append(parts, "参数："+raw)
		}
		if strings.TrimSpace(ev.Text) != "" {
			parts = append(parts, strings.TrimSpace(ev.Text))
		}
		seg.Text = strings.Join(parts, "\n")
	case model.EventToolResult:
		seg.Kind = "observation"
		title := "观察"
		if ev.ToolName != "" {
			title += " · " + ev.ToolName
		}
		if ev.IsError {
			title += "（错误）"
		}
		seg.Title = title
		text := strings.TrimSpace(ev.Result)
		if text == "" {
			text = strings.TrimSpace(ev.Text)
		}
		seg.Text = text
	case model.EventText:
		if isLastText {
			seg.Kind = "final"
			seg.Title = "最终回答"
		} else {
			seg.Kind = "text"
			seg.Title = "回复"
		}
		seg.Text = ev.Text
	case model.EventStatus:
		seg.Kind = "status"
		seg.Title = "状态"
		if superseded && (strings.Contains(ev.Text, "接替") || strings.Contains(strings.ToLower(ev.Text), "superseded")) {
			seg.Title = "已接替（superseded）"
		}
		seg.Text = ev.Text
	default:
		seg.Kind = string(ev.Type)
		seg.Title = "事件 · " + string(ev.Type)
		seg.Text = ev.Text
		if seg.Text == "" {
			seg.Text = ev.Result
		}
	}
	if superseded && seg.Title != "已接替（superseded）" {
		seg.Title = "[superseded] " + seg.Title
	}
	return seg
}

// trajectoryDurationMs 计算该段到下一段的耗时；最后一段算到任务终态/更新时刻。
func trajectoryDurationMs(task *model.Task, events []model.TaskEvent, i int) int64 {
	start := events[i].At
	if start.IsZero() {
		return 0
	}
	var end time.Time
	if i+1 < len(events) && !events[i+1].At.IsZero() {
		end = events[i+1].At
	} else if task.FinishedAt != nil && !task.FinishedAt.IsZero() {
		end = *task.FinishedAt
	} else if !task.UpdatedAt.IsZero() {
		end = task.UpdatedAt
	}
	if end.IsZero() || end.Before(start) {
		return 0
	}
	return end.Sub(start).Milliseconds()
}

// RenderTrajectoryText 把导出渲染为纯文本（顺序段 + superseded 标记 + 每段耗时）。
func RenderTrajectoryText(exp TrajectoryExport) string {
	var b strings.Builder
	writeTrajectoryHeader(&b, exp)
	for _, seg := range exp.Segments {
		writeTrajectorySegmentText(&b, seg)
	}
	return b.String()
}

func writeTrajectoryHeader(b *strings.Builder, exp TrajectoryExport) {
	b.WriteString("# 轨迹导出（只读）\n")
	if exp.BotID != "" {
		b.WriteString("bot: " + exp.BotID + "\n")
	}
	if exp.TaskID != "" {
		b.WriteString("task: " + exp.TaskID + "\n")
	}
	if exp.ConversationID != "" {
		b.WriteString("conversation: " + exp.ConversationID + "\n")
	}
	b.WriteString(fmt.Sprintf("分页: offset=%d limit=%d total=%d has_more=%v\n",
		exp.Offset, exp.Limit, exp.Total, exp.HasMore))
	b.WriteString("说明: 导出只读，不改变任务状态、不触发新执行\n\n")
}

func writeTrajectorySegmentText(b *strings.Builder, seg TrajectorySegment) {
	meta := []string{fmt.Sprintf("耗时=%s", formatDurationMS(seg.DurationMs))}
	if seg.TaskID != "" {
		meta = append(meta, "task="+seg.TaskID)
	}
	if seg.Attempt > 0 {
		meta = append(meta, fmt.Sprintf("attempt=%d", seg.Attempt))
	}
	if seg.Seq > 0 {
		meta = append(meta, fmt.Sprintf("seq=%d", seg.Seq))
	}
	if seg.Superseded {
		meta = append(meta, "superseded=true")
		if seg.SupersededByTaskID != "" {
			meta = append(meta, "接替任务="+seg.SupersededByTaskID)
		}
	}
	b.WriteString(fmt.Sprintf("[%d] %s（%s）\n", seg.Index, seg.Title, strings.Join(meta, ", ")))
	if seg.Superseded {
		b.WriteString("标记: superseded（旧 Attempt 叙述保留）\n")
	}
	text := strings.TrimSpace(seg.Text)
	if text == "" {
		text = "（空）"
	}
	b.WriteString(text)
	b.WriteString("\n\n")
}

func formatDurationMS(ms int64) string {
	if ms <= 0 {
		return "0ms"
	}
	if ms < 1000 {
		return fmt.Sprintf("%dms", ms)
	}
	return fmt.Sprintf("%.1fs", float64(ms)/1000.0)
}

// WriteTrajectoryStream 逐段写出轨迹文本并在每段后调用 flush（长会话流式导出）。
// 只读：不触碰任务存储。
func WriteTrajectoryStream(w io.Writer, flush func(), exp TrajectoryExport) error {
	var b strings.Builder
	writeTrajectoryHeader(&b, exp)
	if _, err := io.WriteString(w, b.String()); err != nil {
		return err
	}
	if flush != nil {
		flush()
	}
	for _, seg := range exp.Segments {
		b.Reset()
		writeTrajectorySegmentText(&b, seg)
		if _, err := io.WriteString(w, b.String()); err != nil {
			return err
		}
		if flush != nil {
			flush()
		}
	}
	return nil
}
