package workflow

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mistergregg/unire/internal/runner"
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
