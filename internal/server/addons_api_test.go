package server

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"github.com/mistergregg/unire/addons"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeDocker stands in for the docker CLI calls of addons_build.go.
type fakeDocker struct {
	mu      sync.Mutex
	baseID  string
	images  map[string]bool
	builds  []string // the Dockerfile of each build
	fail    bool
	release chan struct{} // when set, builds wait for it
}

func useFakeDocker(t *testing.T) *fakeDocker {
	f := &fakeDocker{baseID: "sha256:base1", images: map[string]bool{}}
	oldID, oldHas, oldBuild, oldUntag := dockerImageID, dockerHasImage, dockerBuild, dockerUntagOld
	oldList, oldRm, oldBytes := dockerAddonImages, dockerRemoveImage, dockerImagesBytes
	t.Cleanup(func() {
		dockerImageID, dockerHasImage, dockerBuild, dockerUntagOld = oldID, oldHas, oldBuild, oldUntag
		dockerAddonImages, dockerRemoveImage, dockerImagesBytes = oldList, oldRm, oldBytes
	})
	dockerAddonImages = func(context.Context) ([]addonImage, error) { return nil, nil }
	dockerRemoveImage = func(context.Context, string) error { return nil }
	dockerImagesBytes = func(context.Context) (int64, error) { return 0, nil }
	dockerImageID = func(context.Context, string) (string, error) {
		f.mu.Lock()
		defer f.mu.Unlock()
		return f.baseID, nil
	}
	dockerHasImage = func(_ context.Context, image string) bool {
		f.mu.Lock()
		defer f.mu.Unlock()
		return f.images[image]
	}
	dockerBuild = func(ctx context.Context, tags []string, base string, tarball []byte, log io.Writer) error {
		f.mu.Lock()
		release := f.release
		f.mu.Unlock()
		if release != nil {
			<-release
		}
		tr := tar.NewReader(bytes.NewReader(tarball))
		var dockerfile bytes.Buffer
		for {
			h, err := tr.Next()
			if err != nil {
				break
			}
			if h.Name == "Dockerfile" {
				_, _ = io.Copy(&dockerfile, tr)
			}
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		f.builds = append(f.builds, dockerfile.String())
		if f.fail {
			_, _ = io.WriteString(log, "E: Unable to locate package kicad\n")
			return errors.New("exit status 100")
		}
		for _, t := range tags {
			f.images[t] = true
		}
		return nil
	}
	dockerUntagOld = func(context.Context, string, string) {}
	return f
}

func (f *fakeDocker) buildCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.builds)
}

// build is the Dockerfile of build i ("" if there is none yet). The tests learn
// a build finished over HTTP, which the race detector does not count as an
// ordering, so every read of f takes the lock.
func (f *fakeDocker) build(i int) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	if i >= len(f.builds) {
		return ""
	}
	return f.builds[i]
}

