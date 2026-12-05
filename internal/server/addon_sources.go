package server

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/mistergregg/unire/addons"
	"github.com/mistergregg/unire/internal/gitprovider"
)

// Add-on sources are repos the owner adds in Settings. Each is pinned to the
// commit it was fetched at (an update is the owner's choice) and kept, unpacked,
// under <data>/addon-sources. Unire has no add-ons of its own: every add-on
// comes from a source.

// defaultAddonRepo is the add-on source every install has, on github.com,
// read without a token (it is public). It cannot be removed; more sources can
// be added next to it.
const defaultAddonRepo = "mistergregg/unire-addons"

// addonDefault is the default source as this server uses it. BaseURL is the
// GitHub address ("" for github.com; tests point it at a fake).
type addonDefault struct {
	Repo    string
	BaseURL string
}

// isDefault reports whether src is the default source: it has no git server
// (it is read from github.com without a token).
func (s *Server) isDefault(serverID, repo string) bool {
	return s.addonDefault.Repo != "" && serverID == "" && strings.EqualFold(repo, s.addonDefault.Repo)
}

// addonSource is one source, as kept in the "addon_sources" setting (a JSON list).
type addonSource struct {
	ServerID  string    `json:"serverId"`
	Repo      string    `json:"repo"`
	SHA       string    `json:"sha"`
	FetchedAt time.Time `json:"fetchedAt"`
}

// Limits on what a source may hold.
var (
	maxSourceBytes    int64 = 64 << 20
	maxSourceFiles          = 5000
	addonFetchTimeout       = 3 * time.Minute
)

var repoName = regexp.MustCompile(`^[A-Za-z0-9._-]+(/[A-Za-z0-9._-]+)+$`)

// addonSources is the sources in order: the default one first (until it is
// fetched it has no commit), then the ones the owner added.
func (s *Server) addonSources() []addonSource {
	v, _, _ := s.store.Setting("addon_sources")
	var list []addonSource
	if v != "" {
		_ = json.Unmarshal([]byte(v), &list)
	}
	if s.addonDefault.Repo == "" {
		return list
	}
	for _, src := range list {
		if s.isDefault(src.ServerID, src.Repo) {
			return list
		}
	}
	return append([]addonSource{{Repo: s.addonDefault.Repo}}, list...)
}

// ensureDefaultSource downloads the default source if it is not here yet (a
// new install, or its folder is gone). A failure is kept to show in Settings,
// where Update tries again.
func (s *Server) ensureDefaultSource(ctx context.Context) {
	if s.addonDefault.Repo == "" {
		return
	}
	for _, src := range s.addonSources() {
		if !s.isDefault(src.ServerID, src.Repo) {
			continue
		}
		if src.SHA != "" && dirExists(s.sourceDir(src)) {
			return
		}
		fetched, err := s.fetchAddonSource(ctx, src)
		s.sources.setErr(src, err)
		if err != nil {
			return
		}
		addonSourcesMu.Lock()
		defer addonSourcesMu.Unlock()
		list := s.addonSources()
		for i := range list {
			if s.isDefault(list[i].ServerID, list[i].Repo) {
				list[i] = fetched
			}
		}
		_ = s.saveAddonSources(list)
		return
	}
}

func (s *Server) saveAddonSources(list []addonSource) error {
	if list == nil {
		list = []addonSource{}
	}
	b, err := json.Marshal(list)
	if err != nil {
		return err
	}
	return s.store.SetSetting("addon_sources", string(b))
}

func (s *Server) addonSourcesDir() string { return filepath.Join(s.dataDir, "addon-sources") }

// sourceDir is where a source's files at its commit are kept.
func (s *Server) sourceDir(src addonSource) string {
	name := src.ServerID + "-" + strings.ReplaceAll(src.Repo, "/", "__") + "-" + src.SHA
	return filepath.Join(s.addonSourcesDir(), safeName(name))
}

