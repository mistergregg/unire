package gitprovider

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

// RepoAudit is a read-only summary of a repository's visibility, default-branch
// protection, and collaborators.
type RepoAudit struct {
	FullName      string       `json:"fullName"`
	Private       bool         `json:"private"`
	Visibility    string       `json:"visibility,omitempty"` // e.g. "public", "private", "internal"
	Archived      bool         `json:"archived,omitempty"`
	DefaultBranch string       `json:"defaultBranch"`
	Protection    BranchRules  `json:"protection"`
	Collaborators AccessReport `json:"collaborators"`
}

// BranchRules describes whether a repository's default branch is protected and
// which rules apply. Known is false when the token was not allowed to read it.
type BranchRules struct {
	Known           bool     `json:"known"`
	Protected       bool     `json:"protected"`
	RequiresPR      bool     `json:"requiresPr,omitempty"`
	BlocksForcePush bool     `json:"blocksForcePush,omitempty"`
	BlocksDeletion  bool     `json:"blocksDeletion,omitempty"`
	RequiredChecks  []string `json:"requiredChecks,omitempty"`
	Rules           []string `json:"rules,omitempty"`
	Note            string   `json:"note,omitempty"`
}

// AccessReport lists the collaborators on a repository when the token is
// allowed to read them.
type AccessReport struct {
	Known   bool           `json:"known"`
	Members []Collaborator `json:"members,omitempty"`
	Note    string         `json:"note,omitempty"`
}

// Collaborator is one account with explicit access to a repository.
type Collaborator struct {
	Login string `json:"login"`
	Role  string `json:"role"`
}

// RepoAuditor is a provider that can perform a read-only audit of repository
// visibility, branch protection, and collaborators.
type RepoAuditor interface {
	AuditRepo(ctx context.Context, repo string) (RepoAudit, error)
}

// AsRepoAuditor returns p's support for auditing repositories, or false.
func AsRepoAuditor(p any) (RepoAuditor, bool) {
	a, ok := p.(RepoAuditor)
	return a, ok
}

// FormatRepoAudits renders a plain-text summary suitable for an agent reading
// the output of `unire repo-audit`.
func FormatRepoAudits(audits []RepoAudit) string {
	if len(audits) == 0 {
		return "No repositories found to audit."
	}
	var b strings.Builder
	for i, a := range audits {
		if i > 0 {
			b.WriteByte('\n')
		}
		vis := a.Visibility
		if vis == "" {
			if a.Private {
				vis = "private"
			} else {
				vis = "public"
			}
		}
		fmt.Fprintf(&b, "%s (%s", a.FullName, vis)
		if a.Archived {
			b.WriteString(", archived")
		}
		if a.DefaultBranch != "" {
			fmt.Fprintf(&b, ", default branch %s", a.DefaultBranch)
		}
		b.WriteString(")\n")

		switch {
		case !a.Protection.Known:
			fmt.Fprintf(&b, "  Branch protection: unknown (%s)\n", a.Protection.Note)
		case !a.Protection.Protected:
			b.WriteString("  Branch protection: NONE (default branch is unprotected)\n")
		default:
			b.WriteString("  Branch protection: PROTECTED")
			if len(a.Protection.Rules) > 0 {
				fmt.Fprintf(&b, " — %s", strings.Join(a.Protection.Rules, "; "))
			}
			b.WriteByte('\n')
			if a.Protection.Note != "" {
				fmt.Fprintf(&b, "    Note: %s\n", a.Protection.Note)
			}
		}

		switch {
		case !a.Collaborators.Known:
			fmt.Fprintf(&b, "  Collaborators: unknown (%s)\n", a.Collaborators.Note)
		case len(a.Collaborators.Members) == 0:
			b.WriteString("  Collaborators: none listed\n")
		default:
			parts := make([]string, 0, len(a.Collaborators.Members))
			for _, m := range a.Collaborators.Members {
				if m.Role != "" {
					parts = append(parts, fmt.Sprintf("%s (%s)", m.Login, m.Role))
				} else {
					parts = append(parts, m.Login)
				}
			}
			fmt.Fprintf(&b, "  Collaborators: %s\n", strings.Join(parts, ", "))
		}
	}
	return strings.TrimRight(b.String(), "\n")
}

