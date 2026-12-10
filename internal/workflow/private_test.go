package workflow

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func runPrivateScript(t *testing.T, home, script string) {
	t.Helper()
	cmd := exec.Command("sh", "-c", script)
	env := make([]string, 0, len(os.Environ())+1)
	for _, e := range os.Environ() {
		if strings.HasPrefix(e, "HOME=") {
			continue
		}
		env = append(env, e)
	}
	cmd.Env = append(env, "HOME="+home)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("script: %v\n%s", err, out)
	}
}

func writeHomeFile(t *testing.T, home, rel, body string) {
	t.Helper()
	p := filepath.Join(home, rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func readHomeFile(t *testing.T, home, rel string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(home, rel))
	if err != nil {
		t.Fatalf("read %s: %v", rel, err)
	}
	return string(b)
}

func TestPrivateHomeKeepsLoginsAndDropsTheChat(t *testing.T) {
	home := t.TempDir()
	t.Cleanup(func() {
		os.RemoveAll("/tmp/unire-private-home")
		os.Remove("/tmp/unire-private-live")
		os.Remove("/tmp/unire-private-back")
	})
	writeHomeFile(t, home, ".claude/.credentials.json", "login-old")
	writeHomeFile(t, home, ".claude/projects/history.jsonl", "history-old")
	writeHomeFile(t, home, ".claude/projects/my notes.jsonl", "notes-old")
	writeHomeFile(t, home, ".claude/cache/blob", "cache-old")
	writeHomeFile(t, home, ".codex/auth.json", "codex-old")
	writeHomeFile(t, home, ".gemini/gemini-credentials.json", "gemini-old")
	writeHomeFile(t, home, ".grok/sessions/old.jsonl", "grok-old")
	writeHomeFile(t, home, ".claude.json", "claude-json-old")

	// A restore with no finished snapshot must leave the home alone.
	writeHomeFile(t, home, ".claude/projects/history.jsonl", "history-before-snapshot")
	runPrivateScript(t, home, privateHomeRestore)
	if got := readHomeFile(t, home, ".claude/projects/history.jsonl"); got != "history-before-snapshot" {
		t.Fatalf("restore without a snapshot changed history to %q", got)
	}
	writeHomeFile(t, home, ".claude/projects/history.jsonl", "history-old")

	runPrivateScript(t, home, privateHomeSnapshot)

	writeHomeFile(t, home, ".claude/.credentials.json", "login-refreshed")
	writeHomeFile(t, home, ".codex/auth.json", "codex-refreshed")
	writeHomeFile(t, home, ".gemini/gemini-credentials.json", "gemini-refreshed")
	writeHomeFile(t, home, ".claude/projects/history.jsonl", "history-during-chat")
	writeHomeFile(t, home, ".claude/projects/my notes.jsonl", "notes-during-chat")
	writeHomeFile(t, home, ".claude/projects/sessions/chat.jsonl", "new-chat")
	writeHomeFile(t, home, ".claude/cache/blob", "cache-during-chat")
	writeHomeFile(t, home, ".claude/cache/new-blob", "cache-created")
	writeHomeFile(t, home, ".grok/sessions/old.jsonl", "grok-during-chat")
	writeHomeFile(t, home, ".claude.json", "claude-json-during-chat")
	if err := os.Remove(filepath.Join(home, ".grok/sessions/old.jsonl")); err != nil {
		t.Fatal(err)
	}

	runPrivateScript(t, home, privateHomeRestore)

	if got := readHomeFile(t, home, ".claude/.credentials.json"); got != "login-refreshed" {
		t.Errorf("login file = %q, want the refreshed value", got)
	}
	if got := readHomeFile(t, home, ".codex/auth.json"); got != "codex-refreshed" {
		t.Errorf("codex auth = %q", got)
	}
	if got := readHomeFile(t, home, ".gemini/gemini-credentials.json"); got != "gemini-refreshed" {
		t.Errorf("gemini credentials = %q", got)
	}
	if got := readHomeFile(t, home, ".claude/projects/history.jsonl"); got != "history-old" {
		t.Errorf("history = %q, want the copy from before the chat", got)
	}
	if got := readHomeFile(t, home, ".claude/projects/my notes.jsonl"); got != "notes-old" {
		t.Errorf("notes = %q", got)
	}
	if _, err := os.Stat(filepath.Join(home, ".claude/projects/sessions/chat.jsonl")); !os.IsNotExist(err) {
		t.Errorf("a conversation file created during the chat is still there: %v", err)
	}
	if got := readHomeFile(t, home, ".claude/cache/blob"); got != "cache-during-chat" {
		t.Errorf("cache was restored: %q", got)
	}
	if got := readHomeFile(t, home, ".claude/cache/new-blob"); got != "cache-created" {
		t.Errorf("a new cache file was removed: %q", got)
	}
	if got := readHomeFile(t, home, ".grok/sessions/old.jsonl"); got != "grok-old" {
		t.Errorf("a file deleted during the chat was not put back: %q", got)
	}
	if got := readHomeFile(t, home, ".claude.json"); got != "claude-json-old" {
		t.Errorf(".claude.json = %q", got)
	}
}
