package core

import (
	"context"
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

func branchArgsReadOnly(rest []string) bool {
	if len(rest) == 0 {
		return true
	}
	read := false
	listMode := false
	for i := 0; i < len(rest); {
		a := rest[i]
		switch {
		case a == "-l" || a == "--list":
			read = true
			listMode = true
			i++
		case a == "--show-current" || a == "-a" || a == "--all" || a == "-r" || a == "--remotes" ||
			a == "-v" || a == "-vv" || a == "--verbose" || a == "--no-color" || a == "--color" ||
			a == "--column" || a == "--no-column" || a == "--abbrev" || a == "--no-abbrev" ||
			a == "--omit-empty" || a == "-i" || a == "--ignore-case":
			read = true
			i++
		case a == "--contains" || a == "--no-contains" || a == "--merged" || a == "--no-merged" ||
			a == "--points-at" || a == "--sort" || a == "--format":
			read = true
			i++
			// Require a non-option value for value-taking filters; otherwise fail
			// closed so a swallowed "-l/--list" cannot switch on listMode later.
			if i >= len(rest) || strings.HasPrefix(rest[i], "-") {
				return false
			}
			i++
		case strings.HasPrefix(a, "--contains=") || strings.HasPrefix(a, "--no-contains=") ||
			strings.HasPrefix(a, "--merged=") || strings.HasPrefix(a, "--no-merged=") ||
			strings.HasPrefix(a, "--points-at=") || strings.HasPrefix(a, "--sort=") ||
			strings.HasPrefix(a, "--format="):
			read = true
			i++
		default:
			// Positional args are patterns only in explicit --list mode; any
			// other positional (e.g. `git branch -v newbranch`) may create/update
			// a branch and must be treated as a write.
			if listMode && !strings.HasPrefix(a, "-") {
				i++
				continue
			}
			return false
		}
	}
	return read
}

func isConfigKeyArg(a string) bool {
	return a != "" && !strings.HasPrefix(a, "-") && strings.Contains(a, ".")
}

func configArgsReadOnly(rest []string) bool {
	readFlag := false
	positional := 0
	lastPos := ""
	for i := 0; i < len(rest); i++ {
		a := rest[i]
		switch {
		case a == "--edit" || a == "-e" || a == "--unset" || a == "--unset-all" ||
			a == "--add" || a == "--replace-all" || a == "--remove-section" ||
			a == "--rename-section" || a == "--set":
			return false
		case a == "--get" || a == "--get-all" || a == "--get-regexp" || a == "--list" ||
			a == "-l" || a == "--show-origin" || a == "--show-scope" || a == "--name-only":
			readFlag = true
		case a == "--file" || a == "-f" || a == "--type" || a == "--default":
			if i+1 >= len(rest) {
				return false
			}
			i++
		case a == "--bool" || a == "--int" || a == "--path" || a == "--expiry-date" ||
			a == "--global" || a == "--system" || a == "--local" || a == "--worktree" ||
			a == "--includes" || a == "--no-includes":
		case strings.HasPrefix(a, "-"):
			// Unknown/abbreviated option: fail closed (git accepts long-option prefixes).
			return false
		default:
			positional++
			lastPos = a
		}
	}
	if readFlag {
		return positional <= 1
	}
	// Bare single key read only; new write subcommands like "config edit" have no dot.
	return positional == 1 && isConfigKeyArg(lastPos)
}

// gitArgsMutateRepo reports whether args invoke a repo-mutating git subcommand.
// Default is fail-closed (write); only explicitly verified read-only forms pass.
func gitArgsMutateRepo(args []string) bool {
	sub, rest := gitSubcommand(args)
	switch sub {
	case "":
		return false
	case "worktree":
		return firstGitPositional(rest) != "list"
	case "branch":
		return !branchArgsReadOnly(rest)
	case "symbolic-ref":
		positional := 0
		for _, a := range rest {
			switch a {
			case "--short", "--quiet", "-q", "--":
				continue
			}
			if strings.HasPrefix(a, "-") {
				// Unknown/abbreviated/delete options fail closed (e.g. -d, -dq, --del, --delete).
				return true
			}
			positional++
		}
		return positional >= 2
	case "remote":
		sc := firstGitPositional(rest)
		return sc != "" && sc != "get-url" && sc != "show"
	case "tag":
		// Parse only options before "--"; everything after "--" is a tag/ref
		// positional (never an option). Fail closed on any option other than
		// exact -l/--list, and on positional creation forms.
		sep := len(rest)
		for i, a := range rest {
			if a == "--" {
				sep = i
				break
			}
		}
		listMode := false
		for _, a := range rest[:sep] {
			if a == "-l" || a == "--list" {
				listMode = true
				continue
			}
			if strings.HasPrefix(a, "-") {
				return true
			}
			if listMode {
				continue // pattern for explicit --list
			}
			return true // tag <name> [commit] creates a tag
		}
		if listMode {
			return false // tag -l/--list [patterns] including after --
		}
		if sep < len(rest) {
			return len(rest)-sep-1 > 0
		}
		return false
	case "config":
		return !configArgsReadOnly(rest)
	case "stash":
		if len(rest) == 0 {
			return true // bare git stash is implicit push (write)
		}
		// Only the explicit first subcommand list/show are read-only; option
		// values (e.g. -m list) must not be mistaken for subcommands.
		return !(rest[0] == "list" || rest[0] == "show")
	case "merge-tree":
		// Modern merge-tree defaults to --write-tree (writes tree/conflict
		// objects into the object database); abbreviations are accepted by git.
		// Fail closed for all forms.
		return true
	case "reflog":
		sc := firstGitPositional(rest)
		return sc != "" && sc != "show"
	case "status", "diff", "show", "log", "rev-parse", "rev-list", "merge-base",
		"show-ref", "cat-file", "ls-files", "ls-tree", "check-ignore", "ls-remote",
		"for-each-ref", "describe", "blame", "grep", "name-rev", "whatchanged",
		"count-objects", "cherry", "range-diff", "shortlog", "show-branch",
		"verify-commit", "verify-tag", "var", "version", "help":
		for _, a := range rest {
			if a == "--output" || strings.HasPrefix(a, "--output=") {
				return true // writes output file
			}
			if sub == "cat-file" && (a == "--filters" || strings.HasPrefix(a, "--filters=")) {
				return true // runs smudge/clean filters
			}
		}
		return false
	default:
		return true
	}
}

type hostGitAllowedTaskKey struct{}

func withHostGitAllowedTask(ctx context.Context, taskID string) context.Context {
	taskID = strings.TrimSpace(taskID)
	if taskID == "" {
		return ctx
	}
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, hostGitAllowedTaskKey{}, taskID)
}

func hostGitAllowedTaskID(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	v, _ := ctx.Value(hostGitAllowedTaskKey{}).(string)
	return strings.TrimSpace(v)
}

func ensureNoActiveSandboxSessionForHostGit(ctx context.Context, dir string) error {
	holder, err := sandbox.RepoSessionActive(hostGitDataRoot(), dir)
	if err != nil {
		return fmt.Errorf("host git write check failed: %w", err)
	}
	if holder != nil {
		// Internal provisioning for the lock-holding task (e.g. creating its own
		// worktree after EnsureTaskReady acquired the lock) is allowed by task id.
		if allowed := hostGitAllowedTaskID(ctx); allowed != "" && holder.TaskID == allowed {
			return nil
		}
		return &sandbox.RepoSessionError{
			Code:         sandbox.RepoSessionCodeHostGitBlocked,
			HolderTaskID: holder.TaskID,
			Detail:       "host git write blocked while a sandbox session is active on this repository",
		}
	}
	return nil
}
