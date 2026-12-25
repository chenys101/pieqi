package doctor

import (
	"context"
	"time"

	"github.com/chenys101/pieqi/sandboxd/trust"
)

// sharedGrantSession 让一轮 doctor 内并发探针共享同一次 prepareDirs +
// 沙箱主体 SID 解析 + holder grant，避免每个探针各跑一套 ACL 周期。
// ACL 写（grant/revoke/restore/forget）仍由 st.mu 串行化。
type sharedGrantSession struct {
	dirs probeDirs
	sid  string
	refs int
	err  *sessionInitError
}

type sessionInitError struct {
	code     string
	evidence string
}

func (e *sessionInitError) Error() string {
	return e.code + ": " + e.evidence
}

// resetSessionFailure 丢弃上一轮缓存的会话初始化失败，让新一轮探针重新尝试授权。
// 仅清除失败占位（err != nil）；仍在使用的成功会话不动。
func (st *realState) resetSessionFailure() {
	st.mu.Lock()
	if st.session != nil && st.session.err != nil {
		st.session = nil
	}
	st.mu.Unlock()
}

// acquireSession 持 st.mu 初始化或复用共享授权会话。初始化失败会缓存该
// 失败（fail-closed），本轮后续探针不再重复尝试；下一轮开始前由
// resetSessionFailure 清除，瞬时失败不会跨轮永久毒化 Doctor。
func (st *realState) acquireSession(ctx context.Context) (*sharedGrantSession, error) {
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.session == nil {
		s := &sharedGrantSession{}
		dirs, err := st.prepareDirs()
		if err != nil {
			s.err = &sessionInitError{code: "probe_setup_failed", evidence: "create temp probe dir failed"}
		} else {
			sid, sidErr := st.sandboxSID(ctx)
			if sidErr != nil {
				dirs.remove()
				code := trust.SIDErrorCode(sidErr)
				if code == "" {
					code = "backend_unavailable"
				}
				s.err = &sessionInitError{
					code:     code,
					evidence: sanitizeText(sidErr.Error(), maxEvidenceRunes),
				}
			} else if grantErr := st.grantWork(ctx, sid, dirs); grantErr != nil {
				dirs.remove()
				s.err = &sessionInitError{
					code:     "acl_grant_failed",
					evidence: sanitizeText(grantErr.Error(), maxEvidenceRunes),
				}
			} else {
				s.dirs = dirs
				s.sid = sid
			}
		}
		st.session = s
	}
	s := st.session
	if s.err != nil {
		return nil, s.err
	}
	s.refs++
	return s, nil
}

// releaseSession 整个函数持 st.mu，与 acquireSession 的 grant 互斥。最后一个
// 引用归零时无条件清理 holder grant、复核 status 并删除临时目录；任一步失败
// 都会把调用方 Outcome 改判为 probe_cleanup_failed。
func (st *realState) releaseSession(s *sharedGrantSession, out *Outcome) {
	st.mu.Lock()
	defer st.mu.Unlock()
	if s == nil {
		return
	}
	s.refs--
	if s.refs > 0 {
		return
	}
	if st.session == s {
		st.session = nil
	}
	cctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	errs := st.cleanupGrant(cctx, s.sid, s.dirs)
	if len(errs) == 0 {
		post, perr := st.statusInfo(cctx)
		if perr != nil {
			errs = append(errs, "status_reconcile_error")
		} else if statusHasRoot(post.User.PersistentGrants.Roots, s.dirs.work) {
			// 只复核本轮自己的 work 根是否已撤销。不能用
			// PersistentGrants.State != "none" 判：persistent_grants.state 是全局聚合量，
			// 宿主机上本来就可能已有其他持久授权（SharedRootLedger 共享根、任务根、并行
			// 沙箱任务、历史残留），那样每轮 doctor 都会误判 probe_cleanup_failed
			// （2026-12-24 本机 75 条既有授权实测）。
			errs = append(errs, "status_root_still_present")
		}
	}
	s.dirs.remove()
	if len(errs) > 0 && out != nil {
		*out = cleanupOutcome(*out, errs)
	}
}
