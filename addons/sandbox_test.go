package addons

import (
	"strings"
	"testing"
	"testing/fstest"
)

func javaFS() fstest.MapFS {
	return fstest.MapFS{
		"j/SKILL.md":   {Data: []byte("---\nname: j\ndescription: d\n---\nx")},
		"j/install.sh": {Data: []byte("echo")},
		"j/addon.json": {Data: []byte(`{"settings":[
 {"key":"jdks","label":"JDKs","type":"order","options":["jdk17","jdk21"],"default":"jdk17,jdk21","build":true},
 {"key":"default-jdk","label":"Default JDK","type":"select","options":["jdk17","jdk21"],"default":"jdk21","within":"jdks"},
 {"key":"mirror","label":"Mirror","type":"url"},
 {"key":"tok","label":"Token","type":"secret"}],
 "sandbox":{"env":{"JAVA_HOME":"/opt/jdk/${default-jdk}"},
  "files":[{"to":"~/.m2/settings.xml","from":"sandbox/settings.xml","if":"mirror"}]}}`)},
		"j/sandbox/settings.xml": {Data: []byte("<!-- unire-managed --><url>${mirror}</url>")},
	}
}

func TestSandboxSetupAndBuild(t *testing.T) {
	list, _ := Load(javaFS(), "j")
	if len(list) != 1 {
		t.Fatalf("not loaded: %v", list)
	}
	a := list[0]
	vals := map[string]string{"jdks": "jdk17,!jdk21", "default-jdk": "jdk17", "mirror": "https://r.example/m"}
	env, files, problems := a.SandboxSetup(func(k string) string { return vals[k] })
	if env["JAVA_HOME"] != "/opt/jdk/jdk17" || len(problems) != 0 || len(files) != 1 || !strings.Contains(files[0].Text, "https://r.example/m") {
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
	vals["default-jdk"] = "jdk21"
	if err := a.CheckWithin(func(k string) string { return vals[k] }); err == nil {
		t.Fatal("a default that is switched off must be refused")
	}
	a.BuildValues = map[string]string{"jdks": "jdk17,!jdk21"}
	if df := Dockerfile([]Addon{a}); !strings.Contains(df, "UNIRE_JDKS='jdk17,!jdk21' sh /opt/unire-addons/j/install.sh") {
		t.Fatalf("dockerfile: %s", df)
	}
	tarA, hA, _ := Context([]Addon{a})
	a.BuildValues = map[string]string{"jdks": "jdk21"}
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
		fsys := javaFS()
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
		fsys := javaFS()
		fsys["j/addon.json"] = &fstest.MapFile{Data: []byte(body)}
		delete(fsys, "j/sandbox/settings.xml")
		if list, _ := Load(fsys, "j"); (len(list) == 1) != ok {
			t.Errorf("%s: loaded=%v want %v", body, len(list) == 1, ok)
		}
	}
	fsys := javaFS()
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

func TestAddonCanSayItsImageRunsAPreviewRecipe(t *testing.T) {
	good := javaFS()
	good["j/addon.json"] = &fstest.MapFile{Data: []byte(`{"previews":["flutter","flutter","static"]}`)}
	delete(good, "j/sandbox/settings.xml")
	list, _ := Load(good, "x")
	if len(list) != 1 || strings.Join(list[0].Previews, ",") != "flutter,static" {
		t.Fatalf("previews = %+v", list)
	}
	for _, bad := range []string{`["Flutter"]`, `["a b"]`, `["a","b","c","d","e"]`, `[""]`} {
		fsys := javaFS()
		fsys["j/addon.json"] = &fstest.MapFile{Data: []byte(`{"previews":` + bad + `}`)}
		delete(fsys, "j/sandbox/settings.xml")
		if l, _ := Load(fsys, "x"); len(l) != 0 {
			t.Errorf("accepted previews %s", bad)
		}
	}
}
