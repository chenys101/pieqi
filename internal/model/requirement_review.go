package model

// RequirementReview 需求复盘卡（M1）：把一次需求的「多久、等多久、空转多久、
// 重试多少、多少是环境问题、多少是人工返工」固定成可复算的字段。
//
// 口径统一在 core.DeriveRequirementReview 实现，这里只定义输出形状；所有时间
// 字段单位为秒（JSON 同时给可读的分钟/小时派生字段时以秒为准）。
type RequirementReview struct {
	RequirementID string           `json:"requirement_id"`
	Status        string           `json:"status"`
	Lead          ReviewLead       `json:"lead"`
	Queue         ReviewQueue      `json:"queue"`
	ActiveSec     float64          `json:"active_sec"`
	HumanWait     ReviewWait       `json:"human_wait"`
	TimeoutIdle   ReviewWait       `json:"timeout_idle"`
	PostCancel    ReviewPostCancel `json:"post_cancel_idle"`
	Attempts      ReviewAttempts   `json:"attempts"`
	InfraRatio    ReviewInfraRatio `json:"infra_issue_ratio"`
	Rework        ReviewRework     `json:"rework_commits"`
	UIEscapes     ReviewUIEscapes  `json:"ui_escapes"`
	NA            []string         `json:"na,omitempty"`
}

type ReviewLead struct {
	P50Min    float64 `json:"p50_min"`
	P90Min    float64 `json:"p90_min"`
	Over60Min int     `json:"over_60min"`
	Completed int     `json:"completed"`
	Samples   int     `json:"samples"`
}

type ReviewQueue struct {
	TotalMin float64 `json:"total_min"`
	P50Min   float64 `json:"p50_min"`
	P90Min   float64 `json:"p90_min"`
	Samples  int     `json:"samples"`
}

type ReviewWait struct {
	Count    int     `json:"count"`
	TotalSec float64 `json:"total_sec"`
	TotalMin float64 `json:"total_min"`
}

type ReviewPostCancel struct {
	TotalSec float64          `json:"total_sec"`
	TotalMin float64          `json:"total_min"`
	Items    []ReviewIdleItem `json:"items,omitempty"`
}

type ReviewIdleItem struct {
	TaskID   string  `json:"task_id"`
	Status   string  `json:"status"`
	From     string  `json:"from"`
	To       string  `json:"to"`
	IdleSec  float64 `json:"idle_sec"`
	NextKind string  `json:"next_kind"` // takeover | manual_resume | requirement_end
}

type ReviewAttempts struct {
	Tickets       int                   `json:"tickets"`
	TotalAttempts int                   `json:"total_attempts"`
	PerTicket     []ReviewTicketAttempt `json:"per_ticket"`
}

type ReviewTicketAttempt struct {
	Title         string `json:"title"`
	LogicalTaskID string `json:"logical_task_id"`
	Attempts      int    `json:"attempts"`
}

type ReviewInfraRatio struct {
	Infra  int     `json:"infra"`
	Failed int     `json:"failed"`
	Ratio  float64 `json:"ratio"`
}

type ReviewRework struct {
	Count   int      `json:"count"`
	Commits []string `json:"commits,omitempty"`
	Note    string   `json:"note,omitempty"`
}

type ReviewUIEscapes struct {
	Count  int    `json:"count"`
	Source string `json:"source,omitempty"`
	NA     bool   `json:"na,omitempty"`
}
