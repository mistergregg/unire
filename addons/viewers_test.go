package addons

import (
	"archive/tar"
	"bytes"
	"io"
	"strings"
	"testing"
	"testing/fstest"
)

func withOffice(viewers string) fstest.MapFS {
	fs := fstest.MapFS{}
	for k, v := range twoAddons {
		fs[k] = v
	}
	fs["office/SKILL.md"] = &fstest.MapFile{Data: []byte("---\nname: office\ndescription: Word and Excel.\n---\nSave often.\n")}
	fs["office/addon.json"] = &fstest.MapFile{Data: []byte(`{"name": "Office", "viewers": ` + viewers + `}`)}
	fs["office/install.sh"] = &fstest.MapFile{Data: []byte("apt-get install -y libreoffice\n")}
	fs["office/viewer/index.html"] = &fstest.MapFile{Data: []byte("<!doctype html>")}
	fs["office/viewer/app.js"] = &fstest.MapFile{Data: []byte("1")}
	fs["office/viewer/notes.md"] = &fstest.MapFile{Data: []byte("not for the agent")}
	return fs
}

func TestAViewerIsLoadedFromAddonJSON(t *testing.T) {
	list, problems := Load(withOffice(`[{"id": "Office", "name": "Office documents", "extensions": ["DOCX", ".xlsx", ".docx"], "entry": "./viewer/index.html"}]`), "greg/addons")
	if len(problems) != 0 {
		t.Fatal(problems)
	}
	var office Addon
	for _, a := range list {
		if a.ID == "office" {
			office = a
		}
	}
	if len(office.Viewers) != 1 {
		t.Fatalf("viewers: %+v", office.Viewers)
	}
	v := office.Viewers[0]
	if v.ID != "office" || v.Name != "Office documents" || strings.Join(v.Extensions, ",") != ".docx,.xlsx" || v.Entry != "viewer/index.html" {
		t.Fatalf("viewer: %+v", v)
	}
	if _, ok := office.Skill["viewer/notes.md"]; ok {
		t.Error("the viewer's files went into the agent's skill")
	}
	a, got, ok := ViewerFor(list, ".XLSX")
	if !ok || a.ID != "office" || got.ID != "office" {
		t.Errorf("ViewerFor = %v %+v %v", a.ID, got, ok)
	}
	if b, err := ViewerFile(office, "viewer/app.js"); err != nil || string(b) != "1" {
		t.Errorf("ViewerFile = %q %v", b, err)
	}
	for _, p := range []string{"install.sh", "viewer/../install.sh", "../office/install.sh", "/viewer/app.js", "viewer", "viewer/missing.js"} {
		if _, err := ViewerFile(office, p); err == nil {
			t.Errorf("ViewerFile(%q) was served", p)
		}
	}
}

func TestBadViewersAreProblems(t *testing.T) {
	for _, v := range []string{
		`[{"extensions": []}]`,
		`[{"extensions": ["*"]}]`,
		`[{"extensions": [".docx"], "entry": "install.sh"}]`,
		`[{"extensions": [".docx"], "entry": "viewer/missing.html"}]`,
		`[{"extensions": [".docx"], "entry": "viewer/../SKILL.md"}]`,
		`[{"id": "a", "extensions": [".docx"]}, {"id": "a", "extensions": [".xlsx"]}]`,
	} {
		list, problems := Load(withOffice(v), "greg/addons")
		if len(problems) != 1 || len(list) != 2 {
			t.Errorf("%s: problems %v, %d add-ons", v, problems, len(list))
		}
	}
}

func TestViewerFilesAreNotInTheImage(t *testing.T) {
	with, _ := Load(withOffice(`[{"extensions": [".docx"]}]`), "greg/addons")
	tarball, hash, err := Context(with)
	if err != nil {
		t.Fatal(err)
	}
	tr := tar.NewReader(bytes.NewReader(tarball))
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if strings.Contains(h.Name, "viewer/") {
			t.Errorf("%s is in the image", h.Name)
		}
	}
	changed := withOffice(`[{"extensions": [".docx"]}]`)
	changed["office/viewer/app.js"] = &fstest.MapFile{Data: []byte("2")}
	again, _ := Load(changed, "greg/addons")
	if _, hash2, _ := Context(again); hash2 != hash {
		t.Error("changing a viewer changed the image")
	}
}

func TestAnAddonCanBeOnlyAViewer(t *testing.T) {
	fs := fstest.MapFS{
		"csv-plus/addon.json":        {Data: []byte(`{"name": "CSV", "viewers": [{"extensions": [".tsv"]}]}`)},
		"csv-plus/viewer/index.html": {Data: []byte("<!doctype html>")},
		"lonely/addon.json":          {Data: []byte(`{"name": "nothing"}`)},
	}
	list, problems := Load(fs, "greg/addons")
	if len(problems) != 0 || len(list) != 1 || list[0].ID != "csv-plus" || !list[0].SkillOnly || len(list[0].Viewers) != 1 {
		t.Fatalf("%+v %v", list, problems)
	}
}

func TestAViewerCanClaimAFileNamePattern(t *testing.T) {
	fsys := fstest.MapFS{
		"r/addon.json":        {Data: []byte(`{"viewers":[{"id":"report","extensions":["unire-report*.json",".xml"],"entry":"viewer/index.html"}]}`)},
		"r/SKILL.md":          {Data: []byte("---\nname: r\ndescription: d\n---\n")},
		"r/viewer/index.html": {Data: []byte("<html></html>")},
	}
	list, problems := Load(fsys, "x")
	if len(list) != 1 || len(problems) != 0 {
		t.Fatalf("not loaded: %v %v", list, problems)
	}
	for name, want := range map[string]bool{"unire-report.json": true, "repo/Unire-Report-api.json": true, "package.json": false, "a/b.xml": true, "report.txt": false} {
		if _, _, ok := ViewerForFile(list, name); ok != want {
			t.Errorf("ViewerForFile(%q) = %v", name, ok)
		}
	}
	bad := fstest.MapFS{
		"r/addon.json":        {Data: []byte(`{"viewers":[{"id":"report","extensions":["*.json"],"entry":"viewer/index.html"}]}`)},
		"r/SKILL.md":          {Data: []byte("---\nname: r\ndescription: d\n---\n")},
		"r/viewer/index.html": {Data: []byte("<html></html>")},
	}
	if list, _ := Load(bad, "x"); len(list) != 0 {
		t.Error("a pattern that claims every .json file was accepted")
	}
}