func safeName(s string) string {
	return strings.Map(func(r rune) rune {
		if r == '-' || r == '_' || r == '.' || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') {
			return r
		}
		return '-'
	}, s)
}

// fetchAddonSource finds the commit at the head of src's default branch and,
// unless it is already here, downloads and unpacks it. It returns src at that
// commit.
func (s *Server) fetchAddonSource(ctx context.Context, src addonSource) (addonSource, error) {
	ctx, cancel := context.WithTimeout(ctx, addonFetchTimeout)
	defer cancel()
	var p gitprovider.Provider
	serverName := "GitHub"
	if s.isDefault(src.ServerID, src.Repo) {
		var err error
		if p, err = gitprovider.New(gitprovider.Config{Type: "github", BaseURL: s.addonDefault.BaseURL}); err != nil {
			return src, err
		}
	} else {
		g, ok, err := s.store.GitServer(src.ServerID)
		if err != nil || !ok {
			return src, errors.New("that git server is not set up in Unire")
		}
		if p, err = s.provider(g); err != nil {
			return src, err
		}
		serverName = g.Name
	}
	ar, err := gitprovider.AsArchiver(p)
	if err != nil {
		return src, err
	}
	sha, err := ar.Head(ctx, src.Repo, "")
	if err != nil {
		return src, sourceError("could not read", src.Repo, serverName, err)
	}
	src.SHA = sha
	dir := s.sourceDir(src)
	if st, err := os.Stat(dir); err == nil && st.IsDir() {
		src.FetchedAt = time.Now().UTC()
		return src, nil
	}
	body, err := ar.Archive(ctx, src.Repo, sha)
	if err != nil {
		return src, sourceError("could not download", src.Repo, serverName, err)
	}
	defer body.Close()
	if err := os.MkdirAll(s.addonSourcesDir(), 0o755); err != nil {
		return src, err
	}
	tmp, err := os.MkdirTemp(s.addonSourcesDir(), ".fetch-")
	if err != nil {
		return src, err
	}
	defer os.RemoveAll(tmp)
	if err := unpackSource(body, tmp); err != nil {
		return src, fmt.Errorf("could not unpack %s: %w", src.Repo, err)
	}
	if err := os.Rename(tmp, dir); err != nil && !dirExists(dir) {
		return src, err
	}
	src.FetchedAt = time.Now().UTC()
	return src, nil
}

// sourceError says what went wrong reading a source. A refusal or "not found"
// almost always means the token cannot see the repo (a GitHub fine-grained
// token only sees the repos picked for it), so it says how to check that.
func sourceError(what, repo, server string, err error) error {
	switch gitprovider.HTTPStatus(err) {
	case http.StatusNotFound, http.StatusUnauthorized, http.StatusForbidden:
		return fmt.Errorf("%s %s: either the name is wrong or the token saved for %s cannot read this repo. "+
			"Check the name, then the token's access in Git servers (a GitHub fine-grained token needs this repo under "+
			"Repository access, with Contents set to read). The server said: %v", what, repo, server, err)
	}
	return fmt.Errorf("%s %s: %w", what, repo, err)
}

func dirExists(dir string) bool {
	st, err := os.Stat(dir)
	return err == nil && st.IsDir()
}