func isForbiddenOrMissing(err error) (status int, ok bool) {
	var he *httpError
	if errors.As(err, &he) && (he.Status == http.StatusUnauthorized || he.Status == http.StatusForbidden || he.Status == http.StatusNotFound) {
		return he.Status, true
	}
	return 0, false
}

// ---- GitHub ----

func (g github) AuditRepo(ctx context.Context, repo string) (RepoAudit, error) {
	var info struct {
		FullName      string `json:"full_name"`
		Private       bool   `json:"private"`
		Visibility    string `json:"visibility"`
		Archived      bool   `json:"archived"`
		DefaultBranch string `json:"default_branch"`
	}
	if err := g.c.getJSON(ctx, "/repos/"+repo, &info); err != nil {
		return RepoAudit{}, fmt.Errorf("cannot read %s: %w", repo, err)
	}
	name := info.FullName
	if name == "" {
		name = repo
	}
	vis := info.Visibility
	if vis == "" {
		if info.Private {
			vis = "private"
		} else {
			vis = "public"
		}
	}
	out := RepoAudit{
		FullName:      name,
		Private:       info.Private,
		Visibility:    vis,
		Archived:      info.Archived,
		DefaultBranch: info.DefaultBranch,
	}
	if info.DefaultBranch != "" {
		out.Protection = g.auditBranch(ctx, name, info.DefaultBranch)
	} else {
		out.Protection = BranchRules{Known: true, Protected: false, Note: "repository has no default branch"}
	}
	out.Collaborators = g.auditCollaborators(ctx, name)
	return out, nil
}

func (g github) auditBranch(ctx context.Context, repo, branch string) BranchRules {
	var br struct {
		Protected bool `json:"protected"`
	}
	err := g.c.getJSON(ctx, fmt.Sprintf("/repos/%s/branches/%s", repo, url.PathEscape(branch)), &br)
	if err != nil {
		if _, ok := isForbiddenOrMissing(err); ok {
			return BranchRules{Known: false, Note: "token cannot read branch metadata (needs Contents: read)"}
		}
		return BranchRules{Known: false, Note: err.Error()}
	}

	rules := BranchRules{Known: true, Protected: br.Protected}
	// Repository rulesets are readable via /rules/branches/<branch>.
	var ruleset []struct {
		Type       string `json:"type"`
		Parameters struct {
			RequiredApprovingReviewCount *int `json:"required_approving_review_count"`
			DismissStaleReviewsOnPush    bool `json:"dismiss_stale_reviews_on_push"`
			StrictRequiredStatusChecks   bool `json:"strict_required_status_checks_policy"`
			RequiredStatusChecks         []struct {
				Context string `json:"context"`
			} `json:"required_status_checks"`
		} `json:"parameters"`
	}
	if rerr := g.c.getJSON(ctx, fmt.Sprintf("/repos/%s/rules/branches/%s", repo, url.PathEscape(branch)), &ruleset); rerr == nil && len(ruleset) > 0 {
		rules.Protected = true
		for _, r := range ruleset {
			switch r.Type {
			case "deletion":
				rules.BlocksDeletion = true
				rules.Rules = append(rules.Rules, "blocks deletion")
			case "non_fast_forward":
				rules.BlocksForcePush = true
				rules.Rules = append(rules.Rules, "blocks force-push")
			case "pull_request":
				rules.RequiresPR = true
				if r.Parameters.RequiredApprovingReviewCount != nil {
					rules.Rules = append(rules.Rules, fmt.Sprintf("requires pull request (%d approvals)", *r.Parameters.RequiredApprovingReviewCount))
				} else {
					rules.Rules = append(rules.Rules, "requires pull request")
				}
			case "required_status_checks":
				for _, c := range r.Parameters.RequiredStatusChecks {
					if c.Context != "" {
						rules.RequiredChecks = append(rules.RequiredChecks, c.Context)
					}
				}
				if len(rules.RequiredChecks) > 0 {
					rules.Rules = append(rules.Rules, "required checks: "+strings.Join(rules.RequiredChecks, ", "))
				} else {
					rules.Rules = append(rules.Rules, "requires status checks")
				}
			default:
				if r.Type != "" {
					rules.Rules = append(rules.Rules, strings.ReplaceAll(r.Type, "_", " "))
				}
			}
		}
		return rules
	}

	if !br.Protected {
		return rules
	}

	// Classic branch protection fallback when protected=true and no rulesets were returned.
	var classic struct {
		RequiredPullRequestReviews *struct {
			RequiredApprovingReviewCount int `json:"required_approving_review_count"`
		} `json:"required_pull_request_reviews"`
		RequiredStatusChecks *struct {
			Contexts []string `json:"contexts"`
		} `json:"required_status_checks"`
		AllowForcePushes *struct {
			Enabled bool `json:"enabled"`
		} `json:"allow_force_pushes"`
		AllowDeletions *struct {
			Enabled bool `json:"enabled"`
		} `json:"allow_deletions"`
	}
	if perr := g.c.getJSON(ctx, fmt.Sprintf("/repos/%s/branches/%s/protection", repo, url.PathEscape(branch)), &classic); perr != nil {
		if _, ok := isForbiddenOrMissing(perr); ok {
			rules.Note = "classic branch protection is enabled, but reading its rules needs Administration: read on the token"
		} else {
			rules.Note = perr.Error()
		}
		return rules
	}
	if classic.RequiredPullRequestReviews != nil {
		rules.RequiresPR = true
		rules.Rules = append(rules.Rules, fmt.Sprintf("requires pull request (%d approvals)", classic.RequiredPullRequestReviews.RequiredApprovingReviewCount))
	}
	if classic.AllowForcePushes != nil && !classic.AllowForcePushes.Enabled {
		rules.BlocksForcePush = true
		rules.Rules = append(rules.Rules, "blocks force-push")
	}
	if classic.AllowDeletions != nil && !classic.AllowDeletions.Enabled {
		rules.BlocksDeletion = true
		rules.Rules = append(rules.Rules, "blocks deletion")
	}
	if classic.RequiredStatusChecks != nil && len(classic.RequiredStatusChecks.Contexts) > 0 {
		rules.RequiredChecks = append(rules.RequiredChecks, classic.RequiredStatusChecks.Contexts...)
		rules.Rules = append(rules.Rules, "required checks: "+strings.Join(classic.RequiredStatusChecks.Contexts, ", "))
	}
	return rules
}

