// Package session describes what a coding session should do: which repos,
// which branch, which agent and prompt. It has no knowledge of Docker or git
// servers, so it can be reused by any runner or UI.
package session

import (
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
)

// Repo is one repository checked out in the session workspace.
type Repo struct {
	Name string // directory name under /workspace
	URL  string // clone URL as seen from inside the sandbox
	Base string // base branch to start from; empty means the remote default
	// LocalPath is set when the repo is a directory on the host. The runner
	// mounts it into the sandbox and URL points at the mount.
	LocalPath string
}

// Spec is a full session request.
type Spec struct {
	ID     string
	Task   string // human label, used in the branch name
	Agent  string // adapter name, e.g. "claude"
	Model  string // model name; empty means the agent's default
	Prompt string // empty means interactive
	Mode   string // "hands-off" or "ask-first"
	Repos  []Repo
	NoPush bool
	// Label is an optional task kind (e.g. "small-fix", "docs"), used to choose
	// the branch prefix when deriving a branch name.
	Label string
	// BranchName, when set, is the branch to use instead of one derived from the
	// task. A reply on an active task uses that branch; a new conversation or
	// fresh branch gets a name that no other conversation or pull request has.
	BranchName string
	// FreshBranch, when true, tells the runner to start BranchName from the
	// repo's base branch even if the workspace already has an earlier checkout.
	FreshBranch bool
}

// Branch returns the branch every repo in the session is checked out on.
func (s Spec) Branch() string {
	if s.BranchName != "" {
		return s.BranchName
	}
	return BranchName(s.Label, s.Task)
}

var (
	nonSlug    = regexp.MustCompile(`[^a-z0-9]+`)
	convPrefix = regexp.MustCompile(`^(feat|fix|docs|refactor|chore|ci|test|build|perf)(?:\([^)]+\))?:\s*(.*)$`)
)

// BranchName returns a standard <type>/<slug> branch name for a task label and title.
func BranchName(label, title string) string {
	kind, rest := splitBranchTitle(label, title)
	return kind + "/" + Slug(rest)
}

func splitBranchTitle(label, title string) (string, string) {
	trimmed := strings.TrimSpace(title)
	if m := convPrefix.FindStringSubmatch(strings.ToLower(trimmed)); len(m) == 3 {
		rest := strings.TrimSpace(trimmed[len(trimmed)-len(m[2]):])
		if rest == "" {
			rest = m[1]
		}
		return m[1], rest
	}
	switch label {
	case "small-fix":
		return "fix", trimmed
	case "docs":
		return "docs", trimmed
	case "refactor":
		return "refactor", trimmed
	case "deps":
		return "chore", trimmed
	}
	words := strings.Fields(nonSlug.ReplaceAllString(strings.ToLower(trimmed), " "))
	for _, w := range words {
		switch w {
		case "fix", "fixes", "fixed", "bug", "crash", "crashes", "broken", "error", "fail", "fails", "failing", "failure", "hotfix", "patch":
			return "fix", trimmed
		case "docs", "doc", "documentation", "readme":
			return "docs", trimmed
		case "refactor", "refactors", "cleanup", "simplify", "rename", "reorganize":
			return "refactor", trimmed
		case "chore", "deps", "dependency", "dependencies", "bump", "upgrade", "ci", "lint":
			return "chore", trimmed
		}
	}
	return "feat", trimmed
}

// Slug lowercases s and replaces runs of other characters with a dash,
// cutting at a word boundary when longer than 40 characters.
func Slug(s string) string {
	s = strings.Trim(nonSlug.ReplaceAllString(strings.ToLower(s), "-"), "-")
	if s == "" {
		return "task"
	}
	if len(s) > 40 {
		if i := strings.LastIndex(s[:41], "-"); i >= 12 {
			s = s[:i]
		} else {
			s = strings.Trim(s[:40], "-")
		}
	}
	return s
}

// ParseRepo parses "<url-or-path>[#base-branch]". An existing directory on
// the host becomes a LocalPath repo.
func ParseRepo(arg string) (Repo, error) {
	if strings.TrimSpace(arg) == "" {
		return Repo{}, fmt.Errorf("empty repo argument")
	}
	loc, base := arg, ""
	if i := strings.LastIndex(arg, "#"); i >= 0 {
		loc, base = arg[:i], arg[i+1:]
	}
	if loc == "" {
		return Repo{}, fmt.Errorf("repo %q has no location", arg)
	}
	name := repoName(loc)
	if fi, err := os.Stat(loc); err == nil && fi.IsDir() {
		abs, err := filepath.Abs(loc)
		if err != nil {
			return Repo{}, err
		}
		return Repo{Name: name, URL: "/remotes/" + name, Base: base, LocalPath: abs}, nil
	}
	return Repo{Name: name, URL: loc, Base: base}, nil
}

func repoName(loc string) string {
	loc = strings.ReplaceAll(loc, "\\", "/")
	loc = strings.TrimRight(loc, "/")
	loc = strings.TrimSuffix(loc, ".git")
	if i := strings.LastIndex(loc, ":"); i >= 0 && !strings.Contains(loc, "://") && !strings.HasPrefix(loc, "/") && len(loc) > 2 && loc[1] != ':' {
		loc = loc[i+1:] // scp-style git@host:owner/repo
	}
	n := path.Base(loc)
	if n == "." || n == "/" || n == "" {
		return "repo"
	}
	return Slug(n)
}
