package sessions

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mistergregg/unire/internal/store"
	"github.com/mistergregg/unire/internal/workflow"
)

func TestLiveFilesAreKeptAsAttachmentsWithAFewVersions(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	m, err := New(st, func() Config { return Config{} })
	if err != nil {
		t.Fatal(err)
	}
	if err := st.CreateSession(store.Session{ID: "abc123", Task: "t", Agent: "claude", Status: "running"}); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	save := m.liveFileSaver(dir, "abc123")
	for _, v := range []string{"v1", "v2", "v3", "v4"} {
		save(workflow.LiveFile{Path: "repo/report.docx", Data: []byte(v)})
	}
	save(workflow.LiveFile{Path: "../../etc/passwd.docx", Data: []byte("x")})
	save(workflow.LiveFile{Path: "repo/a\nb.docx", Data: []byte("x")})
	save(workflow.LiveFile{Path: "repo/noext", Data: []byte("x")})

	stored, _ := filepath.Glob(filepath.Join(dir, "abc123", "*"))
	if len(stored) != liveKeep {
		t.Fatalf("kept %v, want the newest %d", stored, liveKeep)
	}
	evs, _ := st.EventsByKind("abc123", "livefile")
	if len(evs) != 4 {
		t.Fatalf("events: %+v", evs)
	}
	last := strings.Split(evs[3].Text, "\n")
	if len(last) != 3 || last[0] != "repo/report.docx" || last[2] != "2" || AttachmentPath(dir, "abc123", last[1]) == "" {
		t.Fatalf("event %q", evs[3].Text)
	}
	if b, _ := os.ReadFile(AttachmentPath(dir, "abc123", last[1])); string(b) != "v4" {
		t.Fatalf("newest = %q", b)
	}
}
