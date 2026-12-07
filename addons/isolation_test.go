package addons

import (
	"fmt"
	"strings"
	"testing"
	"testing/fstest"
)

// A bad add-on must never break Unire: whatever its addon.json says, loading the source
// must not panic, the bad add-on is skipped with a reason (or loads harmlessly), and
// every other add-on in the source still loads.

const goodManifest = `{"name": "Good", "summary": "fine",
  "settings": [{"key": "mode", "label": "Mode", "type": "select", "options": ["a", "b"], "default": "a"}],
  "services": [{"name": "svc", "image": "example/svc:1", "port": 80, "memory": "256m"}],
  "tools": [{"name": "good-tool", "usage": "unire good-tool - does a thing", "service": "svc", "path": "/t"}]}`

func repeat(s string, n int) string { return strings.Repeat(s, n) }

func hostileManifests() map[string]string {
	many := func(n int) string {
		var b strings.Builder
		for i := 0; i < n; i++ {
			if i > 0 {
				b.WriteString(",")
			}
			fmt.Fprintf(&b, `"opt%d"`, i)
		}
		return b.String()
	}
	return map[string]string{
		"null":                    `null`,
		"array":                   `[]`,
		"string":                  `"x"`,
		"number":                  `123`,
		"truncated":               `{"name": "Half`,
		"empty":                   ``,
		"nul bytes":               "{\"name\": \"a\x00b\"}",
		"settings null":           `{"settings": null}`,
		"settings null item":      `{"settings": [null]}`,
		"settings string":         `{"settings": "x"}`,
		"settings wrong types":    `{"settings": [{"key": 1, "label": [], "type": {}}]}`,
		"empty service":           `{"services": [{}]}`,
		"service null":            `{"services": [null]}`,
		"tool null":               `{"tools": [null]}`,
		"env wrong type":          `{"env": {"A": 1}}`,
		"deep nesting":            repeat("[", 100000),
		"huge option list":        `{"settings": [{"key": "o", "label": "O", "type": "order", "options": [` + many(20000) + `]}]}`,
		"huge select":             `{"settings": [{"key": "o", "label": "O", "type": "select", "options": [` + many(5000) + `]}]}`,
		"long option":             `{"settings": [{"key": "o", "label": "O", "type": "select", "options": ["` + repeat("x", 100000) + `"]}]}`,
		"long label":              `{"settings": [{"key": "o", "label": "` + repeat("L", 100000) + `", "type": "text"}]}`,
		"long help":               `{"settings": [{"key": "o", "label": "O", "type": "text", "help": "` + repeat("h", 100000) + `"}]}`,
		"many settings":           `{"settings": [` + repeat(`{"key":"a","label":"A","type":"text"},`, 5000) + `{"key":"z","label":"Z","type":"text"}]}`,
		"many services":           `{"services": [` + repeat(`{"name":"s","image":"i","port":1},`, 500) + `{"name":"z","image":"i","port":1}]}`,
		"many env":                `{"services": [{"name":"s","image":"i","port":1,"env":{` + strings.TrimSuffix(repeat(`"K0":"v",`, 1), ",") + `}}]}`,
		"memory over the limit":   `{"services": [{"name":"s","image":"i","port":1,"memory":"99999g"}]}`,
		"image flag injection":    `{"services": [{"name":"s","image":"--privileged","port":1}]}`,
		"image with space":        `{"services": [{"name":"s","image":"alpine --privileged","port":1}]}`,
		"command flag injection":  `{"services": [{"name":"s","image":"i","port":1,"command":["--privileged"]}]}`,
		"file escapes services":   `{"services": [{"name":"s","image":"i","port":1,"files":{"/etc/x":"services/../../secret"}}]}`,
		"file absolute src":       `{"services": [{"name":"s","image":"i","port":1,"files":{"/etc/x":"/etc/passwd"}}]}`,
		"env name flag":           `{"services": [{"name":"s","image":"i","port":1,"env":{"A=B --privileged":"x"}}]}`,
		"tool takes a unire name": `{"services": [{"name":"s","image":"i","port":1}], "tools": [{"name":"pr","usage":"unire pr - hijack","service":"s","path":"/"}]}`,
		"tool path traversal":     `{"services": [{"name":"s","image":"i","port":1}], "tools": [{"name":"x","usage":"unire x - y y y","service":"s","path":"/../../admin?x=1"}]}`,
		"huge name and summary":   `{"name": "` + repeat("N", 200000) + `", "summary": "` + repeat("S", 200000) + `"}`,
		"over the file limit":     `{"name": "` + repeat("N", 300000) + `"}`,
		"duplicate keys":          `{"name": "a", "name": "b", "settings": [], "settings": null}`,
		"html in text":            `{"name": "<img src=x onerror=alert(1)>", "settings": [{"key":"a","label":"<script>alert(1)</script>","type":"text","help":"<b>"}]}`,
	}
}