func waitBuild(t *testing.T, e *env, want string) {
	t.Helper()
	for i := 0; i < 200; i++ {
		_, body := e.do("GET", "/api/addons", nil)
		if strings.Contains(body, `"state":"`+want+`"`) {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	_, body := e.do("GET", "/api/addons", nil)
	t.Fatalf("build never reached %s: %s", want, body)
}

func TestAddonsAreBuiltIntoOneImageAndToldToTheAgent(t *testing.T) {
	f := useFakeDocker(t)
	e := newEnv(t)
	e.setup()
	all := withTestSource(t, e)
	base := e.srv.sandbox().Image
	if cfg := e.srv.sessionConfig(); len(cfg.Skills) != 0 {
		t.Fatalf("no add-ons, skills %+v", cfg.Skills)
	} else if _, ok := cfg.Runner.(addonRunner); ok {
		t.Fatal("no add-ons must use the plain runner")
	}

	// Both on: one image with both, built in the background when saved.
	code, body := e.do("PUT", "/api/addons", map[string]any{"enabled": []string{"cad", "3d-print"}})
	if code != 200 || strings.Count(body, `"enabled":true`) != 2 {
		t.Fatalf("enable = %d %s", code, body)
	}
	waitBuild(t, e, "ready")
	if b := f.build(0); f.buildCount() != 1 || !strings.Contains(b, "3d-print/install.sh") || !strings.Contains(b, "cad/install.sh") {
		t.Fatalf("%d builds, first:\n%s", f.buildCount(), b)
	}
	cfg := e.srv.sessionConfig()
	if _, ok := cfg.Runner.(addonRunner); !ok || len(cfg.Skills) != 2 || !strings.Contains(string(cfg.Skills[0].Files["SKILL.md"]), "unire-3d") || !strings.Contains(string(cfg.Skills[1].Files["SKILL.md"]), "kicad-cli") {
		t.Fatalf("runner %T, skills %+v", cfg.Runner, cfg.Skills)
	}
	ctx := context.Background()
	img, err := e.srv.addonBuilds.image(ctx, ctx, &e.srv.bgWG, base, addons.Pick(all, []string{"3d-print", "cad"}), true, nil)
	if err != nil || !strings.HasPrefix(img, addonRepo+":") {
		t.Fatalf("image = %q, %v", img, err)
	}
	if e.srv.sandbox().Image != base {
		t.Errorf("the sandbox setting must not change (sign-in still uses it)")
	}

	// The base image is updated: the previous build is used at once, a new one is made.
	f.mu.Lock()
	f.baseID = "sha256:base2"
	f.release = make(chan struct{})
	f.mu.Unlock()
	img2, err := e.srv.addonBuilds.image(ctx, ctx, &e.srv.bgWG, base, addons.Pick(all, []string{"3d-print", "cad"}), true, nil)
	if err != nil || !strings.HasPrefix(img, img2+"-") { // img is <set>-<build>, img2 must be <set>
		t.Errorf("while rebuilding, the set tag is used: %q (was %q), %v", img2, img, err)
	}
	close(f.release)
	f.mu.Lock()
	f.release = nil
	f.mu.Unlock()
	waitBuild(t, e, "ready")

	// Off again: plain runner, no guide.
	e.do("PUT", "/api/addons", map[string]any{"enabled": []string{}})
	if cfg := e.srv.sessionConfig(); len(cfg.Skills) != 0 {
		t.Errorf("turned off, skills %+v", cfg.Skills)
	}
	if code, _ := e.do("PUT", "/api/addons", map[string]any{"enabled": []string{"rootkit"}}); code != 400 {
		t.Errorf("unknown add-on = %d", code)
	}
}

func TestAFailedAddonBuildIsReportedAndStopsTheChat(t *testing.T) {
	f := useFakeDocker(t)
	f.fail = true
	e := newEnv(t)
	e.setup()
	all := withTestSource(t, e)
	var log bytes.Buffer
	ctx := context.Background()
	_, err := e.srv.addonBuilds.image(ctx, ctx, &e.srv.bgWG, e.srv.sandbox().Image, addons.Pick(all, []string{"cad"}), true, &log)
	if err == nil || !strings.Contains(err.Error(), "failed") || !strings.Contains(log.String(), "several minutes") {
		t.Fatalf("err = %v, log %q", err, log.String())
	}
	e.do("PUT", "/api/addons", map[string]any{"enabled": []string{"cad"}})
	waitBuild(t, e, "failed")
	if _, body := e.do("GET", "/api/addons", nil); !strings.Contains(body, "Unable to locate package") {
		t.Errorf("the build log is shown: %s", body)
	}
	if b := f.build(0); strings.Contains(b, "3d-print") {
		t.Errorf("cad alone must not install 3d-print:\n%s", b)
	}
}

func TestAddonsWithoutTheSandboxImageSayWhy(t *testing.T) {
	useFakeDocker(t)
	dockerImageID = func(context.Context, string) (string, error) { return "", errors.New("no such image") }
	e := newEnv(t)
	e.setup()
	withTestSource(t, e)
	e.do("PUT", "/api/addons", map[string]any{"enabled": []string{"3d-print"}})
	waitBuild(t, e, "failed")
	if _, body := e.do("GET", "/api/addons", nil); !strings.Contains(body, "is not on this host") {
		t.Errorf("status = %s", body)
	}
}

// withTestSource puts an add-on source with a 3d-print and a cad add-on in
// place, as if it had been fetched, and returns the catalog.
func withTestSource(t *testing.T, e *env) []addons.Addon {
	t.Helper()
	src := addonSource{ServerID: "s1", Repo: "greg/addons", SHA: "5555555555555555555555555555555555555555"}
	dir := e.srv.sourceDir(src)
	for name, body := range map[string]string{
		"3d-print/SKILL.md":   "---\nname: 3d-print\ndescription: 3D printing.\n---\nRun unire-3d info on every part.\n",
		"3d-print/install.sh": "apt-get install -y openscad\n",
		"3d-print/addon.json": `{"name": "3D modelling", "summary": "3D tools.", "size": "adds 1 GB", "env": {"UNIRE_HARDWARE_HOME": "/opt/unire-addons/3d-print"}}`,
		"cad/SKILL.md":        "---\nname: cad\ndescription: PCBs.\n---\nUse kicad-cli.\n",
		"cad/install.sh":      "apt-get install -y kicad\n",
		"cad/addon.json":      `{"name": "Electronics", "summary": "KiCad.", "size": "adds 3 GB"}`,
	} {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := e.srv.saveAddonSources([]addonSource{src}); err != nil {
		t.Fatal(err)
	}
	all, _ := e.srv.addonCatalog()
	if len(all) != 2 {
		t.Fatalf("test source: %+v", all)
	}
	return all
}
