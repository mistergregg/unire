package workflow

import (
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mistergregg/unire/internal/runner"
	"github.com/mistergregg/unire/internal/session"
)

// dirSandbox runs commands on the host, with /workspace standing for a folder.
type dirSandbox struct{ root string }

func (d dirSandbox) Exec(ctx context.Context, o runner.ExecOpts) error {
	args := make([]string, len(o.Argv))
	for i, a := range o.Argv {
		if a == workspace || strings.HasPrefix(a, workspace+"/") {
			a = d.root + strings.TrimPrefix(a, workspace)
		}
		args[i] = a
	}
	cmd := exec.CommandContext(ctx, args[0], args[1:]...)
	if o.Dir != "" {
		dir := o.Dir
		if dir == workspace || strings.HasPrefix(dir, workspace+"/") {
			dir = d.root + strings.TrimPrefix(dir, workspace)
		}
		cmd.Dir = dir
	}
	cmd.Stdout, cmd.Stderr = o.Stdout, o.Stderr
	return cmd.Run()
}

func (dirSandbox) Stop(context.Context) error { return nil }

type liveSeen struct {
	mu    sync.Mutex
	files []LiveFile
}

func (l *liveSeen) add(f LiveFile) { l.mu.Lock(); l.files = append(l.files, f); l.mu.Unlock() }
func (l *liveSeen) paths() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	var out []string
	for _, f := range l.files {
		out = append(out, f.Path+"="+string(f.Data))
	}
	return out
}

func writeAt(t *testing.T, p, data string, when time.Time) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(data), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(p, when, when); err != nil {
		t.Fatal(err)
	}
}

func startWatch(t *testing.T, root string, seen *liveSeen) (stop func()) {
	t.Helper()
	return startWatchEvery(t, root, seen, 30*time.Millisecond)
}

func startWatchEvery(t *testing.T, root string, seen *liveSeen, poll time.Duration) (stop func()) {
	t.Helper()
	w := &worker{sb: dirSandbox{root}, opt: Options{LiveExts: []string{".docx", "XLSX"}, OnLiveFile: seen.add, LivePoll: poll}}
	ctx, cancel := context.WithCancel(context.Background())
	done, finish := context.WithCancel(ctx)
	ended := make(chan struct{})
	go func() { defer close(ended); w.watchLiveFiles(ctx, done) }()
	time.Sleep(60 * time.Millisecond) // the first look: what is already there
	return func() { finish(); <-ended; cancel() }
}

func TestLiveFilesShowSavedDocumentsOnce(t *testing.T) {
	if _, err := exec.LookPath("find"); err != nil {
		t.Skip("no find")
	}
	root := t.TempDir()
	base := time.Now().Add(-time.Hour)
	writeAt(t, filepath.Join(root, "repo", "old.docx"), "old", base)
	writeAt(t, filepath.Join(root, "repo", "notes.txt"), "x", base)
	var seen liveSeen
	stop := startWatch(t, root, &seen)

	writeAt(t, filepath.Join(root, "repo", "report.docx"), "v1", base.Add(time.Minute))
	writeAt(t, filepath.Join(root, "repo", "Budget.XLSX"), "b1", base.Add(time.Minute))
	writeAt(t, filepath.Join(root, "repo", ".git", "x.docx"), "hidden", base.Add(time.Minute))
	writeAt(t, filepath.Join(root, "repo", "node_modules", "y.docx"), "dep", base.Add(time.Minute))
	writeAt(t, filepath.Join(root, "repo", "~$report.docx"), "lock", base.Add(time.Minute))
	writeAt(t, filepath.Join(root, "repo", "other.txt"), "no", base.Add(time.Minute))
	time.Sleep(200 * time.Millisecond)
	writeAt(t, filepath.Join(root, "repo", "report.docx"), "v2", base.Add(2*time.Minute))
	time.Sleep(200 * time.Millisecond)
	stop()

	got := strings.Join(seen.paths(), " ")
	want := map[string]bool{"repo/report.docx=v1": true, "repo/report.docx=v2": true, "repo/Budget.XLSX=b1": true}
	if len(seen.paths()) != len(want) {
		t.Fatalf("shown %q, want exactly %v", got, want)
	}
	for _, p := range seen.paths() {
		if !want[p] {
			t.Fatalf("shown %q, want %v", got, want)
		}
	}
}

