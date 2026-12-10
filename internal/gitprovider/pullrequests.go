package gitprovider

import (
	"context"
	"fmt"
	"net/url"
	"sort"
	"strconv"
	"strings"
)

// Pull request states, the same for every server.
const (
	PROpen   = "open"
	PRMerged = "merged"
	PRClosed = "closed"
)

// Check states, the same for every server.
const (
	CheckPending = "pending"
	CheckSuccess = "success"
	CheckFailure = "failure"
)

// PullRequest is a pull request (a merge request on GitLab).
type PullRequest struct {
	Number  int    `json:"number"`
	Title   string `json:"title"`
	URL     string `json:"url"`
	State   string `json:"state"` // PROpen, PRMerged or PRClosed
	Branch  string `json:"branch"`
	Base    string `json:"base"`
	Draft   bool   `json:"draft"`
	Author  string `json:"author,omitempty"` // who opened it (a login), when the server says
	HeadSHA string `json:"-"`
	// MergeSHA is the commit this pull request became on its base branch, once
	// it is merged (a merge commit or a squash). Empty before that, and empty
	// when the server does not name one commit (a rebase often does not).
	MergeSHA string `json:"-"`
	// pipeline is GitLab's id for the pipeline whose jobs are the checks.
	pipeline int
}

// Check is one automated check (a build, a test run) on a pull request.
type Check struct {
	Name  string `json:"name"`
	State string `json:"state"` // CheckPending, CheckSuccess or CheckFailure
	URL   string `json:"url"`
	// JobID or RunID identify the job (or workflow run) behind the check, so its log can be read.
	JobID int64 `json:"-"`
	RunID int64 `json:"-"`
}

// Action is one workflow run on a commit: a GitHub Actions workflow, a GitLab
// pipeline, or a Gitea Actions run. It is the run as a whole, not each job.
type Action struct {
	Name  string `json:"name"`
	State string `json:"state"` // CheckPending, CheckSuccess or CheckFailure
	URL   string `json:"url,omitempty"`
	Event string `json:"event,omitempty"` // "pull_request", "push", when the server says
	RunID int64  `json:"-"`
}

// Comment is something said on a pull request: a conversation comment, a
// review, or a comment on a line of code.
type Comment struct {
	ID     string `json:"id"`
	Author string `json:"author"`
	Body   string `json:"body"`
	Path   string `json:"path,omitempty"` // the file, for a comment on code
	Line   int    `json:"line,omitempty"`
	URL    string `json:"url"`
	At     string `json:"at"` // as the server reports it
}

// PullRequests is what a provider can do with pull requests. Every provider
// implements it, but it is a separate interface so Provider stays small.
type PullRequests interface {
	// CreatePR opens a pull request from head into base (empty base: the repo's
	// default branch).
	CreatePR(ctx context.Context, repo, head, base, title, body string) (PullRequest, error)
	GetPR(ctx context.Context, repo string, number int) (PullRequest, error)
	Checks(ctx context.Context, repo string, pr PullRequest) ([]Check, error)
	Comments(ctx context.Context, repo string, number int) ([]Comment, error)
	// AddComment writes a conversation comment on the pull request.
	AddComment(ctx context.Context, repo string, number int, body string) error
	// SetPROpen closes a pull request (open false) or reopens it. Nothing is merged
	// or deleted.
	SetPROpen(ctx context.Context, repo string, number int, open bool) error
	// UpdatePR changes a pull request's title and description.
	UpdatePR(ctx context.Context, repo string, number int, title, body string) error
	// Actions lists the workflow runs for one commit. A server with none, or a
	// token that may not read them, returns an error the caller can ignore.
	Actions(ctx context.Context, repo, sha string) ([]Action, error)
}

// MergeCommitFinder is optional. A provider that can name the commit a merged
// pull request became on its base branch, when that commit is not already
// MergeSHA (a rebase, which often has no merge commit), implements it.
type MergeCommitFinder interface {
	MergeCommit(ctx context.Context, repo string, pr PullRequest) (string, error)
}

