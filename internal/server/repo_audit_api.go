package server

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/mistergregg/unire/internal/gitprovider"
	"github.com/mistergregg/unire/internal/store"
)

const maxAuditRepos = 20

// auditReposHTTP runs a read-only audit of one repo (when req.Repo is given)
// or the repos visible to this git server's token (capped at maxAuditRepos).
func (s *Server) auditReposHTTP(w http.ResponseWriter, r *http.Request) {
	g, ok := s.lookup(w, r)
	if !ok {
		return
	}
	var req struct {
		Repo string `json:"repo"`
	}
	if r.ContentLength > 0 && !readJSON(w, r, &req) {
		return
	}
	p, err := s.provider(g)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	auditor, ok := gitprovider.AsRepoAuditor(p)
	if !ok {
		writeErr(w, http.StatusBadRequest, "this git server type does not support repo audits")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 40*time.Second)
	defer cancel()

	repo := strings.TrimSpace(req.Repo)
	if repo != "" {
		a, err := auditor.AuditRepo(ctx, repo)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"server":    g.Name,
			"audits":    []gitprovider.RepoAudit{a},
			"total":     1,
			"truncated": false,
		})
		return
	}

	repos, err := p.ListRepos(ctx, "")
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if len(repos) == 0 {
		writeJSON(w, http.StatusOK, map[string]any{
			"server":    g.Name,
			"audits":    []gitprovider.RepoAudit{},
			"total":     0,
			"truncated": false,
		})
		return
	}
	total := len(repos)
	truncated := total > maxAuditRepos
	if truncated {
		repos = repos[:maxAuditRepos]
	}
	names := make([]string, len(repos))
	for i, rr := range repos {
		names[i] = rr.FullName
	}
	audits, errs := auditRepoList(ctx, auditor, names)
	if len(audits) == 0 && len(errs) > 0 {
		writeErr(w, http.StatusBadRequest, errs[0])
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"server":    g.Name,
		"audits":    audits,
		"errors":    errs,
		"total":     total,
		"truncated": truncated,
	})
}

func auditRepoList(ctx context.Context, auditor gitprovider.RepoAuditor, names []string) ([]gitprovider.RepoAudit, []string) {
	type result struct {
		audit gitprovider.RepoAudit
		err   error
	}
	out := make([]result, len(names))
	sem := make(chan struct{}, 4)
	var wg sync.WaitGroup
	for i, name := range names {
		wg.Add(1)
		go func(idx int, fullName string) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			a, err := auditor.AuditRepo(ctx, fullName)
			out[idx] = result{audit: a, err: err}
		}(i, name)
	}
	wg.Wait()

	var audits []gitprovider.RepoAudit
	var errs []string
	for i, r := range out {
		if r.err != nil {
			errs = append(errs, fmt.Sprintf("%s: %s", names[i], r.err.Error()))
			continue
		}
		audits = append(audits, r.audit)
	}
	if audits == nil {
		audits = []gitprovider.RepoAudit{}
	}
	return audits, errs
}

// AuditRepos implements sessions.RepoAuditor for the agent's `unire repo-audit`
// brokered command. It performs only read-only API calls using saved tokens.
func (s *Server) AuditRepos(ctx context.Context, target string, sessionRepos []store.RepoRef) string {
	ctx, cancel := context.WithTimeout(ctx, 40*time.Second)
	defer cancel()

	target = strings.Trim(strings.TrimSpace(target), `"'`)
	if strings.EqualFold(target, "all") || (target == "" && len(sessionRepos) == 0) {
		return s.auditAllServerRepos(ctx)
	}
	if target == "" {
		return s.auditSessionRepos(ctx, sessionRepos)
	}
	return s.auditTargetRepo(ctx, target, sessionRepos)
}

func (s *Server) auditSessionRepos(ctx context.Context, refs []store.RepoRef) string {
	var audits []gitprovider.RepoAudit
	var notes []string
	for _, ref := range refs {
		if ref.ServerID != "" {
			if g, ok, err := s.store.GitServer(ref.ServerID); err == nil && ok {
				p, perr := s.provider(g)
				if perr != nil {
					notes = append(notes, fmt.Sprintf("%s: %s", ref.FullName, perr.Error()))
					continue
				}
				auditor, ok := gitprovider.AsRepoAuditor(p)
				if !ok {
					notes = append(notes, fmt.Sprintf("%s: server %s does not support repo audits", ref.FullName, g.Name))
					continue
				}
				a, aerr := auditor.AuditRepo(ctx, ref.FullName)
				if aerr != nil {
					notes = append(notes, fmt.Sprintf("%s: %s", ref.FullName, aerr.Error()))
					continue
				}
				audits = append(audits, a)
				continue
			}
		}
		// Fallback when ServerID is absent or removed: search configured servers.
		a, n := s.auditSingleAcrossServers(ctx, ref.FullName)
		if a != nil {
			audits = append(audits, *a)
		} else if n != "" {
			notes = append(notes, n)
		}
	}
	return formatAuditResponse(audits, notes, 0, false)
}