func (g github) auditCollaborators(ctx context.Context, repo string) AccessReport {
	var list []struct {
		Login       string `json:"login"`
		RoleName    string `json:"role_name"`
		Permissions struct {
			Admin    bool `json:"admin"`
			Maintain bool `json:"maintain"`
			Push     bool `json:"push"`
			Triage   bool `json:"triage"`
			Pull     bool `json:"pull"`
		} `json:"permissions"`
	}
	if err := g.c.getJSON(ctx, fmt.Sprintf("/repos/%s/collaborators?per_page=100", repo), &list); err != nil {
		if _, ok := isForbiddenOrMissing(err); ok {
			return AccessReport{Known: false, Note: "token cannot list collaborators (needs push/admin access or Administration: read)"}
		}
		return AccessReport{Known: false, Note: err.Error()}
	}
	members := make([]Collaborator, 0, len(list))
	for _, u := range list {
		role := u.RoleName
		if role == "" {
			switch {
			case u.Permissions.Admin:
				role = "admin"
			case u.Permissions.Maintain:
				role = "maintain"
			case u.Permissions.Push:
				role = "write"
			case u.Permissions.Triage:
				role = "triage"
			case u.Permissions.Pull:
				role = "read"
			}
		}
		members = append(members, Collaborator{Login: u.Login, Role: role})
	}
	return AccessReport{Known: true, Members: members}
}

// ---- Gitea and Forgejo ----