// ErrNoPullRequests is returned by AsPullRequests for a provider without them.
var ErrNoPullRequests = fmt.Errorf("this git server type cannot open pull requests")

// AsPullRequests returns p's pull request support.
func AsPullRequests(p Provider) (PullRequests, error) {
	if pr, ok := p.(PullRequests); ok {
		return pr, nil
	}
	return nil, ErrNoPullRequests
}

// ---- GitHub ----

func (g github) defaultBranch(ctx context.Context, repo string) (string, error) {
	var r struct {
		DefaultBranch string `json:"default_branch"`
	}
	if err := g.c.getJSON(ctx, "/repos/"+repo, &r); err != nil {
		return "", err
	}
	return r.DefaultBranch, nil
}

type ghPR struct {
	Number  int    `json:"number"`
	Title   string `json:"title"`
	HTMLURL string `json:"html_url"`
	State   string `json:"state"`
	Merged  bool   `json:"merged"`
	Draft   bool   `json:"draft"`
	User    struct {
		Login string `json:"login"`
	} `json:"user"`
	Head struct {
		Ref string `json:"ref"`
		SHA string `json:"sha"`
	} `json:"head"`
	Base struct {
		Ref string `json:"ref"`
	} `json:"base"`
	// GitHub fills this for an open pull request too, with a temporary merge
	// commit. It is only the commit on the base branch once the pull request
	// has actually merged.
	MergeCommitSHA string `json:"merge_commit_sha"`
}

func (p ghPR) pr() PullRequest {
	state := PROpen
	if p.Merged {
		state = PRMerged
	} else if p.State == "closed" {
		state = PRClosed
	}
	out := PullRequest{Number: p.Number, Title: p.Title, URL: p.HTMLURL, State: state, Branch: p.Head.Ref, Base: p.Base.Ref, Draft: p.Draft, Author: p.User.Login, HeadSHA: p.Head.SHA}
	if p.Merged {
		out.MergeSHA = p.MergeCommitSHA
	}
	return out
}

func (g github) CreatePR(ctx context.Context, repo, head, base, title, body string) (PullRequest, error) {
	if base == "" {
		var err error
		if base, err = g.defaultBranch(ctx, repo); err != nil {
			return PullRequest{}, err
		}
	}
	var p ghPR
	err := g.c.doJSON(ctx, "POST", "/repos/"+repo+"/pulls", map[string]any{"title": title, "head": head, "base": base, "body": body}, &p)
	return p.pr(), err
}

func (g github) GetPR(ctx context.Context, repo string, number int) (PullRequest, error) {
	var p ghPR
	err := g.c.getJSON(ctx, fmt.Sprintf("/repos/%s/pulls/%d", repo, number), &p)
	return p.pr(), err
}

func (g github) Checks(ctx context.Context, repo string, pr PullRequest) ([]Check, error) {
	var out []Check
	var runs struct {
		CheckRuns []struct {
			Name       string `json:"name"`
			Status     string `json:"status"`
			Conclusion string `json:"conclusion"`
			HTMLURL    string `json:"html_url"`
			ID         int64  `json:"id"`
		} `json:"check_runs"`
	}
	runsErr := g.c.getJSON(ctx, fmt.Sprintf("/repos/%s/commits/%s/check-runs?per_page=100", repo, pr.HeadSHA), &runs)
	if runsErr == nil {
		for _, r := range runs.CheckRuns {
			out = append(out, Check{Name: r.Name, State: runState(r.Status, r.Conclusion), URL: r.HTMLURL, JobID: r.ID})
		}
	} else if wf, err := g.workflowRunChecks(ctx, repo, pr.HeadSHA); err == nil {
		// A fine-grained token has no Checks permission, so the check runs are refused;
		// the workflow runs (Actions, read-only) say the same for GitHub Actions.
		out = append(out, wf...)
		runsErr = nil
	}
	// Older integrations report commit statuses rather than check runs.
	var st struct {
		Statuses []struct {
			Context   string `json:"context"`
			State     string `json:"state"`
			TargetURL string `json:"target_url"`
		} `json:"statuses"`
	}
	statusErr := g.c.getJSON(ctx, fmt.Sprintf("/repos/%s/commits/%s/status", repo, pr.HeadSHA), &st)
	if statusErr == nil {
		for _, s := range st.Statuses {
			out = append(out, Check{Name: s.Context, State: statusState(s.State), URL: s.TargetURL})
		}
	}
	if runsErr != nil && statusErr != nil {
		return nil, runsErr
	}
	return out, nil
}

