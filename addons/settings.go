package addons

import (
	"fmt"
	"path"
	"regexp"
	"strconv"
	"strings"
)

// An add-on can ask the owner for settings and can run services (containers
// Unire starts for it). Both are declared in addon.json:
//
//	"settings": [{"key": "mode", "label": "Mode", "type": "select",
//	              "options": ["builtin", "external"], "default": "builtin"}],
//	"services": [{"name": "engine", "image": "example/engine:latest", "port": 8080,
//	              "env": {"MODE": "${mode}"},
//	              "files": {"/etc/engine/settings.yml": "services/engine.yml"},
//	              "health": "/healthz", "when": {"setting": "mode", "equals": "builtin"}}]
//
// Setting values, and the add-on's own files, may be used in a service's env
// values and files as ${key}. ${instance_secret} is a random value kept for
// the add-on, and ${service_<name>} is where another service of the add-on can
// be reached by a service of it. An add-on can also add commands for agents
// that Unire hands to one of its services ("tools"). See docs/addon-settings.md.

// Setting types.
const (
	TypeText   = "text"
	TypeSecret = "secret" // kept in the vault, never shown again
	TypeNumber = "number"
	TypeBool   = "bool" // "true" or "false"
	TypeSelect = "select"
	TypeURL    = "url" // http:// or https://
	// TypeOrder is a list of the options in the order they are tried, each on or
	// off. Its value is the option ids in order, comma separated, an id that is
	// off with a leading "!": "a,!b,c". An option left out is off.
	TypeOrder = "order"
)

// ServiceRefPrefix starts the name of the placeholder for a service's address:
// ${service_search} is where the add-on's service "search" can be reached.
const ServiceRefPrefix = "service_"

// InstanceSecret is the ${...} name of a random value Unire keeps per add-on.
const InstanceSecret = "instance_secret"

// ServicesDir is the folder of an add-on whose files belong to its services:
// they are neither part of the image nor of the agent's skill.
const ServicesDir = "services"

// Limits.
const (
	maxSettings    = 30
	maxServices    = 5
	maxTools       = 5
	maxCommand     = 20
	maxOptions     = 50  // choices in a select or an order
	maxText        = 100 // an option, a label or a setting's label
	maxHelp        = 600
	maxEnv         = 50
	maxFiles       = 10
	maxMemoryMB    = 8192 // the most memory a service may ask for
	maxValueLength = 2000
	maxVaultName   = 64 // the vault's limit on a secret's name
)

// When makes a setting or service depend on another setting's value.
type When struct {
	Setting string `json:"setting"`
	Equals  string `json:"equals"`
}

// AgentTool is a command the add-on gives agents while it is on and the service
// it names is running: `unire <name> <text>`. Unire POSTs {"tool", "args"} as JSON
// to Path on that service and gives the agent the plain-text answer.
type AgentTool struct {
	Name    string `json:"name"`
	Usage   string `json:"usage"` // what the agent is told: the command and when to use it
	Service string `json:"service"`
	Path    string `json:"path"`
}

// Setting is one thing the owner can configure.
type Setting struct {
	Key     string   `json:"key"`
	Label   string   `json:"label"`
	Type    string   `json:"type"`
	Default string   `json:"default,omitempty"`
	Help    string   `json:"help,omitempty"`
	Options []string `json:"options,omitempty"` // for a select or an order
	// Labels name the options for the owner (option id -> text).
	Labels map[string]string `json:"labels,omitempty"`
	Show   *When             `json:"show,omitempty"` // only shown while another setting has this value
	// Build makes the value part of the image: install.sh gets it as the
	// environment variable UNIRE_<KEY> (dashes become underscores) and the
	// image is built again when it changes. Only a select, an order, a bool or
	// a number can be one, so nothing the owner types reaches the build.
	Build bool `json:"build,omitempty"`
	// Within, for a select, names an order setting: the value must be one that is
	// switched on there (a default JDK must be one of the JDKs installed).
	Within string `json:"within,omitempty"`
}

// BuildEnvName is the environment variable install.sh reads a build setting from.
func BuildEnvName(key string) string {
	return "UNIRE_" + strings.ToUpper(strings.ReplaceAll(key, "-", "_"))
}

// OrderOn is the ids switched on in the value of an order setting, in order:
// "a,!b,c" gives a and c.
func OrderOn(v string) []string {
	var out []string
	for _, part := range strings.Split(v, ",") {
		part = strings.TrimSpace(part)
		if part != "" && !strings.HasPrefix(part, "!") {
			out = append(out, part)
		}
	}
	return out
}

