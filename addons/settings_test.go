package addons

import (
	"archive/tar"
	"bytes"
	"io"
	"strings"
	"testing"
	"testing/fstest"
)

const searchJSON = `{
  "name": "Web search", "summary": "Search.",
  "settings": [
    {"key": "mode", "label": "Mode", "type": "select", "options": ["builtin", "external"], "default": "builtin"},
    {"key": "url", "label": "Address", "type": "url", "show": {"setting": "mode", "equals": "external"}},
    {"key": "api-key", "label": "Key", "type": "secret"},
    {"key": "count", "label": "Results", "type": "number", "default": "5"},
    {"key": "safe", "label": "Safe search", "type": "bool", "default": "true"}
  ],
  "services": [
    {"name": "search", "image": "searxng/searxng:latest", "port": 8080, "memory": "512m",
     "env": {"SEARXNG_SECRET": "${instance_secret}", "LIMIT": "${count}"},
     "files": {"/etc/searxng/settings.yml": "services/searxng.yml"},
     "health": "/healthz", "when": {"setting": "mode", "equals": "builtin"}}
  ]
}`

func searchFS(manifest string) fstest.MapFS {
	return fstest.MapFS{
		"web-search/SKILL.md":                {Data: []byte("---\nname: web-search\ndescription: Search the web.\n---\nUse unire search.\n")},
		"web-search/addon.json":              {Data: []byte(manifest)},
		"web-search/install.sh":              {Data: []byte("true\n")},
		"web-search/services/searxng.yml":    {Data: []byte("use_default_settings: true\n")},
		"web-search/services/notes.md":       {Data: []byte("not for the agent")},
		"web-search/bin/unire-search-helper": {Data: []byte("#!/bin/sh\n")},
	}
}

func TestLoadReadsSettingsAndServices(t *testing.T) {
	list, problems := Load(searchFS(searchJSON), "x/y")
	if len(problems) != 0 || len(list) != 1 {
		t.Fatalf("%+v %v", list, problems)
	}
	a := list[0]
	if len(a.Settings) != 5 || len(a.Services) != 1 {
		t.Fatalf("settings %d services %d", len(a.Settings), len(a.Services))
	}
	if s, ok := a.Setting("count"); !ok || s.Default != "5" {
		t.Errorf("count = %+v %v", s, ok)
	}
	if _, ok := a.Setting("nope"); ok {
		t.Error("an unknown setting was found")
	}
	if v := a.Services[0]; v.Port != 8080 || v.When == nil || v.When.Equals != "builtin" {
		t.Errorf("service = %+v", v)
	}
}

func TestServiceFilesAreNeitherInTheImageNorTheSkill(t *testing.T) {
	list, _ := Load(searchFS(searchJSON), "x/y")
	a := list[0]
	for p := range a.Skill {
		if strings.HasPrefix(p, "services/") {
			t.Errorf("skill has %s", p)
		}
	}
	tarball, _, err := Context(list)
	if err != nil {
		t.Fatal(err)
	}
	tr := tar.NewReader(bytes.NewReader(tarball))
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(h.Name, "services/") {
			t.Errorf("image context has %s", h.Name)
		}
	}
}

func TestChangingAServiceFileKeepsTheImageHash(t *testing.T) {
	a, _ := Load(searchFS(searchJSON), "x/y")
	other := searchFS(searchJSON)
	other["web-search/services/searxng.yml"] = &fstest.MapFile{Data: []byte("changed\n")}
	b, _ := Load(other, "x/y")
	_, h1, _ := Context(a)
	_, h2, _ := Context(b)
	if h1 != h2 {
		t.Error("a services/ file changed the image hash, so it would rebuild the image")
	}
}