func (g gitea) AuditRepo(ctx context.Context, repo string) (RepoAudit, error) {
	var info struct {
		FullName      string `json:"full_name"`
		Private       bool   `json:"private"`
		Archived      bool   `json:"archived"`
		DefaultBranch string `json:"default_branch"`
		Owner         struct {
			Login    string `json:"login"`
			Username string `json:"username"`
		} `json:"owner"`
	}
	if err := g.c.getJSON(ctx, "/repos/"+repo, &info); err != nil {
		return RepoAudit{}, fmt.Errorf("cannot read %s: %w", repo, err)
	}
	name := info.FullName
	if name == "" {
		name = repo
	}
	vis := "public"
	if info.Private {
		vis = "private"
	}
	out := RepoAudit{
		FullName:      name,
		Private:       info.Private,
		Visibility:    vis,
		Archived:      info.Archived,
		DefaultBranch: info.DefaultBranch,
	}
	if info.DefaultBranch != "" {
		out.Protection = g.auditBranch(ctx, name, info.DefaultBranch)
	} else {
		out.Protection = BranchRules{Known: true, Protected: false, Note: "repository has no default branch"}
	}
	ownerLogin := info.Owner.Login
	if ownerLogin == "" {
		ownerLogin = info.Owner.Username
	}
	out.Collaborators = g.auditCollaborators(ctx, name, ownerLogin)
	return out, nil
}

func (g gitea) auditBranch(ctx context.Context, repo, branch string) BranchRules {
	var br struct {
		Protected bool `json:"protected"`
	}
	if err := g.c.getJSON(ctx, fmt.Sprintf("/repos/%s/branches/%s", repo, url.PathEscape(branch)), &br); err != nil {
		if _, ok := isForbiddenOrMissing(err); ok {
			return BranchRules{Known: false, Note: "token cannot read branch metadata"}
		}
		return BranchRules{Known: false, Note: err.Error()}
	}
	rules := BranchRules{Known: true, Protected: br.Protected}
	var prots []struct {
		BranchName            string   `json:"branch_name"`
		RuleName              string   `json:"rule_name"`
		EnablePush            bool     `json:"enable_push"`
		EnablePushWhitelist   bool     `json:"enable_push_whitelist"`
		EnableForcePush       bool     `json:"enable_force_push"`
		RequiredApprovals     int      `json:"required_approvals"`
		EnableStatusCheck     bool     `json:"enable_status_check"`
		StatusCheckContexts   []string `json:"status_check_contexts"`
		BlockOnRejectedReview bool     `json:"block_on_rejected_reviews"`
	}
	if err := g.c.getJSON(ctx, fmt.Sprintf("/repos/%s/branch_protections", repo), &prots); err == nil {
		for _, p := range prots {
			match := p.BranchName == branch || p.RuleName == branch || p.RuleName == "*"
			if !match {
				continue
			}
			rules.Protected = true
			if !p.EnablePush {
				rules.RequiresPR = true
				rules.Rules = append(rules.Rules, "blocks direct push")
			} else if p.EnablePushWhitelist {
				rules.Rules = append(rules.Rules, "restricts push to whitelist")
			}
			if !p.EnableForcePush {
				rules.BlocksForcePush = true
				rules.Rules = append(rules.Rules, "blocks force-push")
			}
			if p.RequiredApprovals > 0 {
				rules.RequiresPR = true
				rules.Rules = append(rules.Rules, fmt.Sprintf("requires %d approvals", p.RequiredApprovals))
			}
			if p.EnableStatusCheck && len(p.StatusCheckContexts) > 0 {
				rules.RequiredChecks = append(rules.RequiredChecks, p.StatusCheckContexts...)
				rules.Rules = append(rules.Rules, "required checks: "+strings.Join(p.StatusCheckContexts, ", "))
			}
		}
	} else if br.Protected {
		if _, ok := isForbiddenOrMissing(err); ok {
			rules.Note = "branch is protected, but reading protection rules requires repository admin access"
		}
	}
	return rules
}