// CheckWithin checks the selects that must be one of an order setting's
// switched-on options, given the values now (by key, defaults filled in).
func (a Addon) CheckWithin(value func(key string) string) error {
	for _, s := range a.Settings {
		if s.Within == "" || s.Type != TypeSelect {
			continue
		}
		v := value(s.Key)
		if v == "" {
			continue
		}
		on := OrderOn(value(s.Within))
		found := false
		for _, o := range on {
			found = found || o == v
		}
		if !found {
			from, _ := a.Setting(s.Within)
			return fmt.Errorf("%s is %q, which is not switched on in %s", s.Label, v, from.Label)
		}
	}
	return nil
}

// Service is a container the add-on needs. Unire runs it on its own Docker
// network, reachable from Unire by name (never from the sandbox).
type Service struct {
	Name  string            `json:"name"`
	Image string            `json:"image"`
	Port  int               `json:"port"`
	Env   map[string]string `json:"env,omitempty"`
	// Command replaces the image's own command, for an image that runs a script of
	// the add-on (copied in with Files) such as python:3-slim.
	Command []string          `json:"command,omitempty"`
	Files   map[string]string `json:"files,omitempty"`  // path in the container -> file in the add-on
	Health  string            `json:"health,omitempty"` // HTTP path that answers 200 when it is ready
	Memory  string            `json:"memory,omitempty"` // Docker memory limit, such as "512m"
	When    *When             `json:"when,omitempty"`   // runs only while a setting has this value
}

// reservedTools are the commands Unire itself answers; an add-on cannot take one.
// Keep in step with internal/tools (a test there checks it).
var reservedTools = map[string]bool{
	"name": true, "ask": true, "wait": true, "pr": true, "pr-body": true, "share": true, "branches": true,
	"automation": true, "pr-status": true, "pr-logs": true, "pr-comments": true, "pr-reply": true,
	"pr-close": true, "pr-reopen": true, "pr-list": true, "pr-update": true, "pr-merge": true,
	"memory": true, "repo": true, "repo-audit": true, "parent": true,
}

// IsReservedTool reports whether name is a command Unire answers itself.
func IsReservedTool(name string) bool { return reservedTools[name] }

