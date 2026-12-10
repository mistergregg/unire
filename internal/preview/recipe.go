// Package preview decides how a repo can be previewed while an agent works on
// it: which recipe fits, and what command and port it uses. Unire has no recipes of
// its own: add-ons provide them (addon.json "previews"), so everything that knows a
// language or a framework lives in an add-on. This package only describes previews;
// starting containers and proxying traffic live elsewhere.
package preview

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
)

// Ready says how Unire knows a preview is up. Exactly one field is set.
type Ready struct {
	// HTTPPath is fetched from the preview port; any answer below 500 means ready.
	HTTPPath string `json:"http_path,omitempty"`
	// LogContains is a substring that appears in the command's output once it is ready.
	LogContains string `json:"log_contains,omitempty"`
}

// DetectRules say when a recipe fits a folder: every file in Files exists there and the text of every
// file in Contains matches its pattern. File names are plain names (no folders).
type DetectRules struct {
	Files    []string  `json:"files,omitempty"`
	Contains []Contain `json:"contains,omitempty"`
	// SkipDirs are folder names the recipe is never looked for in, when it searches one level below the
	// repo root (folders whose name starts with "." are always skipped).
	SkipDirs []string `json:"skip_dirs,omitempty"`
}

// Contain is a pattern (a Go regular expression) a file's text must match.
type Contain struct {
	File    string `json:"file"`
	Matches string `json:"matches"`
}

// Recipe is one way to run a preview. Recipes come from add-ons: a repo's config can choose one by
// name and tune its command, port and readiness, but it can never name an image (see ParseConfig).
type Recipe struct {
	// Name is the recipe's id, as a repo's config names it.
	Name string `json:"id"`
	// Label is what the owner sees ("Preview of ..."); Hint is a line shown under the running app.
	Label string `json:"name,omitempty"`
	Hint  string `json:"hint,omitempty"`
	// Image is the container image the preview runs in. It is never read from a repo or an add-on's
	// manifest: a recipe always runs in the sandbox image with the add-ons (SandboxImage).
	Image string `json:"-"`
	// Command is the argv to run, with no shell. It runs in the preview's directory.
	Command []string `json:"command"`
	// Port is the port the app listens on inside the container.
	Port  int   `json:"port"`
	Ready Ready `json:"ready"`
	// HostHeader, when set, is the Host header the app is sent instead of the browser's. A dev server
	// may refuse a host name it does not know, so a recipe can say "localhost", which it always allows.
	HostHeader string      `json:"host_header,omitempty"`
	Detect     DetectRules `json:"detect"`
	// Priority breaks ties when several recipes fit one folder: the highest wins.
	Priority int `json:"priority,omitempty"`
}

// SandboxImage as a recipe's Image means the image the agent's sandboxes run in (the sandbox image
// with the add-ons that are on), so the app runs with the toolchain the agent used. The server
// resolves it (internal/server/previews_api.go previewImage).
const SandboxImage = "@sandbox"

// Catalog is the recipes available, by name.
type Catalog map[string]Recipe

// NewCatalog collects recipes; the first of a name wins.
func NewCatalog(lists ...[]Recipe) Catalog {
	c := Catalog{}
	for _, l := range lists {
		for _, r := range l {
			if _, dup := c[r.Name]; !dup {
				r.Image = SandboxImage
				c[r.Name] = r
			}
		}
	}
	return c
}

// ordered lists the recipes, highest priority first, then by name.
func (c Catalog) ordered() []Recipe {
	out := make([]Recipe, 0, len(c))
	for _, r := range c {
		out = append(out, r)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Priority != out[j].Priority {
			return out[i].Priority > out[j].Priority
		}
		return out[i].Name < out[j].Name
	})
	return out
}

