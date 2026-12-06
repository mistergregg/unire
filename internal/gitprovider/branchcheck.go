package gitprovider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

// BranchChecker is a provider that can tell whether a pushed branch can still
// become a pull request into base (empty means the repo's default branch).
type BranchChecker interface {
	// BranchReady reports whether branch exists on repo, differs from base (or
	// the repo's default branch when base is empty), has changes ahead of it
	// (when the server can tell), and does not already have an open pull
	// request into it. An error means the server could not be asked.
	BranchReady(ctx context.Context, repo, branch, base string) (bool, error)
}

// AsBranchChecker returns p's support for checking pushed branches, or false.
func AsBranchChecker(p any) (BranchChecker, bool) {
	b, ok := p.(BranchChecker)
	return b, ok
}

func isNotFound(err error) bool {
	var he *httpError
	return errors.As(err, &he) && he.Status == http.StatusNotFound
}

// ---- GitHub ----

func (g github) BranchReady(ctx context.Context, repo, branch, base string) (bool, error) {
	def, err := g.defaultBranch(ctx, repo)
	if err != nil {
		return true, err
	}
	if base == "" {
		base = def
	}
	if base == "" || branch == "" {
		return true, nil
	}
	if branch == base {
		return false, nil
	}
	var b struct {
		Name string `json:"name"`
	}
	err = g.c.getJSON(ctx, fmt.Sprintf("/repos/%s/branches/%s", repo, url.PathEscape(branch)), &b)
	if isNotFound(err) {
		return false, nil
	}
	if err != nil {
		return true, err
	}
	var cmp struct {
		Status  string `json:"status"`
		AheadBy int    `json:"ahead_by"`
	}
	if err := g.c.getJSON(ctx, fmt.Sprintf("/repos/%s/compare/%s...%s", repo, url.PathEscape(base), url.PathEscape(branch)), &cmp); err == nil && cmp.Status != "" && cmp.AheadBy == 0 {
		return false, nil
	}
	owner, _, _ := strings.Cut(repo, "/")
	var openPRs []ghPR
	q := url.Values{"head": {owner + ":" + branch}, "base": {base}, "state": {"open"}, "per_page": {"1"}}
	if err := g.c.getJSON(ctx, fmt.Sprintf("/repos/%s/pulls?%s", repo, q.Encode()), &openPRs); err == nil && len(openPRs) > 0 {
		return false, nil
	}
	return true, nil
}

// ---- Gitea and Forgejo ----

func (g gitea) BranchReady(ctx context.Context, repo, branch, base string) (bool, error) {
	var r struct {
		DefaultBranch string `json:"default_branch"`
	}
	if err := g.c.getJSON(ctx, "/repos/"+repo, &r); err != nil {
		return true, err
	}
	if base == "" {
		base = r.DefaultBranch
	}
	if base == "" || branch == "" {
		return true, nil
	}
	if branch == base {
		return false, nil
	}
	type giteaBranch struct {
		Commit struct {
			ID string `json:"id"`
		} `json:"commit"`
	}
	var b giteaBranch
	err := g.c.getJSON(ctx, fmt.Sprintf("/repos/%s/branches/%s", repo, url.PathEscape(branch)), &b)
	if isNotFound(err) {
		return false, nil
	}
	if err != nil {
		return true, err
	}
	var bb giteaBranch
	if err := g.c.getJSON(ctx, fmt.Sprintf("/repos/%s/branches/%s", repo, url.PathEscape(base)), &bb); err == nil && b.Commit.ID != "" && b.Commit.ID == bb.Commit.ID {
		return false, nil
	}
	var openPRs []ghPR
	if err := g.c.getJSON(ctx, fmt.Sprintf("/repos/%s/pulls?state=open&limit=50", repo), &openPRs); err == nil {
		for _, pr := range openPRs {
			if pr.Head.Ref == branch && pr.Base.Ref == base {
				return false, nil
			}
		}
	}
	return true, nil
}

// ---- GitLab ----

func (g gitlab) BranchReady(ctx context.Context, repo, branch, base string) (bool, error) {
	var r struct {
		DefaultBranch string `json:"default_branch"`
	}
	if err := g.c.getJSON(ctx, g.project(repo), &r); err != nil {
		return true, err
	}
	if base == "" {
		base = r.DefaultBranch
	}
	if base == "" || branch == "" {
		return true, nil
	}
	if branch == base {
		return false, nil
	}
	var b struct {
		Name string `json:"name"`
	}
	err := g.c.getJSON(ctx, fmt.Sprintf("%s/repository/branches/%s", g.project(repo), url.PathEscape(branch)), &b)
	if isNotFound(err) {
		return false, nil
	}
	if err != nil {
		return true, err
	}
	var cmp struct {
		Commits []json.RawMessage `json:"commits"`
	}
	q := url.Values{"from": {base}, "to": {branch}}
	if err := g.c.getJSON(ctx, fmt.Sprintf("%s/repository/compare?%s", g.project(repo), q.Encode()), &cmp); err == nil && cmp.Commits != nil && len(cmp.Commits) == 0 {
		return false, nil
	}
	var openMRs []glMR
	mq := url.Values{"state": {"opened"}, "source_branch": {branch}, "target_branch": {base}, "per_page": {"1"}}
	if err := g.c.getJSON(ctx, fmt.Sprintf("%s/merge_requests?%s", g.project(repo), mq.Encode()), &openMRs); err == nil && len(openMRs) > 0 {
		return false, nil
	}
	return true, nil
}
