package server

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestParseDockerSize(t *testing.T) {
	for in, want := range map[string]int64{"0B": 0, "512kB": 512e3, "1.5GB": 1.5e9, "12.3MB": 12.3e6, "2TB": 2e12} {
		if got, err := parseDockerSize(in); err != nil || got != want {
			t.Errorf("%s = %d, %v", in, got, err)
		}
	}
	if _, err := parseDockerSize("lots"); err == nil {
		t.Error("accepted nonsense")
	}
}

func TestCleanupKeepsTheDownloadInUseAndTheTwoBefore(t *testing.T) {
	e := newEnv(t)
	e.setup()
	cur := addonSource{ServerID: "s1", Repo: "greg/a", SHA: "c0"}
	other := addonSource{ServerID: "s1", Repo: "greg/a-b", SHA: "b0"} // its name starts like greg/a's
	if err := e.srv.saveAddonSources([]addonSource{cur, other}); err != nil {
		t.Fatal(err)
	}
	root := e.srv.addonSourcesDir()
	mk := func(name string, age time.Duration, size int) {
		t.Helper()
		dir := filepath.Join(root, name)
		_ = os.MkdirAll(dir, 0o755)
		_ = os.WriteFile(filepath.Join(dir, "f"), make([]byte, size), 0o644)
		when := time.Now().Add(-age)
		_ = os.Chtimes(dir, when, when)
	}
	ver := func(src addonSource, sha string) string { return e.srv.sourcePrefix(src) + sha }
	mk(ver(cur, "c0"), 10*time.Hour, 10) // in use, though older than some
	mk(ver(cur, "c1"), 1*time.Hour, 100)
	mk(ver(cur, "c2"), 2*time.Hour, 100)
	mk(ver(cur, "c3"), 3*time.Hour, 1000) // older than the two before: goes
	mk(ver(cur, "c4"), 4*time.Hour, 1000) // goes
	mk(ver(other, "b0"), 5*time.Hour, 10)
	mk("s1-greg__gone-x1", time.Hour, 500) // a removed source: goes
	mk(".fetch-old", 2*time.Hour, 7)       // a fetch that never finished: goes
	mk(".fetch-new", time.Minute, 7)       // maybe running now: stays

	useFakeDocker(t)
	dockerAddonImages = func(context.Context) ([]addonImage, error) { return nil, nil }
	code, body := e.do("POST", "/api/addons/cleanup", nil)
	var res cleanupResult
	_ = json.Unmarshal([]byte(body), &res)
	if code != 200 || res.Downloads != 4 || res.DownBytes != 2507 || res.Freed != 2507 || !strings.Contains(res.Message, "4 old downloads") {
		t.Fatalf("%d %s", code, body)
	}
	var left []string
	entries, _ := os.ReadDir(root)
	for _, en := range entries {
		left = append(left, en.Name())
	}
	sort.Strings(left)
	want := []string{".fetch-new", ver(cur, "c0"), ver(cur, "c1"), ver(cur, "c2"), ver(other, "b0")}
	sort.Strings(want)
	if strings.Join(left, ",") != strings.Join(want, ",") {
		t.Errorf("left %v, want %v", left, want)
	}
	if _, body := e.do("POST", "/api/addons/cleanup", nil); !strings.Contains(body, "Nothing to clean up") {
		t.Errorf("second run: %s", body)
	}
}

func TestCleanupKeepsTheImageInUseAndTheTwoBefore(t *testing.T) {
	useFakeDocker(t)
	e := newEnv(t)
	e.setup()
	all := withTestSource(t, e)
	if code, body := e.do("PUT", "/api/addons", map[string]any{"enabled": []string{"3d-print"}}); code != 200 {
		t.Fatalf("%d %s", code, body)
	}
	_ = all
	var mu sync.Mutex
	var removed []string
	diskBytes := int64(9e9)
	day := func(n int) time.Time { return time.Date(2026, 12, n, 0, 0, 0, 0, time.UTC) }
	on := addonsOn(t, e)
	dockerAddonImages = func(context.Context) ([]addonImage, error) {
		return []addonImage{
			{on, day(1)}, {on + "-b1", day(1)}, // in use, though the oldest
			{"aaaaaaaaaaaa", day(5)}, {"aaaaaaaaaaaa-b1", day(5)},
			{"bbbbbbbbbbbb-b1", day(4)},
			{"cccccccccccc", day(3)}, {"cccccccccccc-b1", day(3)}, // goes
			{"dddddddddddd-b1", day(2)}, // in use by a chat: Docker refuses
		}, nil
	}
	dockerRemoveImage = func(_ context.Context, ref string) error {
		mu.Lock()
		defer mu.Unlock()
		if strings.Contains(ref, "dddd") {
			return errors.New("image is being used by running container")
		}
		removed = append(removed, ref)
		diskBytes -= 1e9
		return nil
	}
	dockerImagesBytes = func(context.Context) (int64, error) { mu.Lock(); defer mu.Unlock(); return diskBytes, nil }

	_, body := e.do("POST", "/api/addons/cleanup", nil)
	var res cleanupResult
	_ = json.Unmarshal([]byte(body), &res)
	sort.Strings(removed)
	if strings.Join(removed, ",") != addonRepo+":cccccccccccc,"+addonRepo+":cccccccccccc-b1" {
		t.Errorf("removed %v", removed)
	}
	if res.Images != 1 || res.Skipped != 1 || res.ImgBytes != 2e9 || !strings.Contains(res.Message, "Freed 2.0 GB") || !strings.Contains(res.Message, "in use by a running chat was kept") {
		t.Errorf("%s", body)
	}
}

// addonsOn is the image set of the add-ons that are on.
func addonsOn(t *testing.T, e *env) string {
	t.Helper()
	b := e.srv.addonBuilds.status(e.srv.sandbox().Image, e.srv.enabledAddons())
	if b != nil && b.Tag != "" {
		set, _, _ := strings.Cut(strings.TrimPrefix(b.Tag, addonRepo+":"), "-")
		return set
	}
	t.Fatal("no build for the add-ons that are on")
	return ""
}
