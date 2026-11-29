package addons

import (
	"archive/tar"
	"bytes"
	"io"
	"strings"
	"testing"
	"testing/fstest"
)

func TestCleanKeepsKnownIdsOnceInOrder(t *testing.T) {
	if got := strings.Join(Clean([]string{"cad", " 3d-print", "x", "cad"}), ","); got != "3d-print,cad" {
		t.Errorf("Clean = %q", got)
	}
}

func TestBuiltInAddonsHaveSkillsAndTools(t *testing.T) {
	if len(All) != 2 || All[0].ID != "3d-print" || All[1].ID != "cad" {
		t.Fatalf("built-in add-ons: %+v", All)
	}
	for _, a := range All {
		if a.SkillOnly || a.Install == "" || a.Source != BuiltIn || a.Name == "" || a.Summary == "" || a.Size == "" {
			t.Errorf("%s: %+v", a.ID, a)
		}
		skill := string(a.Skill["SKILL.md"])
		if name, desc := frontMatter(skill); name != a.ID || len(desc) < 40 {
			t.Errorf("%s: SKILL.md front matter name %q description %q", a.ID, name, desc)
		}
		for p := range a.Skill {
			if !strings.HasSuffix(p, ".md") {
				t.Errorf("%s: an add-on with tools keeps only markdown in its skill, not %s", a.ID, p)
			}
		}
	}
	if !strings.Contains(string(Print3D.Skill["SKILL.md"]), "unire-3d info") || !strings.Contains(string(CAD.Skill["SKILL.md"]), "kicad-cli") {
		t.Errorf("skills lost their guides")
	}
	if Print3D.Env["UNIRE_HARDWARE_HOME"] != "/opt/unire-addons/3d-print" {
		t.Errorf("env from addon.json: %v", Print3D.Env)
	}
}

func TestLoadFindsAddonsAnywhereInASource(t *testing.T) {
	fsys := fstest.MapFS{
		"README.md": {Data: []byte("# not an add-on")},
		".github/skills/Java_SpringBoot/SKILL.md":                   {Data: []byte("---\nname: java-springboot\ndescription: \"Spring Boot: REST, JPA\"\n---\nBody\n")},
		".github/skills/Java_SpringBoot/references/jpa.md":          {Data: []byte("refs")},
		".github/skills/Java_SpringBoot/references/nested/SKILL.md": {Data: []byte("---\nname: inner\n---\n")},
		"tools/laser/install.sh":                                    {Data: []byte("apt-get install -y lasertool\n")},
		"tools/laser/addon.json":                                    {Data: []byte(`{"name": "Laser cutting", "summary": "Laser tools.", "size": "adds 10 MB", "env": {"A": "b"}}`)},
		"tools/laser/SKILL.md":                                      {Data: []byte("---\nname: laser\ndescription: Use for laser cutting.\n---\n")},
		"tools/laser/bin/cut":                                       {Data: []byte("#!/bin/sh\n")},
		"broken/addon.json":                                         {Data: []byte("{")},
		"broken/install.sh":                                         {Data: []byte("true")},
		"node_modules/x/SKILL.md":                                   {Data: []byte("---\nname: x\n---\n")},
	}
	list, problems := Load(fsys, "owner/repo")
	if len(list) != 2 || len(problems) != 1 || !strings.Contains(problems[0], "broken") {
		t.Fatalf("list %+v problems %v", list, problems)
	}
	byID := map[string]Addon{}
	for _, a := range list {
		byID[a.ID] = a
	}
	sk := byID["java-springboot"]
	if !sk.SkillOnly || sk.Install != "" || sk.Name != "Java springboot" || sk.Summary != "Spring Boot: REST, JPA" || sk.Source != "owner/repo" || sk.Size != "" {
		t.Errorf("skill-only add-on: %+v", sk)
	}
	if len(sk.Skill) != 3 || string(sk.Skill["references/jpa.md"]) != "refs" {
		t.Errorf("a skill-only add-on keeps all its files: %v", keys(sk.Skill))
	}
	l := byID["laser"]
	if l.SkillOnly || l.Name != "Laser cutting" || l.Size != "adds 10 MB" || l.Env["A"] != "b" || !strings.Contains(l.Install, "lasertool") {
		t.Errorf("tools add-on: %+v", l)
	}
	if len(l.Skill) != 1 || l.Skill["SKILL.md"] == nil {
		t.Errorf("an add-on with tools keeps only markdown in its skill: %v", keys(l.Skill))
	}
	d := DockerfileFor(list)
	if strings.Contains(d, "java-springboot") || !strings.Contains(d, "RUN sh /opt/unire-addons/laser/install.sh") || !strings.Contains(d, `ENV A="b"`) {
		t.Errorf("only add-ons with tools go in the image:\n%s", d)
	}
	tarball, _, err := ContextFor(list)
	if err != nil {
		t.Fatal(err)
	}
	names := tarNames(t, tarball)
	if _, ok := names["laser/bin/cut"]; !ok || names["laser/bin/cut"] != 0o755 {
		t.Errorf("context: %v", names)
	}
	if _, ok := names["laser/SKILL.md"]; ok {
		t.Errorf("the skill is not part of the image: %v", names)
	}
}

