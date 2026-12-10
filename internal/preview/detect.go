package preview

import (
	"io/fs"
	"path"
	"regexp"
	"sort"
	"strings"
)

// maxContainsRead is how much of a file a contains rule looks at.
const maxContainsRead = 256 << 10

// Load returns the previews for a repo: those in unire.preview.json if the
// repo has one, otherwise whatever Detect finds. A repo with nothing to preview
// returns no previews and no error.
func Load(repo fs.FS, cat Catalog) ([]Preview, error) {
	if data, err := fs.ReadFile(repo, ConfigFile); err == nil {
		return ParseConfig(data, cat)
	}
	return Detect(repo, cat), nil
}

// Detect looks for something to preview without a config. It checks the repo
// root first; only if that has nothing does it look one level down, so a
// monorepo with app/ and api/ folders is found but a deep tree is not crawled.
func Detect(repo fs.FS, cat Catalog) []Preview {
	if p, ok := detectDir(repo, ".", cat, false); ok {
		return []Preview{p}
	}
	entries, err := fs.ReadDir(repo, ".")
	if err != nil {
		return nil
	}
	var out []Preview
	for _, e := range entries {
		name := e.Name()
		if !e.IsDir() || strings.HasPrefix(name, ".") {
			continue
		}
		if p, ok := detectDir(repo, name, cat, true); ok {
			p.Name = name
			out = append(out, p)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// detectDir picks the recipe that fits one directory: the highest priority of those whose rules hold.
func detectDir(repo fs.FS, dir string, cat Catalog, below bool) (Preview, bool) {
	for _, r := range cat.ordered() {
		if below && contains(r.Detect.SkipDirs, dir) {
			continue
		}
		if fits(repo, dir, r.Detect) {
			rc, _ := cat.fromCatalog(r.Name)
			return Preview{Name: r.Name, Dir: dir, Recipe: rc}, true
		}
	}
	return Preview{}, false
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// fits reports whether dir has every file of d and every pattern matches.
func fits(repo fs.FS, dir string, d DetectRules) bool {
	if len(d.Files) == 0 {
		return false
	}
	for _, f := range d.Files {
		info, err := fs.Stat(repo, path.Join(dir, f))
		if err != nil || info.IsDir() {
			return false
		}
	}
	for _, c := range d.Contains {
		data, err := fs.ReadFile(repo, path.Join(dir, c.File))
		if err != nil {
			return false
		}
		if len(data) > maxContainsRead {
			data = data[:maxContainsRead]
		}
		if ok, _ := regexp.Match(c.Matches, data); !ok {
			return false
		}
	}
	return true
}
