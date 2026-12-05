package gitprovider

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Archiver downloads a repo's files at a commit.
type Archiver interface {
	// Head returns the full commit SHA that ref points at: a branch, tag or SHA;
	// "" means the repo's default branch.
	Head(ctx context.Context, repo, ref string) (string, error)
	// Archive returns the repo's files at sha as a gzipped tar stream. The
	// caller closes it. Paths in the tar have one leading folder (as the
	// servers produce them), which the caller strips.
	Archive(ctx context.Context, repo, sha string) (io.ReadCloser, error)
}

// AsArchiver returns p's Archiver, or an error naming the server type when it has none.
func AsArchiver(p Provider) (Archiver, error) {
	if a, ok := p.(Archiver); ok {
		return a, nil
	}
	return nil, fmt.Errorf("this git server type (%T) cannot download repo files", p)
}

// archiveTimeout covers the whole download, body included: the API client's
// 20 s limit is too short for a tarball of a few MB on a slow link.
const archiveTimeout = 2 * time.Minute

// checkRepo rejects names that would not make a sensible API path.
func checkRepo(repo string) error {
	if strings.TrimSpace(repo) == "" {
		return errors.New("no repo given")
	}
	if strings.Contains(repo, "..") || strings.ContainsAny(repo, " \t\r\n?#") {
		return fmt.Errorf("bad repo name %q", repo)
	}
	return nil
}

// checkRef rejects refs and SHAs that could change the meaning of a path or
// command. "" is allowed when empty is true.
func checkRef(what, ref string, empty bool) error {
	if ref == "" {
		if empty {
			return nil
		}
		return fmt.Errorf("no %s given", what)
	}
	if strings.Contains(ref, "..") || strings.HasPrefix(ref, "-") || strings.ContainsAny(ref, " \t\r\n?#") {
		return fmt.Errorf("bad %s %q", what, ref)
	}
	return nil
}

// getStream GETs path and returns the reply body for the caller to read and
// close. Errors read like doJSON's.
func (c *client) getStream(ctx context.Context, path string) (io.ReadCloser, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+path, nil)
	if err != nil {
		return nil, err
	}
	for k, v := range c.header {
		req.Header[k] = v
	}
	hc := *c.http
	hc.Timeout = archiveTimeout
	resp, err := hc.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 300 {
		return resp.Body, nil
	}
	defer resp.Body.Close()
	reply, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	switch {
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
		return nil, &httpError{Status: resp.StatusCode, msg: "the server rejected the token (HTTP " + fmt.Sprint(resp.StatusCode) + ")" + serverReason(resp, reply)}
	case resp.StatusCode == http.StatusNotFound:
		return nil, &httpError{Status: resp.StatusCode, msg: "not found (HTTP 404): check the repo name, the commit and the token's access"}
	default:
		return nil, &httpError{Status: resp.StatusCode, msg: fmt.Sprintf("unexpected response (HTTP %d)", resp.StatusCode) + serverReason(resp, reply)}
	}
}

// noSHA is the error for a reply that names no commit.
func noSHA(repo, ref string) error {
	if ref == "" {
		ref = "the default branch"
	}
	return fmt.Errorf("%s: the server named no commit for %s", repo, ref)
}

// ---- GitHub ----

func (g github) Head(ctx context.Context, repo, ref string) (string, error) {
	if err := checkRepo(repo); err != nil {
		return "", err
	}
	if err := checkRef("ref", ref, true); err != nil {
		return "", err
	}
	if ref == "" {
		b, err := g.defaultBranch(ctx, repo)
		if err != nil {
			return "", err
		}
		if b == "" {
			return "", noSHA(repo, ref)
		}
		ref = b
	}
	var c struct {
		SHA string `json:"sha"`
	}
	if err := g.c.getJSON(ctx, "/repos/"+repo+"/commits/"+url.PathEscape(ref), &c); err != nil {
		return "", err
	}
	if c.SHA == "" {
		return "", noSHA(repo, ref)
	}
	return c.SHA, nil
}

// Archive follows GitHub's redirect to codeload. The Authorization header is
// dropped on that cross-host redirect, which is fine: the URL is signed.
func (g github) Archive(ctx context.Context, repo, sha string) (io.ReadCloser, error) {
	if err := checkRepo(repo); err != nil {
		return nil, err
	}
	if err := checkRef("commit", sha, false); err != nil {
		return nil, err
	}
	return g.c.getStream(ctx, "/repos/"+repo+"/tarball/"+url.PathEscape(sha))
}

// ---- Gitea and Forgejo ----

func (g gitea) Head(ctx context.Context, repo, ref string) (string, error) {
	if err := checkRepo(repo); err != nil {
		return "", err
	}
	if err := checkRef("ref", ref, true); err != nil {
		return "", err
	}
	// Without sha the list starts at the default branch.
	q := url.Values{"limit": {"1"}, "stat": {"false"}, "verification": {"false"}, "files": {"false"}}
	if ref != "" {
		q.Set("sha", ref)
	}
	var list []struct {
		SHA string `json:"sha"`
	}
	if err := g.c.getJSON(ctx, "/repos/"+repo+"/commits?"+q.Encode(), &list); err != nil {
		return "", err
	}
	if len(list) == 0 || list[0].SHA == "" {
		return "", noSHA(repo, ref)
	}
	return list[0].SHA, nil
}

func (g gitea) Archive(ctx context.Context, repo, sha string) (io.ReadCloser, error) {
	if err := checkRepo(repo); err != nil {
		return nil, err
	}
	if err := checkRef("commit", sha, false); err != nil {
		return nil, err
	}
	return g.c.getStream(ctx, "/repos/"+repo+"/archive/"+url.PathEscape(sha)+".tar.gz")
}

// ---- GitLab ----

func (g gitlab) Head(ctx context.Context, repo, ref string) (string, error) {
	if err := checkRepo(repo); err != nil {
		return "", err
	}
	if err := checkRef("ref", ref, true); err != nil {
		return "", err
	}
	if ref == "" {
		var p struct {
			DefaultBranch string `json:"default_branch"`
		}
		if err := g.c.getJSON(ctx, g.project(repo), &p); err != nil {
			return "", err
		}
		if p.DefaultBranch == "" {
			return "", noSHA(repo, ref)
		}
		ref = p.DefaultBranch
	}
	var c struct {
		ID string `json:"id"`
	}
	if err := g.c.getJSON(ctx, g.project(repo)+"/repository/commits/"+url.PathEscape(ref), &c); err != nil {
		return "", err
	}
	if c.ID == "" {
		return "", noSHA(repo, ref)
	}
	return c.ID, nil
}

func (g gitlab) Archive(ctx context.Context, repo, sha string) (io.ReadCloser, error) {
	if err := checkRepo(repo); err != nil {
		return nil, err
	}
	if err := checkRef("commit", sha, false); err != nil {
		return nil, err
	}
	return g.c.getStream(ctx, g.project(repo)+"/repository/archive.tar.gz?"+url.Values{"sha": {sha}}.Encode())
}
