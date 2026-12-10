package preview

import (
	"strings"
	"testing"
	"testing/fstest"
)

func files(names ...string) fstest.MapFS {
	m := fstest.MapFS{}
	for _, n := range names {
		m[n] = &fstest.MapFile{Data: []byte("x")}
	}
	return m
}

func TestDetectARecipeAtTheRoot(t *testing.T) {
	got := Detect(files("alpha.manifest", "lib/main.dart"), testCat)
	if len(got) != 1 || got[0].Recipe.Name != "alpha" || got[0].Dir != "." {
		t.Fatalf("got %+v", got)
	}
}

func TestDetectStaticAtRoot(t *testing.T) {
	got := Detect(files("index.html", "style.css"), testCat)
	if len(got) != 1 || got[0].Recipe.Name != "plain" {
		t.Fatalf("got %+v", got)
	}
}

func TestAHigherPriorityRecipeBeatsAnotherInTheSameDir(t *testing.T) {
	// A project often has a web/index.html too, but at the root the higher priority recipe wins.
	got := Detect(files("alpha.manifest", "index.html"), testCat)
	if len(got) != 1 || got[0].Recipe.Name != "alpha" {
		t.Fatalf("got %+v", got)
	}
}

func TestDetectMonorepoOneLevelDown(t *testing.T) {
	got := Detect(files("app/alpha.manifest", "site/index.html", "api/main.go", "skipme/x/index.html", ".git/index.html"), testCat)
	if len(got) != 2 || got[0].Name != "app" || got[1].Name != "site" {
		t.Fatalf("got %+v", got)
	}
	if got[0].Dir != "app" || got[0].Recipe.Name != "alpha" || got[1].Recipe.Name != "plain" {
		t.Fatalf("got %+v", got)
	}
}

func TestRootWinsOverSubdirs(t *testing.T) {
	got := Detect(files("alpha.manifest", "docs/index.html"), testCat)
	if len(got) != 1 || got[0].Dir != "." {
		t.Fatalf("got %+v", got)
	}
}

func TestDetectNothing(t *testing.T) {
	if got := Detect(files("main.go", "README.md"), testCat); len(got) != 0 {
		t.Fatalf("got %+v", got)
	}
}

func TestLoadPrefersConfig(t *testing.T) {
	repo := files("alpha.manifest")
	repo[ConfigFile] = &fstest.MapFile{Data: []byte(`{"previews":[{"name":"site","recipe":"plain","dir":"web"}]}`)}
	got, err := Load(repo, testCat)
	if err != nil || len(got) != 1 || got[0].Name != "site" || got[0].Dir != "web" {
		t.Fatalf("got %+v, %v", got, err)
	}
}

func TestLoadReportsBadConfig(t *testing.T) {
	repo := fstest.MapFS{ConfigFile: &fstest.MapFile{Data: []byte(`{nope`)}}
	if _, err := Load(repo, testCat); err == nil {
		t.Fatal("a broken config must be an error, not silently ignored")
	}
}

func TestConfigOverridesRecipeDefaults(t *testing.T) {
	got, err := ParseConfig([]byte(`{"previews":[{"recipe":"alpha","port":9000,"command":["alpha","run"],"ready_when":{"log_contains":"is being served"}}]}`), testCat)
	if err != nil {
		t.Fatal(err)
	}
	p := got[0]
	if p.Name != "alpha" || p.Port != 9000 || len(p.Command) != 2 || p.Ready.LogContains == "" || p.Ready.HTTPPath != "" {
		t.Fatalf("got %+v", p)
	}
	if p.Image != testCat["alpha"].Image {
		t.Fatal("the image must stay the recipe's")
	}
}

func TestConfigOverrideDoesNotChangeCatalog(t *testing.T) {
	before := append([]string(nil), testCat["alpha"].Command...)
	got, err := ParseConfig([]byte(`{"previews":[{"recipe":"alpha","command":["x"]}]}`), testCat)
	if err != nil {
		t.Fatal(err)
	}
	got[0].Command[0] = "changed"
	if strings.Join(testCat["alpha"].Command, " ") != strings.Join(before, " ") {
		t.Fatal("editing a preview changed the shared catalog")
	}
}