func (s *Server) auditTargetRepo(ctx context.Context, target string, sessionRepos []store.RepoRef) string {
	// Prefer a repo already attached to this session when it matches target.
	for _, ref := range sessionRepos {
		if strings.EqualFold(ref.FullName, target) || (!strings.Contains(target, "/") && strings.EqualFold(shortRepoName(ref.FullName), target)) {
			return s.auditSessionRepos(ctx, []store.RepoRef{ref})
		}
	}
	if strings.Contains(target, "/") {
		a, note := s.auditSingleAcrossServers(ctx, target)
		if a != nil {
			return gitprovider.FormatRepoAudits([]gitprovider.RepoAudit{*a})
		}
		if note != "" {
			return note
		}
		return "No connected git server could read " + target + "."
	}

	// Short name without owner: match against visible repos across configured servers.
	servers, err := s.store.GitServers()
	if err != nil || len(servers) == 0 {
		return "No git servers are configured."
	}
	type match struct {
		server store.GitServer
		name   string
	}
	var matches []match
	for _, g := range servers {
		p, err := s.provider(g)
		if err != nil {
			continue
		}
		list, err := p.ListRepos(ctx, target)
		if err != nil {
			continue
		}
		for _, r := range list {
			if strings.EqualFold(r.FullName, target) || strings.EqualFold(shortRepoName(r.FullName), target) {
				matches = append(matches, match{server: g, name: r.FullName})
			}
		}
	}
	switch len(matches) {
	case 0:
		return fmt.Sprintf("No repo matching %q was found on any connected git server.", target)
	case 1:
		p, err := s.provider(matches[0].server)
		if err != nil {
			return err.Error()
		}
		auditor, ok := gitprovider.AsRepoAuditor(p)
		if !ok {
			return matches[0].server.Name + " does not support repo audits."
		}
		a, err := auditor.AuditRepo(ctx, matches[0].name)
		if err != nil {
			return err.Error()
		}
		return gitprovider.FormatRepoAudits([]gitprovider.RepoAudit{a})
	default:
		names := make([]string, len(matches))
		for i, m := range matches {
			names[i] = m.name
		}
		return fmt.Sprintf("More than one repo matches %q: %s. Pass the full owner/name.", target, strings.Join(names, ", "))
	}
}

func (s *Server) auditSingleAcrossServers(ctx context.Context, fullName string) (*gitprovider.RepoAudit, string) {
	servers, err := s.store.GitServers()
	if err != nil || len(servers) == 0 {
		return nil, "No git servers are configured."
	}
	var lastErr string
	for _, g := range servers {
		p, err := s.provider(g)
		if err != nil {
			lastErr = err.Error()
			continue
		}
		auditor, ok := gitprovider.AsRepoAuditor(p)
		if !ok {
			continue
		}
		a, err := auditor.AuditRepo(ctx, fullName)
		if err == nil {
			return &a, ""
		}
		lastErr = err.Error()
	}
	if lastErr != "" {
		return nil, fmt.Sprintf("%s: %s", fullName, lastErr)
	}
	return nil, ""
}

func (s *Server) auditAllServerRepos(ctx context.Context) string {
	servers, err := s.store.GitServers()
	if err != nil || len(servers) == 0 {
		return "No git servers are configured."
	}
	var audits []gitprovider.RepoAudit
	var notes []string
	total := 0
	truncated := false
	seen := map[string]bool{}

	for _, g := range servers {
		p, err := s.provider(g)
		if err != nil {
			notes = append(notes, fmt.Sprintf("%s: %s", g.Name, err.Error()))
			continue
		}
		auditor, ok := gitprovider.AsRepoAuditor(p)
		if !ok {
			notes = append(notes, fmt.Sprintf("%s: does not support repo audits", g.Name))
			continue
		}
		repos, err := p.ListRepos(ctx, "")
		if err != nil {
			notes = append(notes, fmt.Sprintf("%s: %s", g.Name, err.Error()))
			continue
		}
		var names []string
		for _, r := range repos {
			key := g.ID + "\x00" + strings.ToLower(r.FullName)
			if seen[key] {
				continue
			}
			seen[key] = true
			total++
			if len(audits)+len(names) < maxAuditRepos {
				names = append(names, r.FullName)
			} else {
				truncated = true
			}
		}
		if len(names) > 0 {
			got, errs := auditRepoList(ctx, auditor, names)
			audits = append(audits, got...)
			notes = append(notes, errs...)
		}
	}
	return formatAuditResponse(audits, notes, total, truncated)
}

func formatAuditResponse(audits []gitprovider.RepoAudit, notes []string, total int, truncated bool) string {
	var parts []string
	if len(audits) > 0 {
		parts = append(parts, gitprovider.FormatRepoAudits(audits))
	}
	if truncated {
		parts = append(parts, fmt.Sprintf("Showing %d of %d visible repos. Pass \"owner/name\" to audit a specific repo.", len(audits), total))
	}
	if len(notes) > 0 {
		parts = append(parts, "Notes:\n- "+strings.Join(notes, "\n- "))
	}
	if len(parts) == 0 {
		return "No repositories found to audit."
	}
	return strings.Join(parts, "\n\n")
}

func shortRepoName(fullName string) string {
	if _, name, ok := strings.Cut(fullName, "/"); ok {
		return name
	}
	return fullName
}