// workflowRunChecks reads a commit's GitHub Actions workflow runs as checks.
func (g github) workflowRunChecks(ctx context.Context, repo, sha string) ([]Check, error) {
	acts, err := g.workflowActions(ctx, repo, sha)
	if err != nil {
		return nil, err
	}
	var out []Check
	for _, a := range acts {
		out = append(out, Check{Name: a.Name, State: a.State, URL: a.URL, RunID: a.RunID})
	}
	return out, nil
}

// Actions lists the GitHub Actions workflow runs for one commit, newest run of
// each workflow first.
func (g github) Actions(ctx context.Context, repo, sha string) ([]Action, error) {
	return g.workflowActions(ctx, repo, sha)
}

func (g github) workflowActions(ctx context.Context, repo, sha string) ([]Action, error) {
	if sha == "" {
		return nil, nil
	}
	var res struct {
		Runs []struct {
			Name       string `json:"name"`
			Status     string `json:"status"`
			Conclusion string `json:"conclusion"`
			HTMLURL    string `json:"html_url"`
			ID         int64  `json:"id"`
			Event      string `json:"event"`
		} `json:"workflow_runs"`
	}
	if err := g.c.getJSON(ctx, fmt.Sprintf("/repos/%s/actions/runs?head_sha=%s&per_page=30", repo, url.QueryEscape(sha)), &res); err != nil {
		return nil, err
	}
	var out []Action
	for _, r := range res.Runs {
		name := r.Name
		if name == "" {
			name = "workflow"
		}
		out = append(out, Action{Name: name, State: runState(r.Status, r.Conclusion), URL: r.HTMLURL, Event: r.Event, RunID: r.ID})
	}
	return newestNamed(out), nil
}

// MergeCommit is the commit a merged pull request became on its base branch.
// The pull request's own merge SHA is used when GitHub recorded one. A rebase
// often records none, so the newest commit on the base branch whose message
// names the pull request is used instead.
func (g github) MergeCommit(ctx context.Context, repo string, pr PullRequest) (string, error) {
	if pr.MergeSHA != "" {
		return pr.MergeSHA, nil
	}
	if pr.State != PRMerged || pr.Number == 0 || pr.Base == "" {
		return "", nil
	}
	var commits []struct {
		SHA    string `json:"sha"`
		Commit struct {
			Message string `json:"message"`
		} `json:"commit"`
	}
	if err := g.c.getJSON(ctx, fmt.Sprintf("/repos/%s/commits?sha=%s&per_page=30", repo, url.QueryEscape(pr.Base)), &commits); err != nil {
		return "", err
	}
	for _, c := range commits {
		if mentionsPR(c.Commit.Message, pr.Number) && c.SHA != "" {
			return c.SHA, nil
		}
	}
	return "", nil
}

// runState maps a check run's (or workflow run's) status and conclusion to a check state.
func runState(status, conclusion string) string {
	if status != "completed" {
		return CheckPending
	}
	switch conclusion {
	case "success", "neutral", "skipped":
		return CheckSuccess
	}
	return CheckFailure
}

// statusState maps a commit status ("success", "pending", "failure", "error")
// to a check state.
func statusState(s string) string {
	switch s {
	case "success":
		return CheckSuccess
	case "failure", "error":
		return CheckFailure
	}
	return CheckPending
}