func TestLoadTakesARepoThatIsOneSkill(t *testing.T) {
	list, problems := Load(fstest.MapFS{"SKILL.md": {Data: []byte("---\nname: x\ndescription: d\n---\n")}}, "owner/My.Skill")
	if len(problems) != 0 || len(list) != 1 || list[0].ID != "my-skill" {
		t.Errorf("%+v %v", list, problems)
	}
}

func keys(m map[string][]byte) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	return out
}

func tarNames(t *testing.T, tarball []byte) map[string]int64 {
	t.Helper()
	names := map[string]int64{}
	tr := tar.NewReader(bytes.NewReader(tarball))
	for {
		h, err := tr.Next()
		if err == io.EOF {
			return names
		}
		if err != nil {
			t.Fatal(err)
		}
		names[h.Name] = h.Mode
	}
}

func TestDockerfileInstallsEachAddonOnTheBase(t *testing.T) {
	d := Dockerfile([]string{"cad", "3d-print"})
	i3, ic := strings.Index(d, "RUN sh /opt/unire-addons/3d-print/install.sh"), strings.Index(d, "RUN sh /opt/unire-addons/cad/install.sh")
	if !strings.Contains(d, "FROM ${BASE}") || i3 < 0 || ic < i3 || !strings.HasSuffix(strings.TrimSpace(d), `LABEL unire.addons="3d-print,cad"`) {
		t.Errorf("Dockerfile:\n%s", d)
	}
	if !strings.Contains(d, `ENV UNIRE_HARDWARE_HOME="/opt/unire-addons/3d-print"`) || !strings.Contains(d, "USER node") {
		t.Errorf("env or user missing:\n%s", d)
	}
	if strings.Contains(Dockerfile([]string{"cad"}), "3d-print") {
		t.Errorf("cad alone must not install 3d-print")
	}
}

func TestContextCarriesEachAddonsFilesAndHashesThem(t *testing.T) {
	tarball, hash, err := Context([]string{"3d-print", "cad"})
	if err != nil {
		t.Fatal(err)
	}
	names := map[string]int64{}
	tr := tar.NewReader(bytes.NewReader(tarball))
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		names[h.Name] = h.Mode
	}
	for _, want := range []string{"Dockerfile", "3d-print/install.sh", "3d-print/mesh_tools.py", "3d-print/profiles/NOTICE.md", "cad/install.sh"} {
		if _, ok := names[want]; !ok {
			t.Errorf("context lacks %s", want)
		}
	}
	if names["3d-print/bin/unire-3d"] != 0o755 || names["cad/bin/unire-kicad-check"] != 0o755 {
		t.Errorf("commands must be executable: %o %o", names["3d-print/bin/unire-3d"], names["cad/bin/unire-kicad-check"])
	}
	_, h1, _ := Context([]string{"3d-print"})
	_, h2, _ := Context([]string{"3d-print"})
	if h1 != h2 || h1 == hash {
		t.Errorf("hash must be stable per set and differ between sets: %s %s %s", h1, h2, hash)
	}
}
