package model

import (
	"strings"
	"time"
)

// RepoPreflight 建需求时对目标仓库做的体检结果（P0-4）。
//
// 为什么要在建需求时就查，而不是等到合并：sta 那一轮跑了 7 张票、写了 15000 行，
// 直到 `git merge` 才炸 —— 仓库里只有一个 README 提交，`cmd/ internal/ docs/`
// 全是 untracked，任何分支合并都会被 "untracked files would be overwritten" 挡住，
// 而且历史里查不到这些代码是怎么来的。这类问题在规划期一句话就能发现，
// 拖到交付期就是「白干一轮」。
//
// 判级只用两档：blocker（做下去必然卡住）/ warn（会在某个环节咬人，但可以带病推进）。
// 不设 info —— 体检面板上一堆绿勾没人看，只有红/黄才有信息量。
type RepoPreflight struct {
	ProjectPath string      `json:"project_path"`
	Branch      string      `json:"branch,omitempty"`
	CheckedAt   time.Time   `json:"checked_at"`
	Ready       bool        `json:"ready"` // 无 blocker
	Checks      []RepoCheck `json:"checks,omitempty"`
}

// RepoCheck 一条体检项。
type RepoCheck struct {
	Key    string `json:"key"`   // is_repo / has_commit / pieqi_ignored / dirty / untracked / remote
	Label  string `json:"label"` // 人读名
	OK     bool   `json:"ok"`    // false + Level=warn ⇒ 黄；false + Level=blocker ⇒ 红
	Level  string `json:"level"` // blocker | warn
	Detail string `json:"detail,omitempty"`
}

// Problems 返回未通过项的人读描述（给 prompt 与事件文案用；空 = 全绿）。
func (p *RepoPreflight) Problems() []string {
	if p == nil {
		return nil
	}
	var out []string
	for _, c := range p.Checks {
		if c.OK {
			continue
		}
		// 标签是「这一项查什么」的中性名，detail 才是结论；有 detail 就只报结论，
		// 否则会出现「工作区干净：1 处未提交改动」这种自相矛盾的句子。
		item := c.Detail
		if strings.TrimSpace(item) == "" {
			item = c.Label
		}
		if c.Level == "blocker" {
			item = "[阻塞] " + item
		}
		out = append(out, item)
	}
	return out
}