// unpackSource writes the regular files of a gzipped tar (as git servers make
// them: one top folder, which is dropped) into dir. Links and anything that
// would land outside dir are skipped; size and count are limited.
func unpackSource(r io.Reader, dir string) error {
	zr, err := gzip.NewReader(r)
	if err != nil {
		return err
	}
	defer zr.Close()
	tr := tar.NewReader(zr)
	var total int64
	files := 0
	for {
		h, err := tr.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		if h.Typeflag != tar.TypeReg {
			continue // folders are made as needed; links are not followed
		}
		name := path.Clean(h.Name)
		if _, rest, ok := strings.Cut(name, "/"); ok {
			name = rest
		} else {
			continue // a file next to the top folder (GitHub's pax header)
		}
		if name == "" || name == "." || strings.HasPrefix(name, "../") || path.IsAbs(name) {
			continue
		}
		if files++; files > maxSourceFiles {
			return fmt.Errorf("more than %d files", maxSourceFiles)
		}
		if total += h.Size; total > maxSourceBytes {
			return fmt.Errorf("more than %d MB", maxSourceBytes>>20)
		}
		target := filepath.Join(dir, filepath.FromSlash(name))
		if !strings.HasPrefix(target, dir+string(filepath.Separator)) {
			continue
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		mode := os.FileMode(0o644)
		if h.Mode&0o111 != 0 {
			mode = 0o755
		}
		f, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
		if err != nil {
			return err
		}
		_, err = io.Copy(f, io.LimitReader(tr, h.Size))
		if cerr := f.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			return err
		}
	}
}

// loadedSource is what was found in one source.
type loadedSource struct {
	addons   []addons.Addon
	problems []string
}

// sourceCache keeps what was read from each source folder (they never change:
// a new commit is a new folder).
type sourceCache struct {
	mu   sync.Mutex
	dirs map[string]loadedSource
	errs map[string]string // the last failed fetch of a source, until one works
}

func sourceKey(src addonSource) string { return src.ServerID + "|" + strings.ToLower(src.Repo) }

// setErr keeps (or, with nil, clears) the last fetch error of src.
func (c *sourceCache) setErr(src addonSource, err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.errs == nil {
		c.errs = map[string]string{}
	}
	if err == nil {
		delete(c.errs, sourceKey(src))
	} else {
		c.errs[sourceKey(src)] = err.Error()
	}
}

// forget drops what was read from a folder that was deleted.
func (c *sourceCache) forget(dir string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.dirs, dir)
}

func (c *sourceCache) fetchErr(src addonSource) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.errs[sourceKey(src)]
}

func (c *sourceCache) load(dir, repo string) loadedSource {
	c.mu.Lock()
	defer c.mu.Unlock()
	if l, ok := c.dirs[dir]; ok {
		return l
	}
	if !dirExists(dir) {
		return loadedSource{problems: []string{"not downloaded yet: press Update"}}
	}
	list, problems := addons.Load(os.DirFS(dir), repo)
	l := loadedSource{list, problems}
	if c.dirs == nil {
		c.dirs = map[string]loadedSource{}
	}
	c.dirs[dir] = l
	return l
}

// sourceView is a source as Settings shows it.
type sourceView struct {
	addonSource
	Count   int    `json:"count"`
	Error   string `json:"error"`
	Default bool   `json:"default"` // always there; cannot be removed
}

// addonCatalog is every add-on the owner can turn on: each source's, in the
// order the sources were added. One whose id an earlier source already has is
// skipped (and said so).
func (s *Server) addonCatalog() ([]addons.Addon, []sourceView) {
	var list []addons.Addon
	fromSource := map[string]string{}
	var views []sourceView
	for _, src := range s.addonSources() {
		l := s.sources.load(s.sourceDir(src), src.Repo)
		v := sourceView{addonSource: src, Default: s.isDefault(src.ServerID, src.Repo)}
		var problems []string
		if e := s.sources.fetchErr(src); e != "" {
			problems = append(problems, e)
		} else if src.SHA != "" || len(l.addons) > 0 {
			problems = append(problems, l.problems...)
		} else {
			problems = append(problems, "not downloaded yet: press Update")
		}
		for _, a := range l.addons {
			if other, taken := fromSource[a.ID]; taken {
				problems = append(problems, fmt.Sprintf("%s is skipped: %s already has an add-on called that", a.ID, other))
				continue
			}
			fromSource[a.ID] = src.Repo
			list = append(list, a)
			v.Count++
		}
		v.Error = strings.Join(problems, "; ")
		views = append(views, v)
	}
	return list, views
}
