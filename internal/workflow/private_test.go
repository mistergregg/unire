package workflow

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func runPrivateScript(t *testing.T, shared, priv, base, script string) {
	t.Helper()
	cmd := exec.Command("sh", "-c", script)
	env := make([]string, 0, len(os.Environ())+3)
	for _, e := range os.Environ() {
		if strings.HasPrefix(e, "HOME=") || strings.HasPrefix(e, "UNIRE_SHARED_HOME=") || strings.HasPrefix(e, "UNIRE_PRIVATE_BASE=") {
			continue
		}
		env = append(env, e)
	}
	cmd.Env = append(env, "HOME="+priv, "UNIRE_SHARED_HOME="+shared, "UNIRE_PRIVATE_BASE="+base)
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

func TestPrivateHomeIsolatesChatsAndSyncsRefreshedLogins(t *testing.T) {
	shared := t.TempDir()
	root := t.TempDir()
	priv := filepath.Join(root, "priv")
	base := filepath.Join(root, "base")

	writeHomeFile(t, shared, ".claude/.credentials.json", "login-old")
	writeHomeFile(t, shared, ".claude/settings.json", `{"theme":"dark"}`)
	writeHomeFile(t, shared, ".claude/projects/history.jsonl", "history-old")
	writeHomeFile(t, shared, ".claude/projects/my notes.jsonl", "notes-old")
	writeHomeFile(t, shared, ".claude/cache/blob", "cache-old")
	writeHomeFile(t, shared, ".codex/auth.json", "codex-old")
	writeHomeFile(t, shared, ".gemini/gemini-credentials.json", "gemini-old")
	writeHomeFile(t, shared, ".grok/auth.json", "grok-old")
	writeHomeFile(t, shared, ".grok/sessions/old.jsonl", "grok-old")
	writeHomeFile(t, shared, ".claude.json", "claude-json-old")

	// Sync without a finished prepare must leave the shared home alone.
	writeHomeFile(t, priv, ".claude/.credentials.json", "unprepared-refresh")
	runPrivateScript(t, shared, priv, base, privateHomeSyncLogins)
	if got := readHomeFile(t, shared, ".claude/.credentials.json"); got != "login-old" {
		t.Fatalf("sync without prepare changed credentials to %q", got)
	}

	runPrivateScript(t, shared, priv, base, privateHomePrepare)

	// Private home gets logins and settings, but skips ephemeral conversation/cache dirs.
	if got := readHomeFile(t, priv, ".claude/settings.json"); got != `{"theme":"dark"}` {
		t.Fatalf("settings not seeded: %q", got)
	}
	if _, err := os.Stat(filepath.Join(priv, ".claude/projects/history.jsonl")); !os.IsNotExist(err) {
		t.Errorf("ephemeral projects file was copied into private home: %v", err)
	}

	// Simulate another concurrent chat modifying shared files while private chat runs.
	writeHomeFile(t, shared, ".claude/projects/concurrent.jsonl", "concurrent-chat")
	writeHomeFile(t, shared, ".grok/auth.json", "grok-refreshed-by-other-chat")

	// Private turn refreshes Claude, Codex, and Gemini logins, and writes private files.
	writeHomeFile(t, priv, ".claude/.credentials.json", "login-refreshed")
	writeHomeFile(t, priv, ".codex/auth.json", "codex-refreshed")
	writeHomeFile(t, priv, ".gemini/gemini-credentials.json", "gemini-refreshed")
	writeHomeFile(t, priv, ".claude/projects/my notes.jsonl", "notes-during-chat")
	writeHomeFile(t, priv, ".claude/projects/sessions/chat.jsonl", "new-chat")
	writeHomeFile(t, priv, ".claude.json", "claude-json-during-chat")
	writeHomeFile(t, priv, ".gitconfig", "[user]\n\tname = Private\n")

	runPrivateScript(t, shared, priv, base, privateHomeSyncLogins)

	if got := readHomeFile(t, shared, ".claude/.credentials.json"); got != "login-refreshed" {
		t.Errorf("login file = %q, want refreshed value", got)
	}
	if got := readHomeFile(t, shared, ".codex/auth.json"); got != "codex-refreshed" {
		t.Errorf("codex auth = %q", got)
	}
	if got := readHomeFile(t, shared, ".gemini/gemini-credentials.json"); got != "gemini-refreshed" {
		t.Errorf("gemini credentials = %q", got)
	}
	// Untouched by private chat -> concurrent chat's refresh stays intact.
	if got := readHomeFile(t, shared, ".grok/auth.json"); got != "grok-refreshed-by-other-chat" {
		t.Errorf("concurrent chat auth overwritten: %q", got)
	}
	// Concurrent chat's files and original shared files are undisturbed.
	if got := readHomeFile(t, shared, ".claude/projects/concurrent.jsonl"); got != "concurrent-chat" {
		t.Errorf("concurrent chat file = %q", got)
	}
	if got := readHomeFile(t, shared, ".claude/projects/history.jsonl"); got != "history-old" {
		t.Errorf("history = %q", got)
	}
	if got := readHomeFile(t, shared, ".claude/projects/my notes.jsonl"); got != "notes-old" {
		t.Errorf("notes = %q", got)
	}
	if _, err := os.Stat(filepath.Join(shared, ".claude/projects/sessions/chat.jsonl")); !os.IsNotExist(err) {
		t.Errorf("private conversation file leaked to shared home: %v", err)
	}
	if got := readHomeFile(t, shared, ".claude.json"); got != "claude-json-old" {
		t.Errorf(".claude.json = %q", got)
	}
	if _, err := os.Stat(filepath.Join(shared, ".gitconfig")); !os.IsNotExist(err) {
		t.Errorf("private .gitconfig leaked to shared home: %v", err)
	}
	if _, err := os.Stat(priv); !os.IsNotExist(err) {
		t.Errorf("private home was not cleaned up: %v", err)
	}
	if _, err := os.Stat(base); !os.IsNotExist(err) {
		t.Errorf("auth base was not cleaned up: %v", err)
	}
}
