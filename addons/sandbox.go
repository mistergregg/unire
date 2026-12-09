package addons

import (
	"fmt"
	"io/fs"
	"path"
	"sort"
	"strings"
)

// An add-on can set up the sandbox of every chat from its settings, without
// building the image again. It is declared in addon.json:
//
//	"sandbox": {
//	  "env":   {"JAVA_HOME": "/opt/jdk/${default-jdk}"},
//	  "files": [{"to": "~/.m2/settings.xml", "from": "sandbox/settings.xml", "if": "mirror-url"}]
//	}
//
// env values and the text of a file may use ${key} for a plain setting (never a
// secret: the sandbox is where the agent runs). A file is written when a chat
// starts, only while the setting named by "if" has a value, and is removed again
// when it does not. It must contain the text "unire-managed": a file that does
// not (one the owner made) is never replaced or removed.

// SandboxDir is the folder of an add-on holding the files it writes into the
// sandbox: they are neither part of the image nor of the agent's skill.
const SandboxDir = "sandbox"

// ManagedMarker must be in a file Unire may replace or remove.
const ManagedMarker = "unire-managed"

const (
	maxSandboxFiles = 10
	maxSandboxFile  = 64 << 10
)

// SandboxFile is one file written into the sandbox's home folder.
type SandboxFile struct {
	To   string `json:"to"`   // "~/" and a clean path below it
	From string `json:"from"` // file in the add-on's sandbox/ folder
	If   string `json:"if,omitempty"`
	// Text is the file as read from From (set when the add-on is loaded).
	Text string `json:"-"`
}

// SandboxSpec is what an add-on sets up in every sandbox.
type SandboxSpec struct {
	Env   map[string]string `json:"env,omitempty"`
	Files []SandboxFile     `json:"files,omitempty"`
}

// Empty reports whether there is nothing to set up.
func (s SandboxSpec) Empty() bool { return len(s.Env) == 0 && len(s.Files) == 0 }

func inSandboxDir(p string) bool { return strings.HasPrefix(p, SandboxDir+"/") }

// validateSandbox checks the spec against the add-on's settings.
func validateSandbox(sp SandboxSpec, byKey map[string]Setting) error {
	if len(sp.Env) > maxEnv || len(sp.Files) > maxSandboxFiles {
		return fmt.Errorf("sandbox: more than %d environment values or %d files", maxEnv, maxSandboxFiles)
	}
	known := func(text string) error {
		for _, r := range refs(text) {
			st, ok := byKey[r]
			switch {
			case !ok:
				return fmt.Errorf("sandbox uses ${%s}, which is not a setting", r)
			case st.Type == TypeSecret:
				return fmt.Errorf("sandbox uses ${%s}, a secret: it cannot go into the sandbox", r)
			}
		}
		return nil
	}
	for k, v := range sp.Env {
		if k == "" || strings.ContainsAny(k, "= \t\r\n") || len(v) > maxValueLength {
			return fmt.Errorf("sandbox: invalid environment value %q", k)
		}
		if err := known(v); err != nil {
			return err
		}
	}
	seen := map[string]bool{}
	for _, f := range sp.Files {
		rest, ok := strings.CutPrefix(f.To, "~/")
		if !ok || rest == "" || path.Clean(rest) != rest || strings.HasPrefix(rest, "../") || strings.ContainsAny(f.To, " \t\r\n'\"$`\\") {
			return fmt.Errorf("sandbox: %q must be ~/ and a clean path below it", f.To)
		}
		if seen[f.To] {
			return fmt.Errorf("sandbox: %q is listed twice", f.To)
		}
		seen[f.To] = true
		if clean := path.Clean(f.From); clean != f.From || !inSandboxDir(f.From) || strings.Contains(f.From, "..") {
			return fmt.Errorf("sandbox: file %q must be inside the %s/ folder", f.From, SandboxDir)
		}
		if f.If != "" {
			if _, ok := byKey[f.If]; !ok {
				return fmt.Errorf("sandbox: %q depends on %q, which is not a setting", f.To, f.If)
			}
		}
	}
	return nil
}

// loadSandboxFiles reads the text of each file of sp.
func loadSandboxFiles(sub fs.FS, sp *SandboxSpec) error {
	for i, f := range sp.Files {
		b, err := readSmall(sub, f.From)
		if err != nil {
			return fmt.Errorf("sandbox: %v", err)
		}
		if len(b) > maxSandboxFile {
			return fmt.Errorf("sandbox: %s is over %d KB", f.From, maxSandboxFile>>10)
		}
		if !strings.Contains(string(b), ManagedMarker) {
			return fmt.Errorf("sandbox: %s must contain the text %q", f.From, ManagedMarker)
		}
		sp.Files[i].Text = string(b)
	}
	return nil
}

// unsafeInFile are characters a setting value may not have when it goes into a
// file (they could end a string or a tag there).
const unsafeInFile = "<>&\"'`$\\\r\n"

// SandboxWanted is one file to write (Text set) or to remove (Remove).
type SandboxWanted struct {
	To     string
	Text   string
	Remove bool
}

// SandboxSetup is the environment and the files the sandboxes get, given the
// values of the settings now. A file that cannot be written (a value with
// characters that would break it) is left out and named in problems.
func (a Addon) SandboxSetup(value func(key string) string) (env map[string]string, files []SandboxWanted, problems []string) {
	gateway := a.GatewayInUse(value)
	get := func(name string) (string, bool) {
		if _, ok := a.Setting(name); !ok {
			return "", false
		}
		if gateway && name == a.Gateway.URL {
			return GatewayURL(a.ID), true // the sandbox never gets the login, so it asks Unire
		}
		return value(name), true
	}
	if len(a.Sandbox.Env) > 0 {
		env = map[string]string{}
		keys := make([]string, 0, len(a.Sandbox.Env))
		for k := range a.Sandbox.Env {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			v, err := Expand(a.Sandbox.Env[k], get)
			if err != nil {
				problems = append(problems, fmt.Sprintf("%s: %v", k, err))
				continue
			}
			env[k] = v
		}
	}
	for _, f := range a.Sandbox.Files {
		if f.If != "" && value(f.If) == "" {
			files = append(files, SandboxWanted{To: f.To, Remove: true})
			continue
		}
		bad := ""
		text, err := Expand(f.Text, func(name string) (string, bool) {
			v, ok := get(name)
			if ok && strings.ContainsAny(v, unsafeInFile) && bad == "" {
				bad = name
			}
			return v, ok
		})
		switch {
		case err != nil:
			problems = append(problems, fmt.Sprintf("%s: %v", f.To, err))
		case bad != "":
			problems = append(problems, fmt.Sprintf("%s: the value of %q has characters that cannot go into a file", f.To, bad))
		default:
			files = append(files, SandboxWanted{To: f.To, Text: text})
		}
	}
	return env, files, problems
}
