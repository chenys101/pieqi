package sandbox

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

// normalizeGrantPath canonicalizes a persistent grant root path for ownership
// comparison and for passing to `srt-win acl forget`.
func normalizeGrantPath(raw string) string {
	p := strings.TrimSpace(raw)
	if p == "" {
		return ""
	}
	p = strings.TrimPrefix(p, `\\?\`)
	p = strings.ReplaceAll(p, "/", `\`)
	return filepath.Clean(p)
}

// DataRootGrantOwnership is the production GrantOwnership. It only claims
// ownership for roots recorded in pieqi's on-disk ledgers:
//   - <dataRoot>/sandbox/shared_roots.json (shared git roots granted once per repo)
//   - any path under <dataRoot>/sandbox/ (pieqi task private roots)
//
// Everything else is reported as ownership unknown (owned=false, known=false)
// and is never deleted by uninstall.
type DataRootGrantOwnership struct {
	dataRoot string
	mu       sync.Mutex
	loaded   bool
	shared   map[string]struct{}
}

// NewDataRootGrantOwnership constructs an ownership classifier for dataRoot.
func NewDataRootGrantOwnership(dataRoot string) *DataRootGrantOwnership {
	root := strings.TrimSpace(dataRoot)
	if root == "" {
		root = defaultGrantDataRoot(nil)
	}
	return &DataRootGrantOwnership{dataRoot: root}
}

// DefaultGrantOwnership constructs the production ownership classifier using
// PIEQI_HOME (or ~/.pieqi) as data root. getenv may be nil (uses os.Getenv).
func DefaultGrantOwnership(getenv func(string) string) GrantOwnership {
	return NewDataRootGrantOwnership(defaultGrantDataRoot(getenv))
}

func defaultGrantDataRoot(getenv func(string) string) string {
	if getenv == nil {
		getenv = os.Getenv
	}
	if h := strings.TrimSpace(getenv("PIEQI_HOME")); h != "" {
		return h
	}
	home, err := os.UserHomeDir()
	if err != nil || strings.TrimSpace(home) == "" {
		return "."
	}
	return filepath.Join(home, ".pieqi")
}

func (o *DataRootGrantOwnership) loadLocked() {
	if o.loaded {
		return
	}
	o.loaded = true
	o.shared = make(map[string]struct{})
	ledgerPath := filepath.Join(o.dataRoot, "sandbox", "shared_roots.json")
	b, err := os.ReadFile(ledgerPath)
	if err != nil {
		return
	}
	if len(strings.TrimSpace(string(b))) == 0 {
		return
	}
	var ledger struct {
		Repos map[string][]string `json:"repos"`
	}
	if err := json.Unmarshal(b, &ledger); err != nil {
		// Conservative: malformed ledger yields no shared-root ownership claims.
		return
	}
	for _, roots := range ledger.Repos {
		for _, r := range roots {
			p := normalizeGrantPath(r)
			if p == "" {
				continue
			}
			o.shared[strings.ToLower(p)] = struct{}{}
		}
	}
}

// Owns reports whether root belongs to pieqi. known=false means ownership is
// undetermined (conservative: never delete).
func (o *DataRootGrantOwnership) Owns(root string) (owned bool, known bool) {
	if o == nil {
		return false, false
	}
	p := normalizeGrantPath(root)
	if p == "" {
		return false, false
	}
	key := strings.ToLower(p)
	prefix := strings.ToLower(normalizeGrantPath(filepath.Join(o.dataRoot, "sandbox")))
	if key == prefix || strings.HasPrefix(key, prefix+`\`) {
		return true, true
	}
	o.mu.Lock()
	o.loadLocked()
	_, ok := o.shared[key]
	o.mu.Unlock()
	if ok {
		return true, true
	}
	return false, false
}
