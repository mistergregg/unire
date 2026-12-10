package addons

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"regexp"
	"strings"
)

// The folder format of an add-on in a source repo:
//
//	<id>/SKILL.md     the agent's skill: "---" front matter with name and
//	                  description, then the instructions
//	<id>/install.sh   optional: run as root in the image build, with the folder
//	                  at /opt/unire-addons/<id>
//	<id>/addon.json   optional: {"name", "summary", "size", "env", "settings", "services", "tools", "viewers"}
//	<id>/viewer/...   optional: pages that show files in the side panel (viewers.go)
//	<id>/...          anything else it needs (bin/ is made executable)
//
// A folder counts as an add-on when it has a SKILL.md, or an addon.json with an
// install.sh or a viewer folder. It can be anywhere in the tree (skill repos keep
// them in places like .github/skills/<id>), and its folder name is its id.

// Limits on what is read from a source.
const (
	maxSkillBytes = 2 << 20 // all of a skill's files together
	maxMetaBytes  = 256 << 10
)

var badIDChars = regexp.MustCompile(`[^a-z0-9-]+`)

// cleanID makes a folder name into an id: lower case letters, digits and dashes.
func cleanID(name string) string {
	return strings.Trim(badIDChars.ReplaceAllString(strings.ToLower(name), "-"), "-")
}

// skipDirs are folders no add-on is looked for in.
var skipDirs = map[string]bool{"node_modules": true, "vendor": true, ".git": true}

// Load finds the add-ons in fsys, which came from source (the repo it was
// fetched from). Problems are the folders it skipped and why, to show the owner.
func Load(fsys fs.FS, source string) (list []Addon, problems []string) {
	seen := map[string]bool{}
	_ = fs.WalkDir(fsys, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			problems = append(problems, fmt.Sprintf("%s: %v", p, err))
			if d != nil && d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if !d.IsDir() {
			return nil
		}
		if p != "." && skipDirs[d.Name()] {
			return fs.SkipDir
		}
		if !isAddon(fsys, p) {
			return nil
		}
		name := path.Base(p)
		if p == "." {
			name = path.Base(source) // a repo that is one skill
		}
		a, err := loadOne(fsys, p, cleanID(name), source)
		switch {
		case err != nil:
			problems = append(problems, fmt.Sprintf("%s: %v", p, err))
		case a.ID == "":
			problems = append(problems, fmt.Sprintf("%s: the folder name cannot be an id", p))
		case seen[a.ID]:
			problems = append(problems, fmt.Sprintf("%s: another folder is also called %s", p, a.ID))
		default:
			seen[a.ID] = true
			list = append(list, a)
		}
		return fs.SkipDir // what is inside belongs to this add-on
	})
	return list, problems
}

func isAddon(fsys fs.FS, dir string) bool {
	has := func(name string) bool {
		st, err := fs.Stat(fsys, path.Join(dir, name))
		return err == nil && st.Mode().IsRegular()
	}
	isDir := func(name string) bool {
		st, err := fs.Stat(fsys, path.Join(dir, name))
		return err == nil && st.IsDir()
	}
	return has("SKILL.md") || (has("addon.json") && (has("install.sh") || isDir(ViewerDir)))
}

type meta struct {
	Name    string            `json:"name"`
	Summary string            `json:"summary"`
	Size    string            `json:"size"`
	Env     map[string]string `json:"env"`

	Settings []Setting    `json:"settings"`
	Services []Service    `json:"services"`
	Tools    []AgentTool  `json:"tools"`
	Sandbox  SandboxSpec  `json:"sandbox"`
	Gateway  *GatewaySpec `json:"gateway"`
	Previews []string     `json:"previews"`
	Viewers  []viewerMeta `json:"viewers"`
}

func loadOne(fsys fs.FS, dir, id, source string) (Addon, error) {
	sub, err := fs.Sub(fsys, dir)
	if err != nil {
		return Addon{}, err
	}
	a := Addon{ID: id, Source: source, Files: sub}
	var m meta
	if b, err := readSmall(sub, "addon.json"); err == nil {
		if err := json.Unmarshal(b, &m); err != nil {
			return Addon{}, fmt.Errorf("addon.json: %v", err)
		}
	} else if !isNotExist(err) {
		return Addon{}, err
	}
	var skillName, description string
	if b, err := readSmall(sub, "SKILL.md"); err == nil {
		skillName, description = frontMatter(string(b))
	} else if !isNotExist(err) {
		return Addon{}, err
	}
	if b, err := readSmall(sub, "install.sh"); err == nil {
		a.Install = string(b)
	} else if !isNotExist(err) {
		return Addon{}, err
	}
	a.SkillOnly = a.Install == ""
	a.Name = cut(firstOf(m.Name, title(skillName), title(id)), 100)
	a.Summary = cut(firstOf(m.Summary, description), 600)
	a.Size, a.Env = cut(m.Size, 60), m.Env
	if err := validateExtras(id, m.Settings, m.Services, m.Tools); err != nil {
		return Addon{}, fmt.Errorf("addon.json: %v", err)
	}
	a.Settings, a.Services, a.Tools = m.Settings, m.Services, m.Tools
	byKey := map[string]Setting{}
	for _, st := range m.Settings {
		byKey[st.Key] = st
	}
	if err := validateSandbox(m.Sandbox, byKey); err != nil {
		return Addon{}, fmt.Errorf("addon.json: %v", err)
	}
	if err := loadSandboxFiles(sub, &m.Sandbox); err != nil {
		return Addon{}, err
	}
	a.Sandbox = m.Sandbox
	if err := validateGateway(m.Gateway, byKey); err != nil {
		return Addon{}, fmt.Errorf("addon.json: %v", err)
	}
	a.Gateway = m.Gateway
	if a.Previews, err = cleanPreviews(m.Previews); err != nil {
		return Addon{}, fmt.Errorf("addon.json: %v", err)
	}
	if a.Viewers, err = loadViewers(sub, m.Viewers); err != nil {
		return Addon{}, err
	}
	if a.SkillOnly {
		a.Size = ""
	}
	if a.Skill, err = skillFiles(sub, !a.SkillOnly); err != nil {
		return Addon{}, err
	}
	return a, nil
}

