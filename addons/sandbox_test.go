package addons

import (
	"github.com/mistergregg/unire/internal/preview"
	"strings"
	"testing"
	"testing/fstest"
)

func toolFS() fstest.MapFS {
	return fstest.MapFS{
		"j/SKILL.md":   {Data: []byte("---\nname: j\ndescription: d\n---\nx")},
		"j/install.sh": {Data: []byte("echo")},
		"j/addon.json": {Data: []byte(`{"settings":[
 {"key":"versions","label":"Versions","type":"order","options":["v2","v3"],"default":"v2,v3","build":true},
 {"key":"default-version","label":"Default version","type":"select","options":["v2","v3"],"default":"v3","within":"versions"},
 {"key":"mirror","label":"Mirror","type":"url"},
 {"key":"tok","label":"Token","type":"secret"}],
 "sandbox":{"env":{"TOOL_HOME":"/opt/tool/${default-version}"},
  "files":[{"to":"~/.m2/settings.xml","from":"sandbox/settings.xml","if":"mirror"}]}}`)},
		"j/sandbox/settings.xml": {Data: []byte("<!-- unire-managed --><url>${mirror}</url>")},
	}
}

func TestSandboxSetupAndBuild(t *testing.T) {
	list, _ := Load(toolFS(), "j")
	if len(list) != 1 {
		t.Fatalf("not loaded: %v", list)
	}
	a := list[0]
	vals := map[string]string{"versions": "v2,!v3", "default-version": "v2", "mirror": "https://r.example/m"}
	env, files, problems := a.SandboxSetup(func(k string) string { return vals[k] })
	if env["TOOL_HOME"] != "/opt/tool/v2" || len(problems) != 0 || len(files) != 1 || !strings.Contains(files[0].Text, "https://r.example/m") {
		t.Fatalf("env=%v files=%v problems=%v", env, files, problems)
	}
	vals["mirror"] = ""
	if _, files, _ := a.SandboxSetup(func(k string) string { return vals[k] }); !files[0].Remove {
		t.Fatal("an empty mirror must remove the file")
	}
	vals["mirror"] = `https://x/"><evil`
	if _, files, problems := a.SandboxSetup(func(k string) string { return vals[k] }); len(files) != 0 || len(problems) != 1 {
		t.Fatalf("unsafe value was written: %v %v", files, problems)
	}
	if err := a.CheckWithin(func(k string) string { return vals[k] }); err != nil {
		t.Fatal(err)
	}
	vals["default-version"] = "v3"
	if err := a.CheckWithin(func(k string) string { return vals[k] }); err == nil {
		t.Fatal("a default that is switched off must be refused")
	}
	a.BuildValues = map[string]string{"versions": "v2,!v3"}
	if df := Dockerfile([]Addon{a}); !strings.Contains(df, "UNIRE_VERSIONS='v2,!v3' sh /opt/unire-addons/j/install.sh") {
		t.Fatalf("dockerfile: %s", df)
	}
	tarA, hA, _ := Context([]Addon{a})
	a.BuildValues = map[string]string{"versions": "v3"}
	_, hB, _ := Context([]Addon{a})
	if hA == hB || strings.Contains(string(tarA), "sandbox/settings.xml") {
		t.Fatal("build values must change the hash; sandbox/ must stay out of the image")
	}
}

func TestSandboxRejectsSecretAndBadPath(t *testing.T) {
	for _, bad := range []string{
		`"sandbox":{"env":{"A":"${tok}"}}`,
		`"sandbox":{"files":[{"to":"/etc/x","from":"sandbox/settings.xml"}]}`,
		`"sandbox":{"files":[{"to":"~/../x","from":"sandbox/settings.xml"}]}`,
	} {
		fsys := toolFS()
		fsys["j/addon.json"] = &fstest.MapFile{Data: []byte(`{"settings":[{"key":"tok","label":"T","type":"secret"}],` + bad + `}`)}
		if list, skipped := Load(fsys, "j"); len(list) != 0 || len(skipped) == 0 {
			t.Fatalf("accepted %s", bad)
		}
	}
}