type ghComment struct {
	ID      int64  `json:"id"`
	Body    string `json:"body"`
	Path    string `json:"path"`
	Line    int    `json:"line"`
	HTMLURL string `json:"html_url"`
	At      string `json:"created_at"`
	Submit  string `json:"submitted_at"`
	User    struct {
		Login string `json:"login"`
	} `json:"user"`
}

func (c ghComment) comment() Comment {
	at := c.At
	if at == "" {
		at = c.Submit
	}
	return Comment{ID: fmt.Sprint(c.ID), Author: c.User.Login, Body: strings.TrimSpace(c.Body), Path: c.Path, Line: c.Line, URL: c.HTMLURL, At: at}
}

func (g github) Comments(ctx context.Context, repo string, number int) ([]Comment, error) {
	var out []Comment
	for _, path := range []string{"/issues/%d/comments", "/pulls/%d/reviews", "/pulls/%d/comments"} {
		var list []ghComment
		if err := g.c.getJSON(ctx, fmt.Sprintf("/repos/%s"+path+"?per_page=100", repo, number), &list); err != nil {
			return nil, err
		}
		for _, c := range list {
			if cm := c.comment(); cm.Body != "" {
				out = append(out, cm)
			}
		}
	}
	return sortByTime(out), nil
}

func (g github) AddComment(ctx context.Context, repo string, number int, body string) error {
	return g.c.doJSON(ctx, "POST", fmt.Sprintf("/repos/%s/issues/%d/comments", repo, number), map[string]string{"body": body}, nil)
}

// ---- Gitea and Forgejo ----

func (g gitea) CreatePR(ctx context.Context, repo, head, base, title, body string) (PullRequest, error) {
	if base == "" {
		var r struct {
			DefaultBranch string `json:"default_branch"`
		}
		if err := g.c.getJSON(ctx, "/repos/"+repo, &r); err != nil {
			return PullRequest{}, err
		}
		base = r.DefaultBranch
	}
	var p ghPR // Gitea's pull request has the same fields
	err := g.c.doJSON(ctx, "POST", "/repos/"+repo+"/pulls", map[string]any{"title": title, "head": head, "base": base, "body": body}, &p)
	return p.pr(), err
}

func (g gitea) GetPR(ctx context.Context, repo string, number int) (PullRequest, error) {
	var p ghPR
	err := g.c.getJSON(ctx, fmt.Sprintf("/repos/%s/pulls/%d", repo, number), &p)
	return p.pr(), err
}

func (g gitea) Checks(ctx context.Context, repo string, pr PullRequest) ([]Check, error) {
	var st struct {
		Statuses []struct {
			Context   string `json:"context"`
			Status    string `json:"status"`
			TargetURL string `json:"target_url"`
		} `json:"statuses"`
	}
	if err := g.c.getJSON(ctx, fmt.Sprintf("/repos/%s/commits/%s/status", repo, pr.HeadSHA), &st); err != nil {
		return nil, err
	}
	var out []Check
	for _, s := range st.Statuses {
		out = append(out, Check{Name: s.Context, State: statusState(s.Status), URL: s.TargetURL})
	}
	return out, nil
}

// Actions lists Gitea or Forgejo Actions runs for one commit. Servers that
// have no Actions API answer 404, which the caller treats as no runs.
func (g gitea) Actions(ctx context.Context, repo, sha string) ([]Action, error) {
	if sha == "" {
		return nil, nil
	}
	var res struct {
		Runs []struct {
			Title   string `json:"title"`
			Name    string `json:"name"`
			Status  string `json:"status"`
			HTMLURL string `json:"html_url"`
			Event   string `json:"event"`
			HeadSHA string `json:"head_sha"`
			ID      int64  `json:"id"`
		} `json:"workflow_runs"`
	}
	q := url.Values{"limit": {"50"}}
	if err := g.c.getJSON(ctx, "/repos/"+repo+"/actions/runs?"+q.Encode(), &res); err != nil {
		return nil, err
	}
	var out []Action
	for _, r := range res.Runs {
		if r.HeadSHA != sha {
			continue
		}
		name := r.Name
		if name == "" {
			name = r.Title
		}
		if name == "" {
			name = "workflow"
		}
		out = append(out, Action{Name: name, State: giteaRunState(r.Status), URL: r.HTMLURL, Event: r.Event, RunID: r.ID})
	}
	return newestNamed(out), nil
}

