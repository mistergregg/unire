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
  "name": "Demo", "summary": "Search.",
  "settings": [
    {"key": "mode", "label": "Mode", "type": "select", "options": ["builtin", "external"], "default": "builtin"},
    {"key": "url", "label": "Address", "type": "url", "show": {"setting": "mode", "equals": "external"}},
    {"key": "api-key", "label": "Key", "type": "secret"},
    {"key": "count", "label": "Results", "type": "number", "default": "5"},
    {"key": "safe", "label": "Safe search", "type": "bool", "default": "true"}
  ],
  "services": [
    {"name": "search", "image": "example/engine:latest", "port": 8080, "memory": "512m",
     "env": {"ENGINE_SECRET": "${instance_secret}", "LIMIT": "${count}"},
     "files": {"/etc/engine/settings.yml": "services/engine.yml"},
     "health": "/healthz", "when": {"setting": "mode", "equals": "builtin"}}
  ]
}`

func searchFS(manifest string) fstest.MapFS {
	return fstest.MapFS{
		"demo/SKILL.md":              {Data: []byte("---\nname: demo\ndescription: Demo add-on.\n---\nUse it.\n")},
		"demo/addon.json":            {Data: []byte(manifest)},
		"demo/install.sh":            {Data: []byte("true\n")},
		"demo/services/engine.yml":   {Data: []byte("use_default_settings: true\n")},
		"demo/services/notes.md":     {Data: []byte("not for the agent")},
		"demo/bin/unire-demo-helper": {Data: []byte("#!/bin/sh\n")},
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
	other["demo/services/engine.yml"] = &fstest.MapFile{Data: []byte("changed\n")}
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

func TestOrderSettingsAndLabels(t *testing.T) {
	st := Setting{Label: "Order", Type: TypeOrder, Options: []string{"a", "b", "c"}}
	for _, c := range []struct {
		in, want string
		bad      bool
	}{
		{"a,b,c", "a,b,c", false},
		{" b , !a ", "b,!a", false},
		{"!a,!b", "!a,!b", false},
		{"a,a", "", true},
		{"a,!a", "", true},
		{"a,zzz", "", true},
		{"a,,b", "", true},
	} {
		got, err := st.Validate(c.in)
		if (err != nil) != c.bad || got != c.want {
			t.Errorf("order %q: got %q, %v", c.in, got, err)
		}
	}
	good := `{"settings":[{"key":"o","label":"Order","type":"order","options":["a","b"],"labels":{"a":"Alpha"},"default":"b,a"}]}`
	bad := map[string]string{
		`{"settings":[{"key":"o","label":"x","type":"order"}]}`:                                       "no options",
		`{"settings":[{"key":"o","label":"x","type":"order","options":["a","a"]}]}`:                   "repeated",
		`{"settings":[{"key":"o","label":"x","type":"order","options":["a,b"]}]}`:                     "invalid",
		`{"settings":[{"key":"o","label":"x","type":"order","options":["a"],"labels":{"zzz":"Z"}}]}`:  "labels",
		`{"settings":[{"key":"o","label":"x","type":"order","options":["a"],"default":"b"}]}`:         "bad default",
		`{"settings":[{"key":"o","label":"x","type":"select","options":["a"],"labels":{"zzz":"Z"}}]}`: "labels",
	}
	load := func(manifest string) ([]Addon, []string) {
		return Load(fstest.MapFS{"a/SKILL.md": {Data: []byte("---\nname: a\ndescription: d\n---\n")}, "a/addon.json": {Data: []byte(manifest)}}, "x/y")
	}
	if list, problems := load(good); len(list) != 1 || len(problems) != 0 {
		t.Fatalf("a good order setting: %v %v", list, problems)
	}
	for manifest, want := range bad {
		if list, problems := load(manifest); len(list) != 0 || len(problems) != 1 || !strings.Contains(problems[0], want) {
			t.Errorf("%s: want a problem about %q, got %v (%d loaded)", manifest, want, problems, len(list))
		}
	}
}

func TestToolsCommandAndServiceReferences(t *testing.T) {
	svc := `"services":[{"name":"engine","image":"python:3-slim","port":8000,"command":["python","/app/s.py"],"env":{"PEER":"${service_peer}"}},{"name":"peer","image":"x/y","port":1}]`
	tool := func(extra string) string {
		return `{` + svc + `,"tools":[{"name":"look","usage":"unire look \"<q>\" - look it up","service":"engine","path":"/look"` + extra + `}]}`
	}
	load := func(manifest string) ([]Addon, []string) {
		return Load(fstest.MapFS{"a/SKILL.md": {Data: []byte("---\nname: a\ndescription: d\n---\n")}, "a/addon.json": {Data: []byte(manifest)}}, "x/y")
	}
	list, problems := load(tool(""))
	if len(list) != 1 || len(problems) != 0 {
		t.Fatalf("good manifest: %v %v", problems, list)
	}
	if a := list[0]; len(a.Tools) != 1 || a.Tools[0].Service != "engine" || len(a.Services[0].Command) != 2 {
		t.Errorf("tools/command not read: %+v", a)
	}
	for name, manifest := range map[string]string{
		"reserved name":   strings.Replace(tool(""), `"name":"look"`, `"name":"share"`, 1),
		"bad name":        strings.Replace(tool(""), `"name":"look"`, `"name":"Look It"`, 1),
		"usage lacks cmd": strings.Replace(tool(""), `unire look`, `run look`, 1),
		"path":            strings.Replace(tool(""), `"/look"`, `"look"`, 1),
		"path with query": strings.Replace(tool(""), `"/look"`, `"/look?x=1"`, 1),
		"unknown service": strings.Replace(tool(""), `"service":"engine"`, `"service":"ghost"`, 1),
		"duplicate":       strings.Replace(tool(""), `}]}`, `},{"name":"look","usage":"unire look - again","service":"engine","path":"/b"}]}`, 1),
		"unknown peer":    strings.Replace(tool(""), `${service_peer}`, `${service_ghost}`, 1),
		"empty command":   strings.Replace(tool(""), `["python","/app/s.py"]`, `["python",""]`, 1),
	} {
		if l, p := load(manifest); len(l) != 0 || len(p) != 1 {
			t.Errorf("%s: should be refused, got %v (%d loaded)", name, p, len(l))
		}
	}
	if !IsReservedTool("pr") || IsReservedTool("look") {
		t.Error("IsReservedTool is wrong")
	}
}
