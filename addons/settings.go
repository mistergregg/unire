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
//	"services": [{"name": "search", "image": "searxng/searxng:latest", "port": 8080,
//	              "env": {"SEARXNG_BASE_URL": "http://localhost:8080/"},
//	              "files": {"/etc/searxng/settings.yml": "services/searxng.yml"},
//	              "health": "/healthz", "when": {"setting": "mode", "equals": "builtin"}}]
//
// Setting values, and the add-on's own files, may be used in a service's env
// values and files as ${key}. ${instance_secret} is a random value kept for
// the add-on. See docs/addon-settings.md.

// Setting types.
const (
	TypeText   = "text"
	TypeSecret = "secret" // kept in the vault, never shown again
	TypeNumber = "number"
	TypeBool   = "bool" // "true" or "false"
	TypeSelect = "select"
	TypeURL    = "url" // http:// or https://
)

// InstanceSecret is the ${...} name of a random value Unire keeps per add-on.
const InstanceSecret = "instance_secret"

// ServicesDir is the folder of an add-on whose files belong to its services:
// they are neither part of the image nor of the agent's skill.
const ServicesDir = "services"

// Limits.
const (
	maxSettings    = 30
	maxServices    = 5
	maxValueLength = 2000
	maxVaultName   = 64 // the vault's limit on a secret's name
)

// When makes a setting or service depend on another setting's value.
type When struct {
	Setting string `json:"setting"`
	Equals  string `json:"equals"`
}

// Setting is one thing the owner can configure.
type Setting struct {
	Key     string   `json:"key"`
	Label   string   `json:"label"`
	Type    string   `json:"type"`
	Default string   `json:"default,omitempty"`
	Help    string   `json:"help,omitempty"`
	Options []string `json:"options,omitempty"` // for a select
	Show    *When    `json:"show,omitempty"`    // only shown while another setting has this value
}

// Service is a container the add-on needs. Unire runs it on its own Docker
// network, reachable from Unire by name (never from the sandbox).
type Service struct {
	Name   string            `json:"name"`
	Image  string            `json:"image"`
	Port   int               `json:"port"`
	Env    map[string]string `json:"env,omitempty"`
	Files  map[string]string `json:"files,omitempty"`  // path in the container -> file in the add-on
	Health string            `json:"health,omitempty"` // HTTP path that answers 200 when it is ready
	Memory string            `json:"memory,omitempty"` // Docker memory limit, such as "512m"
	When   *When             `json:"when,omitempty"`   // runs only while a setting has this value
}

var (
	keyRe     = regexp.MustCompile(`^[a-z][a-z0-9-]{0,29}$`)
	svcNameRe = regexp.MustCompile(`^[a-z][a-z0-9-]{0,29}$`)
	imageRe   = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/:@-]{0,199}$`)
	memoryRe  = regexp.MustCompile(`^[1-9][0-9]{0,5}[mg]$`)
	refRe     = regexp.MustCompile(`\$\{([a-z][a-z0-9_-]*)\}`)
)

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
func validateExtras(id string, settings []Setting, services []Service) error {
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
		}
		switch s.Type {
		case TypeText, TypeSecret, TypeNumber, TypeBool, TypeURL:
		case TypeSelect:
			if len(s.Options) == 0 {
				return fmt.Errorf("setting %q is a select with no options", s.Key)
			}
		default:
			return fmt.Errorf("setting %q has unknown type %q", s.Key, s.Type)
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
		}
		names[v.Name] = true
		if v.When != nil {
			if _, ok := byKey[v.When.Setting]; !ok {
				return fmt.Errorf("service %q depends on %q, which is not a setting", v.Name, v.When.Setting)
			}
		}
		known := func(name string) error {
			if name == InstanceSecret {
				return nil
			}
			if _, ok := byKey[name]; !ok {
				return fmt.Errorf("service %q uses ${%s}, which is not a setting", v.Name, name)
			}
			return nil
		}
		for k, val := range v.Env {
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
	return nil
}