// MergeCommit is the commit a merged pull request became on its base branch.
func (g gitea) MergeCommit(ctx context.Context, repo string, pr PullRequest) (string, error) {
	if pr.MergeSHA != "" {
		return pr.MergeSHA, nil
	}
	if pr.State != PRMerged || pr.Number == 0 || pr.Base == "" {
		return "", nil
	}
	q := url.Values{"limit": {"30"}, "stat": {"false"}, "verification": {"false"}, "files": {"false"}, "sha": {pr.Base}}
	var commits []struct {
		SHA    string `json:"sha"`
		Commit struct {
			Message string `json:"message"`
		} `json:"commit"`
	}
	if err := g.c.getJSON(ctx, "/repos/"+repo+"/commits?"+q.Encode(), &commits); err != nil {
		return "", err
	}
	for _, c := range commits {
		if mentionsPR(c.Commit.Message, pr.Number) && c.SHA != "" {
			return c.SHA, nil
		}
	}
	return "", nil
}

func giteaRunState(status string) string {
	switch status {
	case "success", "skipped":
		return CheckSuccess
	case "failure", "cancelled", "canceled":
		return CheckFailure
	}
	return CheckPending
}

func (g gitea) Comments(ctx context.Context, repo string, number int) ([]Comment, error) {
	var out []Comment
	var issue []ghComment
	if err := g.c.getJSON(ctx, fmt.Sprintf("/repos/%s/issues/%d/comments", repo, number), &issue); err != nil {
		return nil, err
	}
	for _, c := range issue {
		if cm := c.comment(); cm.Body != "" {
			out = append(out, cm)
		}
	}
	var reviews []ghComment
	if err := g.c.getJSON(ctx, fmt.Sprintf("/repos/%s/pulls/%d/reviews", repo, number), &reviews); err == nil {
		for _, r := range reviews {
			if cm := r.comment(); cm.Body != "" {
				out = append(out, cm)
			}
			var inline []struct {
				ghComment
				Position int `json:"position"`
			}
			if g.c.getJSON(ctx, fmt.Sprintf("/repos/%s/pulls/%d/reviews/%d/comments", repo, number, r.ID), &inline) == nil {
				for _, c := range inline {
					cm := c.comment()
					if cm.Line == 0 {
						cm.Line = c.Position
					}
					if cm.Body != "" {
						out = append(out, cm)
					}
				}
			}
		}
	}
	return sortByTime(out), nil
}

func (g gitea) AddComment(ctx context.Context, repo string, number int, body string) error {
	return g.c.doJSON(ctx, "POST", fmt.Sprintf("/repos/%s/issues/%d/comments", repo, number), map[string]string{"body": body}, nil)
}

// ---- GitLab ----

func (g gitlab) project(repo string) string { return "/projects/" + url.PathEscape(repo) }

type glMR struct {
	IID             int    `json:"iid"`
	Title           string `json:"title"`
	WebURL          string `json:"web_url"`
	State           string `json:"state"`
	Draft           bool   `json:"draft"`
	SHA             string `json:"sha"`
	MergeCommitSHA  string `json:"merge_commit_sha"`
	SquashCommitSHA string `json:"squash_commit_sha"`
	SourceBranch    string `json:"source_branch"`
	TargetBranch    string `json:"target_branch"`
	Author          struct {
		Username string `json:"username"`
	} `json:"author"`
	HeadPipeline *struct {
		ID int `json:"id"`
	} `json:"head_pipeline"`
}

