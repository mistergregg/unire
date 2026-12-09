package addons

import (
	"fmt"
	"io/fs"
	"path"
	"regexp"
	"strings"
)

// A viewer is a page in an add-on's viewer/ folder that shows kinds of file in
// the chat's side panel while the agent works on them (docs/addon-viewers.md).
// Unire runs it in a sandboxed frame with no network and hands it the file; the
// add-on declares it in addon.json:
//
//	"viewers": [{"id": "office", "name": "Office documents",
//	             "extensions": [".docx", ".xlsx"], "entry": "viewer/index.html"}]
//
// "extensions" may also hold file name patterns such as "unire-report*.json".
//
// The viewer/ folder is not part of the sandbox image or the agent's skill.

// ViewerDir is the folder of an add-on that holds its viewers' files.
const ViewerDir = "viewer"

// Limits on viewers.
const (
	maxViewers       = 4
	maxViewerExts    = 20
	MaxViewerFile    = 8 << 20 // one file of a viewer
	maxViewerNameLen = 60
)

// Viewer is one viewer of an add-on.
type Viewer struct {
	ID         string   `json:"id"`
	Name       string   `json:"name"`
	Extensions []string `json:"extensions"` // like ".docx", lower case
	Entry      string   `json:"entry"`      // its page, within the add-on folder ("viewer/index.html")
}

type viewerMeta struct {
	ID         string   `json:"id"`
	Name       string   `json:"name"`
	Extensions []string `json:"extensions"`
	Entry      string   `json:"entry"`
}

var viewerExt = regexp.MustCompile(`^\.[a-z0-9]{1,10}$`)

// viewerName is a file name pattern a viewer may claim instead of an extension:
// "unire-report*.json" (only * and ? are wildcards). It is matched against the
// file's name, not its folders. Use it for files with a common extension that
// are only wanted under one name.
var viewerName = regexp.MustCompile(`^[a-z0-9][a-z0-9._*?-]{1,58}$`)

// IsNamePattern reports whether a viewer entry is a name pattern, not an extension.
func IsNamePattern(entry string) bool { return strings.ContainsAny(entry, "*?") }

// MatchesFile reports whether a viewer entry (an extension like ".docx" or a name
// pattern) matches the file at p.
func MatchesFile(entry, p string) bool {
	base := strings.ToLower(path.Base(p))
	if IsNamePattern(entry) {
		ok, _ := path.Match(entry, base)
		return ok
	}
	return strings.ToLower(path.Ext(base)) == entry
}

// loadViewers checks the viewers addon.json declares against the folder.
func loadViewers(sub fs.FS, list []viewerMeta) ([]Viewer, error) {
	if len(list) > maxViewers {
		return nil, fmt.Errorf("addon.json: at most %d viewers", maxViewers)
	}
	var out []Viewer
	seen := map[string]bool{}
	for i, m := range list {
		v := Viewer{ID: cleanID(m.ID), Name: strings.TrimSpace(m.Name)}
		if v.ID == "" {
			v.ID = fmt.Sprintf("viewer-%d", i+1)
		}
		if seen[v.ID] {
			return nil, fmt.Errorf("addon.json: two viewers are called %s", v.ID)
		}
		seen[v.ID] = true
		if v.Name == "" || len(v.Name) > maxViewerNameLen {
			v.Name = title(v.ID)
		}
		exts := map[string]bool{}
		for _, e := range m.Extensions {
			e = strings.ToLower(strings.TrimSpace(e))
			if IsNamePattern(e) {
				if !viewerName.MatchString(e) {
					return nil, fmt.Errorf("addon.json: viewer %s: %q is not a file name pattern", v.ID, e)
				}
			} else {
				if !strings.HasPrefix(e, ".") {
					e = "." + e
				}
				if !viewerExt.MatchString(e) {
					return nil, fmt.Errorf("addon.json: viewer %s: %q is not a file extension", v.ID, e)
				}
			}
			if !exts[e] {
				exts[e] = true
				v.Extensions = append(v.Extensions, e)
			}
		}
		if len(v.Extensions) == 0 || len(v.Extensions) > maxViewerExts {
			return nil, fmt.Errorf("addon.json: viewer %s needs 1 to %d extensions", v.ID, maxViewerExts)
		}
		entry := path.Clean(strings.TrimPrefix(strings.TrimSpace(m.Entry), "./"))
		if m.Entry == "" {
			entry = ViewerDir + "/index.html"
		}
		if !strings.HasPrefix(entry, ViewerDir+"/") || path.Ext(entry) != ".html" {
			return nil, fmt.Errorf("addon.json: viewer %s: entry must be an .html file in %s/", v.ID, ViewerDir)
		}
		if st, err := fs.Stat(sub, entry); err != nil || !st.Mode().IsRegular() {
			return nil, fmt.Errorf("addon.json: viewer %s: %s is missing", v.ID, entry)
		}
		v.Entry = entry
		out = append(out, v)
	}
	return out, nil
}

// ViewerFile reads a file of a's viewer/ folder; p is relative to the add-on
// folder ("viewer/app.js"). Anything outside viewer/ is not found.
func ViewerFile(a Addon, p string) ([]byte, error) {
	clean := path.Clean(p)
	if a.Files == nil || clean != p || !strings.HasPrefix(clean, ViewerDir+"/") || !fs.ValidPath(clean) {
		return nil, fs.ErrNotExist
	}
	st, err := fs.Stat(a.Files, clean)
	if err != nil {
		return nil, err
	}
	if !st.Mode().IsRegular() {
		return nil, fs.ErrNotExist
	}
	if st.Size() > MaxViewerFile {
		return nil, fmt.Errorf("%s is over %d MB", clean, MaxViewerFile>>20)
	}
	return fs.ReadFile(a.Files, clean)
}

// ViewerFor returns the viewer of list that shows files ending in ext, and its
// add-on: the first add-on in list that has one wins.
func ViewerFor(list []Addon, ext string) (Addon, Viewer, bool) {
	return ViewerForFile(list, "file"+strings.ToLower(ext))
}

// ViewerForFile is ViewerFor for a file's name (or path): a viewer claims it by
// extension or by name pattern.
func ViewerForFile(list []Addon, name string) (Addon, Viewer, bool) {
	for _, a := range list {
		for _, v := range a.Viewers {
			for _, e := range v.Extensions {
				if MatchesFile(e, name) {
					return a, v, true
				}
			}
		}
	}
	return Addon{}, Viewer{}, false
}