// Names are the recipes' names, sorted.
func (c Catalog) Names() []string {
	out := make([]string, 0, len(c))
	for n := range c {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}

// Preview is a recipe applied to one directory of a repo.
type Preview struct {
	// Name labels the tab. Unique within a repo.
	Name string
	// Dir is relative to the repo root; "." is the root. It never leaves the repo.
	Dir string
	Recipe
}

// fromCatalog returns a copy of a recipe that is safe to modify.
func (c Catalog) fromCatalog(name string) (Recipe, bool) {
	r, ok := c[name]
	r.Command = append([]string(nil), r.Command...)
	return r, ok
}

func (r Ready) validate() error {
	if (r.HTTPPath == "") == (r.LogContains == "") {
		return fmt.Errorf("ready_when needs exactly one of http_path or log_contains")
	}
	return nil
}

// Limits on what an add-on's recipe may say.
const (
	maxRecipes     = 8
	maxCommandPart = 4000
	maxCommandLen  = 20
	maxFiles       = 10
	maxPattern     = 300
)

var (
	recipeIDRe = regexp.MustCompile(`^[a-z][a-z0-9-]{0,29}$`)
	fileNameRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,59}$`)
	hostRe     = regexp.MustCompile(`^[A-Za-z0-9.-]{1,100}$`)
)

// CleanRecipes checks the recipes an add-on declares. A recipe that is wrong makes the whole add-on
// be skipped with the reason, like any other mistake in addon.json.
func CleanRecipes(list []Recipe) ([]Recipe, error) {
	if len(list) > maxRecipes {
		return nil, fmt.Errorf("at most %d recipes", maxRecipes)
	}
	seen := map[string]bool{}
	out := make([]Recipe, 0, len(list))
	for i, r := range list {
		bad := func(format string, a ...any) error {
			return fmt.Errorf("recipe %d (%s): %s", i+1, r.Name, fmt.Sprintf(format, a...))
		}
		switch {
		case !recipeIDRe.MatchString(r.Name):
			return nil, bad("the id must be lower case letters, digits and dashes")
		case seen[r.Name]:
			return nil, bad("listed twice")
		case len(r.Label) > 60 || len(r.Hint) > 200:
			return nil, bad("the name is over 60 or the hint over 200 characters")
		case len(r.Command) == 0 || len(r.Command) > maxCommandLen:
			return nil, bad("the command needs 1 to %d parts", maxCommandLen)
		case r.Port < 1 || r.Port > 65535:
			return nil, bad("the port must be between 1 and 65535")
		case r.Priority < 0 || r.Priority > 100:
			return nil, bad("the priority must be between 0 and 100")
		case r.HostHeader != "" && !hostRe.MatchString(r.HostHeader):
			return nil, bad("host_header is not a host name")
		case len(r.Detect.Files) == 0 || len(r.Detect.Files) > maxFiles || len(r.Detect.Contains) > maxFiles || len(r.Detect.SkipDirs) > maxFiles:
			return nil, bad("detect needs 1 to %d files, and at most %d contains and skip_dirs", maxFiles, maxFiles)
		}
		seen[r.Name] = true
		for _, part := range r.Command {
			if part == "" || len(part) > maxCommandPart {
				return nil, bad("the command has an empty or very long part")
			}
		}
		if err := r.Ready.validate(); err != nil {
			return nil, bad("%v", err)
		}
		for _, f := range r.Detect.Files {
			if !fileNameRe.MatchString(f) {
				return nil, bad("detect file %q must be a plain file name", f)
			}
		}
		for _, c := range r.Detect.Contains {
			if !fileNameRe.MatchString(c.File) || len(c.Matches) == 0 || len(c.Matches) > maxPattern {
				return nil, bad("a contains rule needs a plain file name and a pattern of up to %d characters", maxPattern)
			}
			if _, err := regexp.Compile(c.Matches); err != nil {
				return nil, bad("pattern %q: %v", c.Matches, err)
			}
		}
		for _, d := range r.Detect.SkipDirs {
			if strings.ContainsAny(d, "/\\") || d == "" || d == ".." {
				return nil, bad("skip_dirs holds folder names")
			}
		}
		r.Image = SandboxImage
		out = append(out, r)
	}
	return out, nil
}

// Labels are the recipes' names for people (the id when a recipe has none), sorted.
func (c Catalog) Labels() []string {
	out := make([]string, 0, len(c))
	for _, r := range c.ordered() {
		l := r.Label
		if l == "" {
			l = r.Name
		}
		out = append(out, l)
	}
	sort.Strings(out)
	return out
}