// skillFiles are the files copied into the agents' skills folders: for an
// add-on that installs tools, its markdown (the rest is in the image, under
// /opt/unire-addons/<id>); for a skill-only one, everything but addon.json.
func skillFiles(sub fs.FS, onlyMarkdown bool) (map[string][]byte, error) {
	if _, err := fs.Stat(sub, "SKILL.md"); err != nil {
		return nil, nil // tools without a skill
	}
	out := map[string][]byte{}
	total := 0
	err := fs.WalkDir(sub, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if p != "." && (skipDirs[d.Name()] || p == ViewerDir) {
				return fs.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() || p == "addon.json" || p == "install.sh" || inServices(p) || inSandboxDir(p) || (onlyMarkdown && path.Ext(p) != ".md") {
			return nil
		}
		b, err := fs.ReadFile(sub, p)
		if err != nil {
			return err
		}
		if total += len(b); total > maxSkillBytes {
			return fmt.Errorf("the skill's files are over %d MB", maxSkillBytes>>20)
		}
		out[p] = b
		return nil
	})
	return out, err
}

func readSmall(fsys fs.FS, name string) ([]byte, error) {
	st, err := fs.Stat(fsys, name)
	if err != nil {
		return nil, err
	}
	if !st.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a file", name)
	}
	if st.Size() > maxMetaBytes {
		return nil, fmt.Errorf("%s is over %d KB", name, maxMetaBytes>>10)
	}
	return fs.ReadFile(fsys, name)
}

func isNotExist(err error) bool { return errors.Is(err, fs.ErrNotExist) }

// frontMatter reads name and description from a SKILL.md's "---" block.
func frontMatter(text string) (name, description string) {
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	if len(lines) == 0 || strings.TrimSpace(lines[0]) != "---" {
		return "", ""
	}
	for _, l := range lines[1:] {
		if strings.TrimSpace(l) == "---" {
			break
		}
		k, v, ok := strings.Cut(l, ":")
		if !ok || strings.HasPrefix(l, " ") {
			continue
		}
		v = strings.TrimSpace(v)
		if len(v) >= 2 && (v[0] == '"' || v[0] == '\'') && v[len(v)-1] == v[0] {
			v = v[1 : len(v)-1]
		}
		switch strings.TrimSpace(k) {
		case "name":
			name = v
		case "description":
			description = v
		}
	}
	return name, description
}

// title turns an id like "java-springboot" into "Java springboot".
func title(id string) string {
	s := strings.TrimSpace(strings.ReplaceAll(id, "-", " "))
	if s == "" {
		return ""
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

// cut shortens text that is shown to the owner, so an add-on cannot fill the screen.
func cut(s string, max int) string {
	if r := []rune(s); len(r) > max {
		return string(r[:max-1]) + "\u2026"
	}
	return s
}

func firstOf(s ...string) string {
	for _, x := range s {
		if strings.TrimSpace(x) != "" {
			return strings.TrimSpace(x)
		}
	}
	return ""
}

var previewRecipeRe = regexp.MustCompile(`^[a-z][a-z0-9-]{0,29}$`)

// cleanPreviews checks the names of the built-in preview recipes an add-on's image runs. Whether a
// recipe of that name exists is for the preview package to say; an unknown one is simply never used.
func cleanPreviews(list []string) ([]string, error) {
	if len(list) > 4 {
		return nil, fmt.Errorf("previews: at most 4 recipes")
	}
	var out []string
	seen := map[string]bool{}
	for _, n := range list {
		if !previewRecipeRe.MatchString(n) {
			return nil, fmt.Errorf("previews: %q is not a recipe name", n)
		}
		if !seen[n] {
			seen[n] = true
			out = append(out, n)
		}
	}
	return out, nil
}