func TestPreviewsDoNotShareTheCatalogCommand(t *testing.T) {
	want := strings.Join(testCat["alpha"].Command, " ")
	for _, got := range [][]Preview{
		Detect(files("alpha.manifest"), testCat),
		mustParse(t, `{"previews":[{"recipe":"alpha"}]}`),
	} {
		got[0].Command[0] = "changed"
		if strings.Join(testCat["alpha"].Command, " ") != want {
			t.Fatal("editing a preview changed the shared catalog")
		}
	}
}

func mustParse(t *testing.T, cfg string) []Preview {
	t.Helper()
	got, err := ParseConfig([]byte(cfg), testCat)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func TestConfigCannotChooseAnImage(t *testing.T) {
	_, err := ParseConfig([]byte(`{"previews":[{"recipe":"plain","image":"evil/miner"}]}`), testCat)
	if err == nil || !strings.Contains(err.Error(), "cannot choose a container image") {
		t.Fatalf("got %v", err)
	}
}

func TestConfigRejects(t *testing.T) {
	cases := map[string]string{
		"unknown recipe":  `{"previews":[{"recipe":"cobol"}]}`,
		"unknown field":   `{"previews":[{"recipe":"plain","privileged":true}]}`,
		"no previews":     `{"previews":[]}`,
		"absolute dir":    `{"previews":[{"recipe":"plain","dir":"/etc"}]}`,
		"escaping dir":    `{"previews":[{"recipe":"plain","dir":"../x"}]}`,
		"sneaky dir":      `{"previews":[{"recipe":"plain","dir":"a/../../x"}]}`,
		"backslash dir":   `{"previews":[{"recipe":"plain","dir":"..\\x"}]}`,
		"bad port":        `{"previews":[{"recipe":"plain","port":70000}]}`,
		"two ready modes": `{"previews":[{"recipe":"plain","ready_when":{"http_path":"/","log_contains":"x"}}]}`,
		"no ready mode":   `{"previews":[{"recipe":"plain","ready_when":{}}]}`,
		"duplicate name":  `{"previews":[{"recipe":"plain"},{"recipe":"plain"}]}`,
	}
	for name, cfg := range cases {
		if _, err := ParseConfig([]byte(cfg), testCat); err == nil {
			t.Errorf("%s: expected an error", name)
		}
	}
}

func TestConfigCleansDir(t *testing.T) {
	got, err := ParseConfig([]byte(`{"previews":[{"recipe":"plain","dir":"web/./site/"}]}`), testCat)
	if err != nil || got[0].Dir != "web/site" {
		t.Fatalf("got %+v, %v", got, err)
	}
}

func TestCatalogRecipesAreValid(t *testing.T) {
	for name, r := range testCat {
		if r.Name != name || r.Image == "" || len(r.Command) == 0 || r.Port == 0 {
			t.Errorf("%s: incomplete recipe %+v", name, r)
		}
		if err := r.Ready.validate(); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func withBeta(pkg string, names ...string) fstest.MapFS {
	m := files(names...)
	m["beta.json"] = &fstest.MapFile{Data: []byte(pkg)}
	return m
}

func TestAContainsRuleMustMatchEveryPattern(t *testing.T) {
	good := `{"run": "x", "toolkit": {"a": 1}}`
	got := Detect(withBeta(good, "index.html"), testCat)
	if len(got) != 1 || got[0].Recipe.Name != "beta" || got[0].Image != SandboxImage || got[0].HostHeader != "localhost" || got[0].Hint == "" {
		t.Fatalf("got %+v", got)
	}
	for name, pkg := range map[string]string{
		"one pattern missing":  `{"run": "x"}`,
		"the other missing":    `{"toolkit": 1}`,
		"neither":              `{}`,
		"not what the pattern": `{"runner": "x", "toolkit": 1}`,
	} {
		got := Detect(withBeta(pkg, "index.html"), testCat)
		if len(got) != 1 || got[0].Recipe.Name != "plain" {
			t.Errorf("%s: got %+v, want the plain recipe", name, got)
		}
	}
	if got := Detect(withBeta(`{"run": 1}`), testCat); len(got) != 0 {
		t.Errorf("a file that matches nothing is not previewable: %+v", got)
	}
}

func TestHigherPriorityWinsInOneFolderAndRulesWorkOneLevelDown(t *testing.T) {
	both := withBeta(`{"run":1,"toolkit":1}`, "alpha.manifest", "index.html")
	if got := Detect(both, testCat); len(got) != 1 || got[0].Recipe.Name != "alpha" {
		t.Fatalf("priority: got %+v", got)
	}
	repo := fstest.MapFS{"web/beta.json": {Data: []byte(`{"run":1,"toolkit":1}`)}, "api/main.go": {Data: []byte("x")}, "skipme/beta.json": {Data: []byte(`{"run":1,"toolkit":1}`)}}
	got := Detect(repo, testCat)
	if len(got) != 1 || got[0].Name != "web" || got[0].Recipe.Name != "beta" || got[0].Dir != "web" {
		t.Fatalf("got %+v", got)
	}
}

func TestConfigCanChooseARecipeButNotItsImageOrHostHeader(t *testing.T) {
	ps, err := ParseConfig([]byte(`{"previews":[{"name":"ui","recipe":"beta","dir":"web","command":["x","start"]}]}`), testCat)
	if err != nil || len(ps) != 1 || ps[0].Image != SandboxImage || ps[0].HostHeader != "localhost" || ps[0].Command[1] != "start" {
		t.Fatalf("got %+v %v", ps, err)
	}
	if _, err := ParseConfig([]byte(`{"previews":[{"name":"ui","recipe":"beta","host_header":"evil"}]}`), testCat); err == nil {
		t.Fatal("a config must not set the host header")
	}
}

func TestAConfigSaysWhenNoAddonProvidesTheRecipe(t *testing.T) {
	_, err := ParseConfig([]byte(`{"previews":[{"recipe":"alpha"}]}`), NewCatalog())
	if err == nil || !strings.Contains(err.Error(), "no add-on") {
		t.Fatalf("err = %v", err)
	}
	_, err = ParseConfig([]byte(`{"previews":[{"recipe":"nope"}]}`), testCat)
	if err == nil || !strings.Contains(err.Error(), "alpha, beta, plain") {
		t.Fatalf("err = %v, want the recipes that exist", err)
	}
}

func TestCleanRecipes(t *testing.T) {
	ok := Recipe{Name: "app", Command: []string{"run"}, Port: 80, Ready: Ready{HTTPPath: "/"}, Detect: DetectRules{Files: []string{"app.cfg"}}}
	got, err := CleanRecipes([]Recipe{ok})
	if err != nil || len(got) != 1 || got[0].Image != SandboxImage {
		t.Fatalf("got %+v %v", got, err)
	}
	with := func(f func(*Recipe)) []Recipe { r := ok; r.Command = []string{"run"}; f(&r); return []Recipe{r} }
	for name, list := range map[string][]Recipe{
		"bad id":          with(func(r *Recipe) { r.Name = "Bad Id" }),
		"no command":      with(func(r *Recipe) { r.Command = nil }),
		"empty part":      with(func(r *Recipe) { r.Command = []string{""} }),
		"bad port":        with(func(r *Recipe) { r.Port = 0 }),
		"no ready":        with(func(r *Recipe) { r.Ready = Ready{} }),
		"two ready":       with(func(r *Recipe) { r.Ready = Ready{HTTPPath: "/", LogContains: "x"} }),
		"no detect files": with(func(r *Recipe) { r.Detect.Files = nil }),
		"path in file":    with(func(r *Recipe) { r.Detect.Files = []string{"../x"} }),
		"shell in file":   with(func(r *Recipe) { r.Detect.Files = []string{"a'; rm -rf /"} }),
		"bad pattern":     with(func(r *Recipe) { r.Detect.Contains = []Contain{{File: "a", Matches: "("}} }),
		"bad host":        with(func(r *Recipe) { r.HostHeader = "a b" }),
		"bad priority":    with(func(r *Recipe) { r.Priority = 500 }),
		"twice":           {ok, ok},
	} {
		if _, err := CleanRecipes(list); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestTheListingScriptAsksForTheFilesTheRecipesNeed(t *testing.T) {
	script := listScript(testCat)
	for _, want := range []string{"-name 'alpha.manifest'", "-name 'beta.json'", "-name 'index.html'", "-name '" + ConfigFile + "'"} {
		if !strings.Contains(script, want) {
			t.Errorf("the script lacks %s:\n%s", want, script)
		}
	}
	if !strings.Contains(script, "head -c 262144") || strings.Contains(listScript(NewCatalog()), "alpha") {
		t.Error("the script must show the text of files that contains rules read, and only for the recipes there are")
	}
}