func (g gitea) auditCollaborators(ctx context.Context, repo, owner string) AccessReport {
	var list []struct {
		Login    string `json:"login"`
		Username string `json:"username"`
	}
	if err := g.c.getJSON(ctx, fmt.Sprintf("/repos/%s/collaborators", repo), &list); err != nil {
		if _, ok := isForbiddenOrMissing(err); ok {
			return AccessReport{Known: false, Note: "token cannot list collaborators"}
		}
		return AccessReport{Known: false, Note: err.Error()}
	}
	members := make([]Collaborator, 0, len(list))
	for _, u := range list {
		login := u.Login
		if login == "" {
			login = u.Username
		}
		role := "collaborator"
		if owner != "" && strings.EqualFold(login, owner) {
			role = "owner"
		}
		members = append(members, Collaborator{Login: login, Role: role})
	}
	return AccessReport{Known: true, Members: members}
}

// ---- GitLab ----

func (g gitlab) AuditRepo(ctx context.Context, repo string) (RepoAudit, error) {
	var info struct {
		PathWithNamespace string `json:"path_with_namespace"`
		Visibility        string `json:"visibility"`
		Archived          bool   `json:"archived"`
		DefaultBranch     string `json:"default_branch"`
	}
	if err := g.c.getJSON(ctx, g.project(repo), &info); err != nil {
		return RepoAudit{}, fmt.Errorf("cannot read %s: %w", repo, err)
	}
	name := info.PathWithNamespace
	if name == "" {
		name = repo
	}
	out := RepoAudit{
		FullName:      name,
		Private:       info.Visibility == "private",
		Visibility:    info.Visibility,
		Archived:      info.Archived,
		DefaultBranch: info.DefaultBranch,
	}
	if info.DefaultBranch != "" {
		out.Protection = g.auditBranch(ctx, repo, info.DefaultBranch)
	} else {
		out.Protection = BranchRules{Known: true, Protected: false, Note: "repository has no default branch"}
	}
	out.Collaborators = g.auditCollaborators(ctx, repo)
	return out, nil
}

func (g gitlab) auditBranch(ctx context.Context, repo, branch string) BranchRules {
	var pb struct {
		AllowForcePush   bool `json:"allow_force_push"`
		PushAccessLevels []struct {
			AccessLevel int `json:"access_level"`
		} `json:"push_access_levels"`
		MergeAccessLevels []struct {
			AccessLevel int `json:"access_level"`
		} `json:"merge_access_levels"`
	}
	err := g.c.getJSON(ctx, g.project(repo)+"/protected_branches/"+url.PathEscape(branch), &pb)
	if err != nil {
		if status, ok := isForbiddenOrMissing(err); ok {
			if status == http.StatusNotFound {
				return BranchRules{Known: true, Protected: false}
			}
			return BranchRules{Known: false, Note: "token cannot read protected branches"}
		}
		return BranchRules{Known: false, Note: err.Error()}
	}
	rules := BranchRules{Known: true, Protected: true}
	if !pb.AllowForcePush {
		rules.BlocksForcePush = true
		rules.Rules = append(rules.Rules, "blocks force-push")
	}
	noPush := len(pb.PushAccessLevels) > 0
	for _, lvl := range pb.PushAccessLevels {
		if lvl.AccessLevel != 0 {
			noPush = false
			break
		}
	}
	if noPush {
		rules.RequiresPR = true
		rules.Rules = append(rules.Rules, "no direct push (merge requests only)")
	}
	return rules
}

func (g gitlab) auditCollaborators(ctx context.Context, repo string) AccessReport {
	var list []struct {
		Username    string `json:"username"`
		AccessLevel int    `json:"access_level"`
	}
	if err := g.c.getJSON(ctx, g.project(repo)+"/members/all?per_page=100", &list); err != nil {
		if _, ok := isForbiddenOrMissing(err); ok {
			return AccessReport{Known: false, Note: "token cannot list project members"}
		}
		return AccessReport{Known: false, Note: err.Error()}
	}
	members := make([]Collaborator, 0, len(list))
	for _, m := range list {
		members = append(members, Collaborator{Login: m.Username, Role: gitlabRole(m.AccessLevel)})
	}
	return AccessReport{Known: true, Members: members}
}

func gitlabRole(level int) string {
	switch {
	case level >= 50:
		return "owner"
	case level >= 40:
		return "maintainer"
	case level >= 30:
		return "developer"
	case level >= 20:
		return "reporter"
	case level >= 10:
		return "guest"
	default:
		return ""
	}
}