func TestLiveFilesWaitUntilAFileStopsChanging(t *testing.T) {
	root := t.TempDir()
	base := time.Now().Add(-time.Hour)
	var seen liveSeen
	// The writer is far faster than the watcher looks, so that a slow or loaded machine (the
	// race detector, a busy CI runner) pausing the writer for a moment cannot let two looks in a
	// row see the same file, which would count as saved.
	stop := startWatchEvery(t, root, &seen, 200*time.Millisecond)
	p := filepath.Join(root, "doc.docx")
	for i := 0; i < 50; i++ { // saved between every two looks: never stable
		writeAt(t, p, strings.Repeat("x", i+1), base.Add(time.Duration(i)*time.Second))
		time.Sleep(10 * time.Millisecond)
	}
	if n := len(seen.paths()); n > 1 {
		t.Fatalf("a file being written was shown %d times: %v", n, seen.paths())
	}
	writeAt(t, p, "final", base.Add(time.Hour))
	stop() // the agent finished right after saving: the last look shows it
	got := seen.paths()
	if len(got) == 0 || got[len(got)-1] != "doc.docx=final" {
		t.Fatalf("shown %v, want the last version doc.docx=final at the end", got)
	}
}

func TestLiveFilesNeedExtensionsAndAHandler(t *testing.T) {
	w := &worker{sb: dirSandbox{t.TempDir()}, opt: Options{LiveExts: []string{".docx"}}}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	w.watchLiveFiles(ctx, ctx) // no handler: returns at once
	if got := cleanExts([]string{"DOCX", ".xlsx", ".docx", "*.x", "a/b", ".", ""}); strings.Join(got, ",") != ".docx,.xlsx" {
		t.Fatalf("cleanExts = %v", got)
	}
}

func TestLiveFilesCanWatchAFileNamePattern(t *testing.T) {
	got := cleanExts([]string{".docx", "Unire-Report*.json", "*.json", "a?b.txt", "x/y*.z"})
	if strings.Join(got, ",") != ".docx,unire-report*.json,a?b.txt" {
		t.Fatalf("cleanExts = %v", got)
	}
	argv := strings.Join(liveFind(got), " ")
	if !strings.Contains(argv, "-iname *.docx") || !strings.Contains(argv, "-iname unire-report*.json") {
		t.Errorf("find = %s", argv)
	}
}

func TestLiveFilesShowOnlyTheFileNamedByAPattern(t *testing.T) {
	if _, err := exec.LookPath("find"); err != nil {
		t.Skip("no find")
	}
	root := t.TempDir()
	var seen liveSeen
	w := &worker{sb: dirSandbox{root}, opt: Options{LiveExts: []string{"unire-report*.json"}, OnLiveFile: seen.add, LivePoll: 30 * time.Millisecond}}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done, finish := context.WithCancel(ctx)
	ended := make(chan struct{})
	go func() { defer close(ended); w.watchLiveFiles(ctx, done) }()
	time.Sleep(60 * time.Millisecond)
	old := time.Now().Add(-time.Minute)
	writeAt(t, filepath.Join(root, "unire-report.json"), `{"unireReport":1}`, old)
	writeAt(t, filepath.Join(root, "repo", "package.json"), `{"name":"x"}`, old)
	writeAt(t, filepath.Join(root, "repo", "data.json"), `{}`, old)
	time.Sleep(400 * time.Millisecond)
	finish()
	<-ended
	got := strings.Join(seen.paths(), "|")
	if got != `unire-report.json={"unireReport":1}` {
		t.Fatalf("shown = %q (only the report may be shown, not other .json files)", got)
	}
}

func runGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=Test", "GIT_AUTHOR_EMAIL=test@example.com",
		"GIT_COMMITTER_NAME=Test", "GIT_COMMITTER_EMAIL=test@example.com",
	)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func TestLiveFilesIgnoreFilesInARepoAddedMidTurn(t *testing.T) {
	if _, err := exec.LookPath("find"); err != nil {
		t.Skip("no find")
	}
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}

	// Build a remote bare repo containing files that match LiveExts.
	src := t.TempDir()
	base := time.Now().Add(-time.Hour)
	writeAt(t, filepath.Join(src, "logo.png"), "pngdata", base)
	writeAt(t, filepath.Join(src, "docs", "guide.docx"), "orig", base)
	writeAt(t, filepath.Join(src, "nested", "chart.png"), "chartdata", base)
	runGit(t, src, "init", "-b", "main")
	runGit(t, src, "add", ".")
	runGit(t, src, "commit", "-m", "initial")

	remote := filepath.Join(t.TempDir(), "backend.git")
	runGit(t, src, "clone", "--bare", src, remote)

	root := t.TempDir()
	writeAt(t, filepath.Join(root, "frontend", "old.docx"), "old", base)

	var seen liveSeen
	w := &worker{
		spec: session.Spec{ID: "s1", Task: "inspect"},
		sb:   dirSandbox{root},
		opt: Options{
			LiveExts:   []string{".docx", ".png"},
			OnLiveFile: seen.add,
			LivePoll:   20 * time.Millisecond,
			Err:        io.Discard,
			AddRepo: func(context.Context, string) (*AddedRepo, string) {
				return &AddedRepo{Dir: "backend", URL: remote, Base: "main"}, ""
			},
		},
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done, finish := context.WithCancel(ctx)
	ended := make(chan struct{})
	go func() { defer close(ended); w.watchLiveFiles(ctx, done) }()
	time.Sleep(60 * time.Millisecond)

	if msg := w.addRepo(ctx, "backend"); !strings.Contains(msg, "Cloned into /workspace/backend") {
		t.Fatalf("addRepo = %q", msg)
	}
	time.Sleep(120 * time.Millisecond)
	if got := seen.paths(); len(got) != 0 {
		t.Fatalf("cloned repo files were shown as live files: %v", got)
	}

	// Files created or edited after the clone must still be shown.
	writeAt(t, filepath.Join(root, "backend", "created.docx"), "new", base.Add(time.Minute))
	writeAt(t, filepath.Join(root, "backend", "docs", "guide.docx"), "edited", base.Add(time.Minute))
	time.Sleep(120 * time.Millisecond)
	finish()
	<-ended

	got := map[string]bool{}
	for _, p := range seen.paths() {
		got[p] = true
	}
	want := map[string]bool{
		"backend/created.docx=new":       true,
		"backend/docs/guide.docx=edited": true,
	}
	if len(got) != len(want) {
		t.Fatalf("shown = %v, want %v", seen.paths(), want)
	}
	for k := range want {
		if !got[k] {
			t.Fatalf("shown = %v, missing %q", seen.paths(), k)
		}
	}
}

func TestLiveFilesIgnoreTransientFilesDuringCloneAndRecoverOnCancel(t *testing.T) {
	if _, err := exec.LookPath("find"); err != nil {
		t.Skip("no find")
	}
	root := t.TempDir()
	base := time.Now().Add(-time.Hour)

	var seen liveSeen
	w := &worker{
		sb: dirSandbox{root},
		opt: Options{
			LiveExts:   []string{".docx"},
			OnLiveFile: seen.add,
			LivePoll:   15 * time.Millisecond,
		},
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done, finish := context.WithCancel(ctx)
	ended := make(chan struct{})
	go func() { defer close(ended); w.watchLiveFiles(ctx, done) }()
	time.Sleep(50 * time.Millisecond)

	// While backend is cloning, its files are ignored, while other folders still work.
	w.liveRepoStart("backend")
	writeAt(t, filepath.Join(root, "backend", "midclone.docx"), "clone", base.Add(time.Minute))
	writeAt(t, filepath.Join(root, "frontend", "active.docx"), "active", base.Add(time.Minute))
	time.Sleep(100 * time.Millisecond)
	w.liveRepoFinish(ctx, "backend")
	time.Sleep(80 * time.Millisecond)

	// A cancelled clone leaves the directory watchable again.
	w.liveRepoStart("other")
	w.liveRepoCancel("other")
	writeAt(t, filepath.Join(root, "other", "after.docx"), "after", base.Add(2*time.Minute))
	time.Sleep(100 * time.Millisecond)
	finish()
	<-ended

	got := map[string]bool{}
	for _, p := range seen.paths() {
		got[p] = true
	}
	want := map[string]bool{
		"frontend/active.docx=active": true,
		"other/after.docx=after":      true,
	}
	if len(got) != len(want) {
		t.Fatalf("shown = %v, want %v", seen.paths(), want)
	}
	for k := range want {
		if !got[k] {
			t.Fatalf("shown = %v, missing %q", seen.paths(), k)
		}
	}
}