func (m glMR) pr() PullRequest {
	state := PROpen
	switch m.State {
	case "merged":
		state = PRMerged
	case "closed", "locked":
		state = PRClosed
	}
	p := PullRequest{Number: m.IID, Title: m.Title, URL: m.WebURL, State: state, Branch: m.SourceBranch, Base: m.TargetBranch, Draft: m.Draft, Author: m.Author.Username, HeadSHA: m.SHA}
	if m.HeadPipeline != nil {
		p.pipeline = m.HeadPipeline.ID
	}
	if state == PRMerged {
		p.MergeSHA = m.SquashCommitSHA
		if p.MergeSHA == "" {
			p.MergeSHA = m.MergeCommitSHA
		}
	}
	return p
}

func (g gitlab) CreatePR(ctx context.Context, repo, head, base, title, body string) (PullRequest, error) {
	if base == "" {
		var r struct {
			DefaultBranch string `json:"default_branch"`
		}
		if err := g.c.getJSON(ctx, g.project(repo), &r); err != nil {
			return PullRequest{}, err
		}
		base = r.DefaultBranch
	}
	var m glMR
	err := g.c.doJSON(ctx, "POST", g.project(repo)+"/merge_requests", map[string]any{"source_branch": head, "target_branch": base, "title": title, "description": body}, &m)
	return m.pr(), err
}

func (g gitlab) GetPR(ctx context.Context, repo string, number int) (PullRequest, error) {
	var m glMR
	err := g.c.getJSON(ctx, fmt.Sprintf("%s/merge_requests/%d", g.project(repo), number), &m)
	return m.pr(), err
}

func (g gitlab) Checks(ctx context.Context, repo string, pr PullRequest) ([]Check, error) {
	if pr.pipeline == 0 {
		return nil, nil
	}
	var jobs []struct {
		Name   string `json:"name"`
		Status string `json:"status"`
		WebURL string `json:"web_url"`
		ID     int64  `json:"id"`
	}
	if err := g.c.getJSON(ctx, fmt.Sprintf("%s/pipelines/%d/jobs?per_page=100", g.project(repo), pr.pipeline), &jobs); err != nil {
		return nil, err
	}
	var out []Check
	for _, j := range jobs {
		out = append(out, Check{Name: j.Name, State: gitlabState(j.Status), URL: j.WebURL, JobID: j.ID})
	}
	return out, nil
}

// Actions lists the pipelines for one commit. A pipeline is GitLab's workflow run.
func (g gitlab) Actions(ctx context.Context, repo, sha string) ([]Action, error) {
	if sha == "" {
		return nil, nil
	}
	var pipes []struct {
		ID     int64  `json:"id"`
		Status string `json:"status"`
		WebURL string `json:"web_url"`
		Name   string `json:"name"`
		Source string `json:"source"`
	}
	if err := g.c.getJSON(ctx, fmt.Sprintf("%s/pipelines?sha=%s&per_page=20", g.project(repo), url.QueryEscape(sha)), &pipes); err != nil {
		return nil, err
	}
	var out []Action
	for _, p := range pipes {
		name := p.Name
		if name == "" {
			name = "pipeline"
		}
		out = append(out, Action{Name: name, State: gitlabState(p.Status), URL: p.WebURL, Event: p.Source, RunID: p.ID})
	}
	return newestNamed(out), nil
}

func gitlabState(status string) string {
	switch status {
	case "success", "skipped":
		return CheckSuccess
	case "failed", "canceled":
		return CheckFailure
	}
	return CheckPending
}