func TestGatewayManifestRules(t *testing.T) {
	good := `{"settings":[{"key":"u","label":"U","type":"url"},{"key":"n","label":"N","type":"text"},{"key":"p","label":"P","type":"secret"}],"gateway":{"url":"u","user":"n","password":"p"}}`
	for body, ok := range map[string]bool{
		good: true,
		`{"settings":[{"key":"u","label":"U","type":"url"}],"gateway":{"url":"u"}}`:                                                      false, // no login settings
		`{"settings":[{"key":"u","label":"U","type":"url"}],"gateway":{"url":"nope","user":"u"}}`:                                        false,
		`{"settings":[{"key":"u","label":"U","type":"url"},{"key":"p","label":"P","type":"text"}],"gateway":{"url":"u","password":"p"}}`: false, // a password must be a secret
	} {
		fsys := toolFS()
		fsys["j/addon.json"] = &fstest.MapFile{Data: []byte(body)}
		delete(fsys, "j/sandbox/settings.xml")
		if list, _ := Load(fsys, "j"); (len(list) == 1) != ok {
			t.Errorf("%s: loaded=%v want %v", body, len(list) == 1, ok)
		}
	}
	fsys := toolFS()
	fsys["j/addon.json"] = &fstest.MapFile{Data: []byte(good[:len(good)-1] + `,"sandbox":{"env":{"R":"${u}"}}}`)}
	delete(fsys, "j/sandbox/settings.xml")
	list, _ := Load(fsys, "j")
	a := list[0]
	vals := map[string]string{"u": "https://r.example/m/"}
	if env, _, _ := a.SandboxSetup(func(k string) string { return vals[k] }); env["R"] != "https://r.example/m/" {
		t.Errorf("no login: %v", env)
	}
	vals["p"] = "x"
	if env, _, _ := a.SandboxSetup(func(k string) string { return vals[k] }); env["R"] != "http://unire-artifacts/j/" {
		t.Errorf("with a login: %v", env)
	}
}

func TestAddonCanProvidePreviewRecipes(t *testing.T) {
	good := toolFS()
	good["j/addon.json"] = &fstest.MapFile{Data: []byte(`{"previews":[{"id":"alpha","name":"Alpha app","hint":"h","command":["alpha-serve","--port","8080"],"port":8080,
	  "ready":{"http_path":"/"},"host_header":"localhost","priority":20,
	  "detect":{"files":["alpha.manifest"],"contains":[{"file":"alpha.manifest","matches":"x+"}],"skip_dirs":["out"]}}]}`)}
	delete(good, "j/sandbox/settings.xml")
	list, problems := Load(good, "x")
	if len(list) != 1 || len(list[0].Previews) != 1 {
		t.Fatalf("not loaded: %v %v", list, problems)
	}
	r := list[0].Previews[0]
	if r.Name != "alpha" || r.Label != "Alpha app" || r.Port != 8080 || r.HostHeader != "localhost" || r.Image != preview.SandboxImage || r.Detect.Files[0] != "alpha.manifest" {
		t.Fatalf("recipe = %+v", r)
	}
	for _, bad := range []string{
		`[{"id":"Bad Id","command":["x"],"port":1,"ready":{"http_path":"/"},"detect":{"files":["a"]}}]`,
		`[{"id":"a","command":[],"port":1,"ready":{"http_path":"/"},"detect":{"files":["a"]}}]`,
		`[{"id":"a","command":["x"],"port":1,"ready":{},"detect":{"files":["a"]}}]`,
		`[{"id":"a","command":["x"],"port":1,"ready":{"http_path":"/"},"detect":{"files":["../a"]}}]`,
		`[{"id":"a","image":"evil/x","command":["x"],"port":1,"ready":{"http_path":"/"},"detect":{"files":["a"]}}]`,
	} {
		fsys := toolFS()
		fsys["j/addon.json"] = &fstest.MapFile{Data: []byte(`{"previews":` + bad + `}`)}
		delete(fsys, "j/sandbox/settings.xml")
		l, _ := Load(fsys, "x")
		// an "image" key is simply not a field: a manifest cannot choose the image
		if len(l) == 1 && l[0].Previews[0].Image != preview.SandboxImage {
			t.Errorf("a manifest chose an image: %+v", l[0].Previews)
		}
		if len(l) != 0 && !strings.Contains(bad, `"image"`) {
			t.Errorf("accepted previews %s", bad)
		}
	}
}

func TestAddonsAddToTheProxyEnvironment(t *testing.T) {
	good := toolFS()
	good["j/addon.json"] = &fstest.MapFile{Data: []byte(`{"proxy":{"env":{"A_URL":"${proxy_url}","A_OPTS":"-Dh=${proxy_host} -Dp=${proxy_port}"}}}`)}
	delete(good, "j/sandbox/settings.xml")
	list, problems := Load(good, "x")
	if len(list) != 1 {
		t.Fatalf("not loaded: %v", problems)
	}
	env := ProxyEnv(list, "http://unire-egress:3128")
	if env["A_URL"] != "http://unire-egress:3128" || env["A_OPTS"] != "-Dh=unire-egress -Dp=3128" {
		t.Fatalf("env = %v", env)
	}
	if ProxyEnv(list, "") != nil {
		t.Error("with no proxy nothing is added")
	}
	bad := toolFS()
	bad["j/addon.json"] = &fstest.MapFile{Data: []byte(`{"proxy":{"env":{"A":"${secret}"}}}`)}
	delete(bad, "j/sandbox/settings.xml")
	if l, _ := Load(bad, "x"); len(l) != 0 {
		t.Error("a proxy value may only use proxy_url, proxy_host and proxy_port")
	}
}