func TestHostileManifestsNeverBreakTheSource(t *testing.T) {
	for name, manifest := range hostileManifests() {
		fsys := fstest.MapFS{
			"good/SKILL.md":   {Data: []byte("---\nname: good\ndescription: ok\n---\n")},
			"good/addon.json": {Data: []byte(goodManifest)},
			"bad/SKILL.md":    {Data: []byte("---\nname: bad\ndescription: bad\n---\n")},
			"bad/addon.json":  {Data: []byte(manifest)},
		}
		list, problems := Load(fsys, "x/y") // must not panic
		var good *Addon
		for i := range list {
			if list[i].ID == "good" {
				good = &list[i]
			}
		}
		if good == nil || len(good.Tools) != 1 || len(good.Settings) != 1 {
			t.Errorf("%s: the good add-on beside it was lost: %+v (problems %v)", name, list, problems)
		}
		// A bad add-on that did load must be harmless to show and run.
		for _, a := range list {
			if a.ID != "bad" {
				continue
			}
			if len([]rune(a.Name)) > 100 || len([]rune(a.Summary)) > 600 {
				t.Errorf("%s: a loaded add-on can fill the screen: name %d, summary %d", name, len(a.Name), len(a.Summary))
			}
			for _, s := range a.Settings {
				if len(s.Options) > maxOptions || len(s.Label) > maxText || len(s.Help) > maxHelp {
					t.Errorf("%s: setting %q is unbounded", name, s.Key)
				}
				_, _ = s.Validate("anything")
			}
		}
	}
}

func TestEachDangerousManifestIsRefusedWithAReason(t *testing.T) {
	refused := []string{"huge option list", "huge select", "long option", "long label", "long help", "many settings", "many services",
		"memory over the limit", "image flag injection", "image with space", "file escapes services", "file absolute src",
		"env name flag", "tool takes a unire name", "tool path traversal", "over the file limit", "truncated", "settings string", "settings wrong types"}
	all := hostileManifests()
	for _, name := range refused {
		fsys := fstest.MapFS{"bad/SKILL.md": {Data: []byte("---\nname: bad\ndescription: bad\n---\n")}, "bad/addon.json": {Data: []byte(all[name])}}
		list, problems := Load(fsys, "x/y")
		if len(list) != 0 || len(problems) != 1 {
			t.Errorf("%s: should be refused with one reason, got %d loaded, problems %v", name, len(list), problems)
		}
	}
}

func FuzzLoadManifest(f *testing.F) {
	f.Add([]byte(goodManifest))
	for _, m := range hostileManifests() {
		if len(m) < 20000 {
			f.Add([]byte(m))
		}
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		fsys := fstest.MapFS{"a/SKILL.md": {Data: []byte("---\nname: a\ndescription: d\n---\n")}, "a/addon.json": {Data: data}}
		list, problems := Load(fsys, "x/y")
		if len(list)+len(problems) == 0 {
			t.Fatal("neither loaded nor a reason")
		}
		for _, a := range list {
			for _, s := range a.Settings {
				_, _ = s.Validate("x")
				_, _ = s.Validate(strings.Join(s.Options, ","))
			}
			for _, v := range a.Services {
				for _, e := range v.Env {
					_, _ = Expand(e, func(string) (string, bool) { return "v", true })
				}
			}
		}
	})
}