func (g gitlab) Comments(ctx context.Context, repo string, number int) ([]Comment, error) {
	var notes []struct {
		ID     int64  `json:"id"`
		Body   string `json:"body"`
		System bool   `json:"system"`
		At     string `json:"created_at"`
		Author struct {
			Username string `json:"username"`
		} `json:"author"`
		Position *struct {
			NewPath string `json:"new_path"`
			NewLine int    `json:"new_line"`
		} `json:"position"`
	}
	if err := g.c.getJSON(ctx, fmt.Sprintf("%s/merge_requests/%d/notes?per_page=100&sort=asc", g.project(repo), number), &notes); err != nil {
		return nil, err
	}
	var out []Comment
	for _, n := range notes {
		if n.System || strings.TrimSpace(n.Body) == "" {
			continue
		}
		c := Comment{ID: fmt.Sprint(n.ID), Author: n.Author.Username, Body: strings.TrimSpace(n.Body), At: n.At}
		if n.Position != nil {
			c.Path, c.Line = n.Position.NewPath, n.Position.NewLine
		}
		out = append(out, c)
	}
	return sortByTime(out), nil
}

func (g gitlab) AddComment(ctx context.Context, repo string, number int, body string) error {
	return g.c.doJSON(ctx, "POST", fmt.Sprintf("%s/merge_requests/%d/notes", g.project(repo), number), map[string]string{"body": body}, nil)
}

// sortByTime orders comments oldest first (servers report ISO 8601 times).
func sortByTime(c []Comment) []Comment {
	sort.SliceStable(c, func(i, j int) bool { return c[i].At < c[j].At })
	return c
}

// newestNamed keeps the first run of each workflow and event. Servers list
// newest first, so a rerun does not add a second line for the same workflow.
func newestNamed(actions []Action) []Action {
	if len(actions) == 0 {
		return actions
	}
	seen := map[string]bool{}
	out := make([]Action, 0, len(actions))
	for _, a := range actions {
		key := a.Name + "\n" + a.Event
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, a)
	}
	return out
}

// mentionsPR reports whether a commit message names this pull request, and not
// a longer number that only starts with the same digits.
func mentionsPR(message string, number int) bool {
	needle := "#" + strconv.Itoa(number)
	rest := message
	for {
		i := strings.Index(rest, needle)
		if i < 0 {
			return false
		}
		end := i + len(needle)
		if end >= len(rest) || rest[end] < '0' || rest[end] > '9' {
			return true
		}
		rest = rest[end:]
	}
}

// ---- closing and reopening ----

func (g github) SetPROpen(ctx context.Context, repo string, number int, open bool) error {
	return g.c.doJSON(ctx, "PATCH", fmt.Sprintf("/repos/%s/pulls/%d", repo, number), map[string]string{"state": openWord(open)}, nil)
}

func (g gitea) SetPROpen(ctx context.Context, repo string, number int, open bool) error {
	return g.c.doJSON(ctx, "PATCH", fmt.Sprintf("/repos/%s/pulls/%d", repo, number), map[string]string{"state": openWord(open)}, nil)
}

func (g gitlab) SetPROpen(ctx context.Context, repo string, number int, open bool) error {
	event := "close"
	if open {
		event = "reopen"
	}
	return g.c.doJSON(ctx, "PUT", fmt.Sprintf("%s/merge_requests/%d", g.project(repo), number), map[string]string{"state_event": event}, nil)
}

func openWord(open bool) string {
	if open {
		return "open"
	}
	return "closed"
}

// ---- changing the title and description ----

func (g github) UpdatePR(ctx context.Context, repo string, number int, title, body string) error {
	return g.c.doJSON(ctx, "PATCH", fmt.Sprintf("/repos/%s/pulls/%d", repo, number), map[string]string{"title": title, "body": body}, nil)
}

func (g gitea) UpdatePR(ctx context.Context, repo string, number int, title, body string) error {
	return g.c.doJSON(ctx, "PATCH", fmt.Sprintf("/repos/%s/pulls/%d", repo, number), map[string]string{"title": title, "body": body}, nil)
}

func (g gitlab) UpdatePR(ctx context.Context, repo string, number int, title, body string) error {
	return g.c.doJSON(ctx, "PUT", fmt.Sprintf("%s/merge_requests/%d", g.project(repo), number), map[string]string{"title": title, "description": body}, nil)
}
