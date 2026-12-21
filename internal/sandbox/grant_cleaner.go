package sandbox

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

// SrtWinGrantCleaner implements PersistentGrantManager using the documented
// srt-win 0.0.1 CLI (verified against docs/notes/sandbox-m2-0-spike-result.md
// and docs/notes/sandbox-m3-5-g10-fix.md):
//   - `srt-win status` → JSON with user.persistent_grants.{state,roots,pending}
//   - `srt-win acl forget --json <path>` → JSON array [{path,status}] with
//     status "removed" or "absent" (idempotent).
//
// The command runner is injectable; unit tests never execute a real srt-win.
// Callers MUST verify trust of srtWinPath before invoking any method.
type SrtWinGrantCleaner struct {
	Runner  ACLCommandRunner
	Timeout time.Duration
}

// NewSrtWinGrantCleaner constructs a cleaner; nil runner uses the production
// exec runner and non-positive timeout defaults to 10s.
func NewSrtWinGrantCleaner(runner ACLCommandRunner, timeout time.Duration) *SrtWinGrantCleaner {
	if runner == nil {
		runner = execACLCommandRunner{}
	}
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	return &SrtWinGrantCleaner{Runner: runner, Timeout: timeout}
}

func (c *SrtWinGrantCleaner) run(srtWinPath string, args ...string) (string, string, error) {
	exe := strings.TrimSpace(srtWinPath)
	if exe == "" {
		return "", "", errors.New("srt-win path is empty")
	}
	runner := c.Runner
	if runner == nil {
		runner = execACLCommandRunner{}
	}
	timeout := c.Timeout
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	return runner.Run(ctx, exe, args, "", nil)
}

// ListPersistentGrants runs `srt-win status` and parses persistent grant roots.
func (c *SrtWinGrantCleaner) ListPersistentGrants(srtWinPath string) (PersistentGrantStatus, error) {
	stdout, stderr, err := c.run(srtWinPath, "status")
	if err != nil {
		detail := strings.TrimSpace(stderr)
		if detail == "" {
			detail = strings.TrimSpace(stdout)
		}
		if detail == "" {
			return PersistentGrantStatus{}, errors.New("srt-win status failed")
		}
		return PersistentGrantStatus{}, errors.New("srt-win status failed: " + detail)
	}
	return ParsePersistentGrantsStatusJSON([]byte(stdout))
}

// ForgetPersistentGrant runs `srt-win acl forget --json <path>` for one
// persistent root and accepts "removed" or "absent" as idempotent success.
func (c *SrtWinGrantCleaner) ForgetPersistentGrant(srtWinPath, root string) (GrantForgetResult, error) {
	path := normalizeGrantPath(root)
	if path == "" {
		return GrantForgetResult{}, errors.New("persistent grant root is empty")
	}
	stdout, stderr, err := c.run(srtWinPath, "acl", "forget", "--json", path)
	if err != nil {
		detail := strings.TrimSpace(stderr)
		if detail == "" {
			detail = strings.TrimSpace(stdout)
		}
		if detail == "" {
			return GrantForgetResult{}, errors.New("srt-win acl forget failed")
		}
		return GrantForgetResult{}, errors.New("srt-win acl forget failed: " + detail)
	}
	entries, perr := parseSrtWinStatuses(stdout, "removed", "absent")
	if perr != nil {
		return GrantForgetResult{}, errors.New("invalid srt-win acl forget output: " + perr.Error())
	}
	want := srtWinPathKey(path)
	for _, e := range entries {
		if srtWinPathKey(e.Path) == want {
			status := strings.ToLower(strings.TrimSpace(e.Status))
			if status != "removed" && status != "absent" {
				return GrantForgetResult{}, errors.New("unexpected srt-win acl forget status")
			}
			return GrantForgetResult{Path: path, Status: status}, nil
		}
	}
	return GrantForgetResult{}, errors.New("srt-win acl forget output missing target path")
}

type srtWinStatusGrantsJSON struct {
	User struct {
		PersistentGrants struct {
			State   string   `json:"state"`
			Roots   []string `json:"roots"`
			Pending []string `json:"pending"`
		} `json:"persistent_grants"`
	} `json:"user"`
}

// ParsePersistentGrantsStatusJSON parses `srt-win status` JSON and returns the
// normalized persistent grant view. Roots are normalized (extended prefix
// stripped, forward slashes converted, cleaned) and deduplicated in order.
func ParsePersistentGrantsStatusJSON(out []byte) (PersistentGrantStatus, error) {
	var st srtWinStatusGrantsJSON
	if err := json.Unmarshal(out, &st); err != nil {
		return PersistentGrantStatus{}, errors.New("srt-win status output is not valid JSON")
	}
	pg := st.User.PersistentGrants
	status := PersistentGrantStatus{
		State:   strings.ToLower(strings.TrimSpace(pg.State)),
		Roots:   normalizeGrantRootList(pg.Roots),
		Pending: normalizeGrantRootList(pg.Pending),
	}
	if status.State == "" {
		if len(status.Roots) > 0 {
			status.State = "present"
		} else {
			status.State = "none"
		}
	}
	return status, nil
}

func normalizeGrantRootList(in []string) []string {
	out := make([]string, 0, len(in))
	seen := make(map[string]struct{}, len(in))
	for _, raw := range in {
		p := normalizeGrantPath(raw)
		if p == "" {
			continue
		}
		key := strings.ToLower(p)
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, p)
	}
	return out
}
