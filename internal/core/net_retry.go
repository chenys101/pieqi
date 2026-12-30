package core

import (
	"strings"
	"time"
)

// 模型网关瞬断的轮内退避重试（2026-12-30，a49fbad3/065392ec 事故）。
//
// 事故：codebuddy 的模型流量经本机 magpie 代理（127.0.0.1:3425）；magpie 重启/瞬断
// 期间两张 test 票的首个模型请求同时 ECONNREFUSED（-32001 Network error 502），
// 被当成任务失败判死。网络瞬断是环境问题不是测试结论——退避重试，不判死。
//
// 只认 -32001 网络错误 + 连接类标记；配额（-32003）/鉴权（401）重试无意义，不碰。

const maxNetRetry = 3

type netRetryState struct {
	attempt int
	count   int
}

// noteNetRetry 记一次网络瞬断重试预算，返回 (是否允许, 第几次)。按 Attempt 计。
func (tr *TaskRunner) noteNetRetry(taskID string, attempt int) (bool, int) {
	tr.netRetryMu.Lock()
	defer tr.netRetryMu.Unlock()
	if tr.netRetry == nil {
		tr.netRetry = make(map[string]netRetryState)
	}
	st := tr.netRetry[taskID]
	if st.attempt != attempt {
		st = netRetryState{attempt: attempt}
	}
	if st.count >= maxNetRetry {
		return false, st.count
	}
	st.count++
	tr.netRetry[taskID] = st
	return true, st.count
}

// netRetryDelay 第 n 次重试的退避时长（20s/40s/60s）：代理重启通常秒级恢复，
// 首次短等即可；递增覆盖稍长的恢复窗口。
func netRetryDelay(n int) time.Duration {
	switch {
	case n <= 1:
		return 20 * time.Second
	case n == 2:
		return 40 * time.Second
	default:
		return 60 * time.Second
	}
}

// isTransientNetworkError 判断是否模型网关/代理瞬断（可退避重试）。
// 判据：ACP -32001 网络错误 + 连接类标记（拒连/重置/超时/502/503）。
// 配额 -32003、鉴权 401、上下文超限等不重试。
func isTransientNetworkError(err error) bool {
	if err == nil {
		return false
	}
	s := err.Error()
	if !strings.Contains(s, "-32001") {
		return false
	}
	for _, m := range []string{
		"ECONNREFUSED", "ECONNRESET", "ETIMEDOUT", "EPIPE",
		"socket hang up", "Network error", "502", "503",
	} {
		if strings.Contains(s, m) {
			return true
		}
	}
	return false
}