func TestBadManifestsAreSkippedWithAReason(t *testing.T) {
	cases := map[string]string{
		`{"settings":[{"key":"Bad Key","label":"x","type":"text"}]}`:                                                               "key",
		`{"settings":[{"key":"a","label":"x","type":"text"},{"key":"a","label":"y","type":"text"}]}`:                               "twice",
		`{"settings":[{"key":"a","label":"x","type":"colour"}]}`:                                                                   "unknown type",
		`{"settings":[{"key":"a","label":"x","type":"select"}]}`:                                                                   "no options",
		`{"settings":[{"key":"a","label":"x","type":"secret","default":"p"}]}`:                                                     "default",
		`{"settings":[{"key":"a","label":"x","type":"number","default":"many"}]}`:                                                  "bad default",
		`{"settings":[{"key":"a","label":"x","type":"text","show":{"setting":"zzz","equals":"1"}}]}`:                               "depends",
		`{"services":[{"name":"s","image":"i","port":0}]}`:                                                                         "port",
		`{"services":[{"name":"s","image":"bad image","port":1}]}`:                                                                 "image",
		`{"services":[{"name":"s","image":"i","port":1,"memory":"lots"}]}`:                                                         "memory",
		`{"services":[{"name":"s","image":"i","port":1,"env":{"A":"${nothing}"}}]}`:                                                "not a setting",
		`{"services":[{"name":"s","image":"i","port":1,"files":{"/etc/x":"../secret"}}]}`:                                          "services/",
		`{"services":[{"name":"s","image":"i","port":1,"files":{"etc/x":"services/x"}}]}`:                                          "absolute",
		`{"services":[{"name":"s","image":"i","port":1,"when":{"setting":"zzz","equals":"1"}}]}`:                                   "depends",
		`{"services":[{"name":"s","image":"i","port":1,"health":"healthz"}]}`:                                                      "health",
		`{"settings":[{"key":"k","label":"x","type":"secret"}],"services":[{"name":"s","image":"i","port":1,"env":{"A":"${k}"}}]}`: "",
	}
	for manifest, want := range cases {
		fsys := fstest.MapFS{"a/SKILL.md": {Data: []byte("---\nname: a\ndescription: d\n---\n")}, "a/addon.json": {Data: []byte(manifest)}}
		list, problems := Load(fsys, "x/y")
		if want == "" {
			if len(list) != 1 {
				t.Errorf("%s: should load, got %v", manifest, problems)
			}
			continue
		}
		if len(list) != 0 || len(problems) != 1 || !strings.Contains(problems[0], want) {
			t.Errorf("%s: want a problem about %q, got %v (%d loaded)", manifest, want, problems, len(list))
		}
	}
}

func TestSettingValidate(t *testing.T) {
	sel := Setting{Label: "Mode", Type: TypeSelect, Options: []string{"a", "b"}}
	for _, c := range []struct {
		s    Setting
		in   string
		want string
		bad  bool
	}{
		{Setting{Label: "N", Type: TypeNumber}, " 12 ", "12", false},
		{Setting{Label: "N", Type: TypeNumber}, "x", "", true},
		{Setting{Label: "B", Type: TypeBool}, "true", "true", false},
		{Setting{Label: "B", Type: TypeBool}, "yes", "", true},
		{sel, "b", "b", false},
		{sel, "c", "", true},
		{Setting{Label: "U", Type: TypeURL}, "http://192.168.1.5:8080", "http://192.168.1.5:8080", false},
		{Setting{Label: "U", Type: TypeURL}, "192.168.1.5", "", true},
		{Setting{Label: "U", Type: TypeURL}, "http://a b", "", true},
		{Setting{Label: "T", Type: TypeText}, "", "", false},
		{Setting{Label: "T", Type: TypeText}, strings.Repeat("x", 3000), "", true},
	} {
		got, err := c.s.Validate(c.in)
		if (err != nil) != c.bad || got != c.want {
			t.Errorf("%s %q: got %q, %v", c.s.Type, c.in, got, err)
		}
	}
}

func TestExpand(t *testing.T) {
	get := func(n string) (string, bool) { v, ok := map[string]string{"a": "1", "b-c": "2"}[n]; return v, ok }
	if got, err := Expand("x=${a} y=${b-c} z", get); err != nil || got != "x=1 y=2 z" {
		t.Errorf("%q %v", got, err)
	}
	if _, err := Expand("${nope}", get); err == nil || !strings.Contains(err.Error(), "nope") {
		t.Errorf("an unknown name should fail, got %v", err)
	}
	if got, _ := Expand("no refs $a {a}", get); got != "no refs $a {a}" {
		t.Errorf("%q", got)
	}
}

func TestWhenMatches(t *testing.T) {
	val := func(k string) string { return map[string]string{"mode": "builtin"}[k] }
	var none *When
	if !none.Matches(val) || !(&When{"mode", "builtin"}).Matches(val) || (&When{"mode", "external"}).Matches(val) {
		t.Error("When.Matches is wrong")
	}
}
