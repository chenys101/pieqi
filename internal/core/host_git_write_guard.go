package core

import (
	"fmt"
	"strings"

	"pieqi/internal/sandbox"
)

// Task 2.3: host git write operations must fail closed while a sandbox session
// is active on the same canonical git-common-dir (same-repo single-session).
// The classifier is conservative: read-only subcommands used by core are
// allowlisted; unknown/mutating commands are treated as writes.

func gitSubcommand(args []string) (string, []string) {
	for i := 0; i < len(args); {
		a := args[i]
		switch a {
		case "--":
			if i+1 < len(args) {
				return args[i+1], args[i+2:]
			}
			return "", nil
		case "-C", "-c", "--git-dir", "--work-tree", "--namespace", "--config-env", "--exec-path":
			i += 2
			continue
		}
		if strings.HasPrefix(a, "-") {
			i++
			continue
		}
		return a, args[i+1:]
	}
	return "", nil
}

func firstGitPositional(args []string) string {
	for _, a := range args {
		if a == "--" || strings.HasPrefix(a, "-") {
			continue
		}
		return a
	}
	return ""
}

// gitArgsMutateRepo reports whether args invoke a repo-mutating git subcommand.
func gitArgsMutateRepo(args []string) bool {
	sub, rest := gitSubcommand(args)
	switch sub {
	case "":
		return false
	case "worktree":
		return firstGitPositional(rest) != "list"
	case "branch":
		for _, a := range rest {
			switch a {
			case "-l", "--list", "--show-current", "--contains", "--no-contains",
				"--merged", "--no-merged", "--points-at", "-a", "--all", "-r", "--remotes",
				"-v", "-vv", "--verbose":
				return false
			}
		}
		return firstGitPositional(rest) != ""
	case "symbolic-ref":
		n := 0
		for _, a := range rest {
			if a != "--" && !strings.HasPrefix(a, "-") {
				n++
			}
		}
		return n >= 2
	case "remote":
		sc := firstGitPositional(rest)
		return sc != "" && sc != "get-url" && sc != "show"
	case "tag":
		for _, a := range rest {
			if a == "-l" || a == "--list" {
				return false
			}
		}
		return firstGitPositional(rest) != ""
	case "config":
		for _, a := range rest {
			switch a {
			case "--get", "--get-all", "--get-regexp", "--list", "-l",
				"--show-origin", "--show-scope", "--name-only":
				return false
			}
		}
		return firstGitPositional(rest) != ""
	case "stash":
		sc := firstGitPositional(rest)
		return sc != "list" && sc != "show"
	case "reflog":
		sc := firstGitPositional(rest)
		return sc != "" && sc != "show"
	case "status", "diff", "show", "log", "rev-parse", "rev-list", "merge-base",
		"show-ref", "cat-file", "ls-files", "ls-tree", "check-ignore", "ls-remote",
		"for-each-ref", "describe", "blame", "grep", "name-rev", "whatchanged",
		"count-objects", "cherry", "range-diff", "shortlog", "show-branch",
		"verify-commit", "verify-tag", "merge-tree", "var", "version", "help":
		return false
	default:
		return true
	}
}

func ensureNoActiveSandboxSessionForHostGit(dir string) error {
	holder, err := sandbox.RepoSessionActive(hostGitDataRoot(), dir)
	if err != nil {
		return fmt.Errorf("host git write check failed: %w", err)
	}
	if holder != nil {
		return &sandbox.RepoSessionError{
			Code:         sandbox.RepoSessionCodeHostGitBlocked,
			HolderTaskID: holder.TaskID,
			Detail:       "host git write blocked while a sandbox session is active on this repository",
		}
	}
	return nil
}