var (
	toolNameRe = regexp.MustCompile(`^[a-z][a-z-]{0,19}$`)
	keyRe      = regexp.MustCompile(`^[a-z][a-z0-9-]{0,29}$`)
	svcNameRe  = regexp.MustCompile(`^[a-z][a-z0-9-]{0,29}$`)
	imageRe    = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/:@-]{0,199}$`)
	memoryRe   = regexp.MustCompile(`^[1-9][0-9]{0,5}[mg]$`)
	refRe      = regexp.MustCompile(`\$\{([a-z][a-z0-9_-]*)\}`)
)

// memoryMB is a Docker memory limit such as 512m or 2g in megabytes.
func memoryMB(m string) int {
	n, _ := strconv.Atoi(m[:len(m)-1])
	if m[len(m)-1] == 'g' {
		n *= 1024
	}
	return n
}

// Setting returns the add-on's setting with key.
func (a Addon) Setting(key string) (Setting, bool) {
	for _, s := range a.Settings {
		if s.Key == key {
			return s, true
		}
	}
	return Setting{}, false
}

// Validate checks one value for a setting, returning it cleaned.
func (s Setting) Validate(v string) (string, error) {
	v = strings.TrimSpace(v)
	if len(v) > maxValueLength {
		return "", fmt.Errorf("%s is too long", s.Label)
	}
	if v == "" {
		return "", nil
	}
	switch s.Type {
	case TypeNumber:
		if _, err := strconv.ParseFloat(v, 64); err != nil {
			return "", fmt.Errorf("%s must be a number", s.Label)
		}
	case TypeBool:
		if v != "true" && v != "false" {
			return "", fmt.Errorf("%s must be on or off", s.Label)
		}
	case TypeSelect:
		for _, o := range s.Options {
			if o == v {
				return v, nil
			}
		}
		return "", fmt.Errorf("%s must be one of: %s", s.Label, strings.Join(s.Options, ", "))
	case TypeOrder:
		seen := map[string]bool{}
		var out []string
		for _, part := range strings.Split(v, ",") {
			part = strings.TrimSpace(part)
			id := strings.TrimPrefix(part, "!")
			known := false
			for _, o := range s.Options {
				known = known || o == id
			}
			if !known || seen[id] {
				return "", fmt.Errorf("%s: %q is not one of %s, or is listed twice", s.Label, id, strings.Join(s.Options, ", "))
			}
			seen[id] = true
			out = append(out, part)
		}
		return strings.Join(out, ","), nil
	case TypeURL:
		if (!strings.HasPrefix(v, "http://") && !strings.HasPrefix(v, "https://")) || strings.ContainsAny(v, " \t\r\n") {
			return "", fmt.Errorf("%s must be an http:// or https:// address", s.Label)
		}
	}
	return v, nil
}

// Matches reports whether the when-condition holds, given the current values.
func (w *When) Matches(value func(key string) string) bool {
	return w == nil || value(w.Setting) == w.Equals
}

// Expand replaces each ${name} in s with get(name). A name get does not know
// is an error, so a typo in an add-on shows up instead of becoming "".
func Expand(s string, get func(name string) (string, bool)) (string, error) {
	var missing string
	out := refRe.ReplaceAllStringFunc(s, func(m string) string {
		name := refRe.FindStringSubmatch(m)[1]
		v, ok := get(name)
		if !ok && missing == "" {
			missing = name
		}
		return v
	})
	if missing != "" {
		return "", fmt.Errorf("${%s} is not a setting of this add-on", missing)
	}
	return out, nil
}

// refs are the names used as ${name} in s.
func refs(s string) []string {
	var out []string
	for _, m := range refRe.FindAllStringSubmatch(s, -1) {
		out = append(out, m[1])
	}
	return out
}

// validateExtras checks the settings and services read from addon.json.
func validateExtras(id string, settings []Setting, services []Service, tools []AgentTool) error {
	if len(settings) > maxSettings {
		return fmt.Errorf("more than %d settings", maxSettings)
	}
	if len(services) > maxServices {
		return fmt.Errorf("more than %d services", maxServices)
	}
	byKey := map[string]Setting{}
	for i, s := range settings {
		switch {
		case !keyRe.MatchString(s.Key):
			return fmt.Errorf("setting %d: key %q must be lower case letters, digits and dashes", i+1, s.Key)
		case byKey[s.Key].Key != "":
			return fmt.Errorf("setting %q is listed twice", s.Key)
		case strings.TrimSpace(s.Label) == "":
			return fmt.Errorf("setting %q has no label", s.Key)
		case len(s.Label) > maxText || len(s.Help) > maxHelp:
			return fmt.Errorf("setting %q: the label is over %d or the help over %d characters", s.Key, maxText, maxHelp)
		case len(s.Options) > maxOptions || len(s.Labels) > maxOptions:
			return fmt.Errorf("setting %q has more than %d options", s.Key, maxOptions)
		}
		switch s.Type {
		case TypeText, TypeSecret, TypeNumber, TypeBool, TypeURL:
		case TypeSelect, TypeOrder:
			if len(s.Options) == 0 {
				return fmt.Errorf("setting %q is a %s with no options", s.Key, s.Type)
			}
			opts := map[string]bool{}
			for _, o := range s.Options {
				if len(o) > maxText || (s.Type == TypeOrder && !keyRe.MatchString(o)) || strings.TrimSpace(o) == "" || strings.ContainsAny(o, ",!") || opts[o] {
					return fmt.Errorf("setting %q has an invalid or repeated option %q", s.Key, o)
				}
				opts[o] = true
			}
			for k, text := range s.Labels {
				if len(text) > maxText {
					return fmt.Errorf("setting %q: the label of option %q is over %d characters", s.Key, k, maxText)
				}
				if !opts[k] {
					return fmt.Errorf("setting %q labels %q, which is not one of its options", s.Key, k)
				}
			}
		default:
			return fmt.Errorf("setting %q has unknown type %q", s.Key, s.Type)
		}
		if s.Build && s.Type != TypeSelect && s.Type != TypeOrder && s.Type != TypeBool && s.Type != TypeNumber {
			return fmt.Errorf("setting %q: only a select, order, bool or number can be a build setting", s.Key)
		}
		if s.Within != "" && s.Type != TypeSelect {
			return fmt.Errorf("setting %q: within only works for a select", s.Key)
		}
		if s.Type == TypeSecret {
			if s.Default != "" {
				return fmt.Errorf("secret setting %q cannot have a default", s.Key)
			}
			if len("addon."+id+"."+s.Key) > maxVaultName {
				return fmt.Errorf("secret setting %q: the add-on id is too long to store it", s.Key)
			}
		}
		if s.Default != "" {
			if _, err := s.Validate(s.Default); err != nil {
				return fmt.Errorf("setting %q has a bad default: %v", s.Key, err)
			}
		}
		byKey[s.Key] = s
	}
	for _, s := range settings {
		if s.Within != "" {
			if o, ok := byKey[s.Within]; !ok || o.Type != TypeOrder {
				return fmt.Errorf("setting %q: within %q must be an order setting", s.Key, s.Within)
			}
		}
		if s.Show != nil {
			if _, ok := byKey[s.Show.Setting]; !ok || s.Show.Setting == s.Key {
				return fmt.Errorf("setting %q depends on %q, which is not another setting", s.Key, s.Show.Setting)
			}
		}
	}
	names := map[string]bool{}
	for _, v := range services {
		switch {
		case !svcNameRe.MatchString(v.Name):
			return fmt.Errorf("service name %q must be lower case letters, digits and dashes", v.Name)
		case names[v.Name]:
			return fmt.Errorf("service %q is listed twice", v.Name)
		case !imageRe.MatchString(v.Image):
			return fmt.Errorf("service %q has an invalid image", v.Name)
		case v.Port < 1 || v.Port > 65535:
			return fmt.Errorf("service %q needs a port between 1 and 65535", v.Name)
		case v.Health != "" && !strings.HasPrefix(v.Health, "/"):
			return fmt.Errorf("service %q: health must be a path starting with /", v.Name)
		case v.Memory != "" && !memoryRe.MatchString(v.Memory):
			return fmt.Errorf("service %q: memory must look like 512m or 2g", v.Name)
		case v.Memory != "" && memoryMB(v.Memory) > maxMemoryMB:
			return fmt.Errorf("service %q: memory is over the limit of %d MB", v.Name, maxMemoryMB)
		case len(v.Env) > maxEnv || len(v.Files) > maxFiles:
			return fmt.Errorf("service %q: more than %d environment values or %d files", v.Name, maxEnv, maxFiles)
		}
		names[v.Name] = true
		if len(v.Command) > maxCommand {
			return fmt.Errorf("service %q: the command has more than %d parts", v.Name, maxCommand)
		}
		for _, c := range v.Command {
			if c == "" || len(c) > 300 {
				return fmt.Errorf("service %q: the command has an empty or very long part", v.Name)
			}
		}
		if v.When != nil {
			if _, ok := byKey[v.When.Setting]; !ok {
				return fmt.Errorf("service %q depends on %q, which is not a setting", v.Name, v.When.Setting)
			}
		}
		known := func(name string) error {
			if name == InstanceSecret {
				return nil
			}
			if n, ok := strings.CutPrefix(name, ServiceRefPrefix); ok {
				for _, other := range services {
					if other.Name == n {
						return nil
					}
				}
				return fmt.Errorf("service %q uses ${%s}, but the add-on has no service %q", v.Name, name, n)
			}
			if _, ok := byKey[name]; !ok {
				return fmt.Errorf("service %q uses ${%s}, which is not a setting", v.Name, name)
			}
			return nil
		}
		for k, val := range v.Env {
			if len(val) > maxValueLength {
				return fmt.Errorf("service %q: the environment value %q is over %d characters", v.Name, k, maxValueLength)
			}
			if k == "" || strings.ContainsAny(k, "= \t\r\n") {
				return fmt.Errorf("service %q has an invalid environment name %q", v.Name, k)
			}
			for _, r := range refs(val) {
				if err := known(r); err != nil {
					return err
				}
			}
		}
		for dst, src := range v.Files {
			if !path.IsAbs(dst) || path.Clean(dst) != dst || dst == "/" {
				return fmt.Errorf("service %q: %q is not a clean absolute path in the container", v.Name, dst)
			}
			if clean := path.Clean(src); clean != src || !strings.HasPrefix(src, ServicesDir+"/") || strings.Contains(src, "..") {
				return fmt.Errorf("service %q: file %q must be inside the %s/ folder", v.Name, src, ServicesDir)
			}
		}
	}
	if len(tools) > maxTools {
		return fmt.Errorf("more than %d tools", maxTools)
	}
	toolNames := map[string]bool{}
	for _, t := range tools {
		switch {
		case !toolNameRe.MatchString(t.Name):
			return fmt.Errorf("tool name %q must be lower case letters and dashes", t.Name)
		case reservedTools[t.Name]:
			return fmt.Errorf("tool %q is a command Unire answers itself", t.Name)
		case toolNames[t.Name]:
			return fmt.Errorf("tool %q is listed twice", t.Name)
		case len(t.Usage) < 10 || len(t.Usage) > 800 || !strings.Contains(t.Usage, "unire "+t.Name):
			return fmt.Errorf("tool %q needs a usage text (10 to 800 characters) that shows the command, unire %s", t.Name, t.Name)
		case t.Path == "" || t.Path[0] != '/' || len(t.Path) > 100 || strings.ContainsAny(t.Path, " \t\r\n?#"):
			return fmt.Errorf("tool %q: path must start with / and have no spaces, ? or #", t.Name)
		case !names[t.Service]:
			return fmt.Errorf("tool %q uses the service %q, which the add-on does not have", t.Name, t.Service)
		}
		toolNames[t.Name] = true
	}
	return nil
}
