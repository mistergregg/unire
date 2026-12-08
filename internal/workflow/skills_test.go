package workflow

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mistergregg/unire/internal/tools"
)

var testSkills = []Skill{
	{ID: "3d-print", Files: map[string][]byte{"SKILL.md": []byte("---\nname: 3d-print\n---\nuse unire-3d info\n")}},
	{ID: "java", Files: map[string][]byte{"SKILL.md": []byte("---\nname: java\n---\n"), "references/jpa.md": []byte("jpa")}},
}

func TestSkillsAreInstalledNotPrompted(t *testing.T) {
	sb := &fakeSandbox{}
	o := opts(nil)
	o.Tools = tools.ForNewConversation()
	o.Skills = testSkills
	if _, err := run(t, sb, baseSpec(), o); err != nil {
		t.Fatal(err)
	}
	var prompt string
	for _, c := range sb.calls {
		if len(c.Argv) > 0 && c.Argv[0] == "claude" && !contains(c.Argv, "--resume") {
			prompt = c.Argv[len(c.Argv)-1]
		}
	}
	if strings.Contains(prompt, "unire-3d") || strings.Contains(prompt, "add-on") || !strings.Contains(prompt, "# Unire tools") {
		t.Errorf("skills must not be in the prompt:\n%s", prompt)
	}
	tarball := sb.files[SkillDirs[len(SkillDirs)-1]]
	for _, want := range []string{"3d-print/SKILL.md", "use unire-3d info", "java/references/jpa.md"} {
		if !strings.Contains(tarball, want) {
			t.Errorf("the skills sent to the sandbox lack %q", want)
		}
	}
}

func TestSkillsAreCleanedUpEvenWithNoneOn(t *testing.T) {
	sb := &fakeSandbox{}
	if _, err := run(t, sb, baseSpec(), opts(nil)); err != nil {
		t.Fatal(err)
	}
	ran := false
	for _, c := range sb.calls {
		if len(c.Argv) > 4 && c.Argv[2] == installSkillsScript && c.Argv[4] == workspace {
			ran = true
		}
	}
	if !ran {
		t.Fatal("with no add-ons on, the skills of add-ons turned off must still be removed")
	}
}

// The script itself, run by a real shell in a fake workspace.
func TestInstallSkillsScriptKeepsTheWorkspaceInStep(t *testing.T) {
	if _, err := exec.LookPath("tar"); err != nil {
		t.Skip("no tar")
	}
	ws := t.TempDir()
	install := func(skills []Skill) {
		t.Helper()
		tarball, err := skillsTar(skills)
		if err != nil {
			t.Fatal(err)
		}
		cmd := exec.CommandContext(context.Background(), "sh", append([]string{"-c", installSkillsScript, "sh", ws}, SkillDirs...)...)
		cmd.Stdin = bytes.NewReader(tarball)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
	}
	read := func(rel string) string {
		b, _ := os.ReadFile(filepath.Join(ws, rel))
		return string(b)
	}
	mine := filepath.Join(ws, ".claude/skills/own/SKILL.md")
	_ = os.MkdirAll(filepath.Dir(mine), 0o755)
	_ = os.WriteFile(mine, []byte("a skill Unire did not put there"), 0o644)

	install(testSkills)
	for _, d := range SkillDirs {
		if got := read(d + "/java/references/jpa.md"); got != "jpa" {
			t.Errorf("%s: %q", d, got)
		}
	}
	// Unchanged skills are left as they are (an agent may be reading them).
	st, _ := os.Stat(filepath.Join(ws, ".claude/skills/java"))
	install(testSkills)
	if st2, _ := os.Stat(filepath.Join(ws, ".claude/skills/java")); !os.SameFile(st, st2) {
		t.Errorf("an unchanged skill was replaced")
	}
	// A changed skill is replaced.
	changed := []Skill{testSkills[0], {ID: "java", Files: map[string][]byte{"SKILL.md": []byte("v2")}}}
	install(changed)
	if got := read(".agents/skills/java/SKILL.md"); got != "v2" {
		t.Errorf("changed skill: %q", got)
	}
	if _, err := os.Stat(filepath.Join(ws, ".agents/skills/java/references")); !os.IsNotExist(err) {
		t.Errorf("files of the old version must go: %v", err)
	}
	install(changed[1:]) // 3d-print turned off
	for _, d := range SkillDirs {
		if _, err := os.Stat(filepath.Join(ws, d, "3d-print")); !os.IsNotExist(err) {
			t.Errorf("%s: a skill turned off must be removed (%v)", d, err)
		}
	}
	install(nil) // every add-on turned off
	for _, d := range SkillDirs {
		if _, err := os.Stat(filepath.Join(ws, d, "java")); !os.IsNotExist(err) {
			t.Errorf("%s: with none on, all must be removed (%v)", d, err)
		}
	}
	if read(".claude/skills/own/SKILL.md") == "" {
		t.Errorf("a skill Unire did not install must stay")
	}
	if _, err := os.Stat(filepath.Join(ws, ".unire-skills")); !os.IsNotExist(err) {
		t.Errorf("nothing left to track, so no list: %v", err)
	}
}

func TestSkillsTarRejectsBadPaths(t *testing.T) {
	for _, s := range []Skill{
		{ID: "../x", Files: map[string][]byte{"SKILL.md": nil}},
		{ID: "x", Files: map[string][]byte{"../../etc/passwd": nil}},
		{ID: "x", Files: map[string][]byte{"/abs": nil}},
	} {
		if _, err := skillsTar([]Skill{s}); err == nil {
			t.Errorf("accepted %+v", s)
		}
	}
}

func TestSkillsAreGivenOnlyToTheAgentsChosenForThem(t *testing.T) {
	all := []Skill{
		{ID: "everyone"},
		{ID: "only-ollama", Agents: []string{"ollama"}},
		{ID: "two", Agents: []string{"claude", "codex"}},
	}
	ids := func(agent string) string {
		var out []string
		for _, s := range ForAgent(all, agent) {
			out = append(out, s.ID)
		}
		return strings.Join(out, ",")
	}
	for agent, want := range map[string]string{"claude": "everyone,two", "ollama": "everyone,only-ollama", "grok": "everyone", "": "everyone"} {
		if got := ids(agent); got != want {
			t.Errorf("%q gets %q, want %q", agent, got, want)
		}
	}
	if len(ForAgent(nil, "claude")) != 0 {
		t.Error("no skills must stay none")
	}
}
