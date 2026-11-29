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
		if len(c.Argv) > 0 && c.Argv[0] == "claude" {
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

func TestNoSkillsNoInstall(t *testing.T) {
	sb := &fakeSandbox{}
	if _, err := run(t, sb, baseSpec(), opts(nil)); err != nil {
		t.Fatal(err)
	}
	for _, c := range sb.calls {
		if len(c.Argv) > 2 && c.Argv[2] == installSkillsScript {
			t.Fatalf("installed skills with none to install")
		}
	}
}

// The script itself, run by a real shell in a fake home folder.
func TestInstallSkillsScriptReplacesOnlyItsOwnSkills(t *testing.T) {
	if _, err := exec.LookPath("tar"); err != nil {
		t.Skip("no tar")
	}
	home := t.TempDir()
	install := func(skills []Skill) {
		t.Helper()
		tarball, err := skillsTar(skills)
		if err != nil {
			t.Fatal(err)
		}
		cmd := exec.CommandContext(context.Background(), "sh", append([]string{"-c", installSkillsScript, "sh"}, SkillDirs...)...)
		cmd.Env = append(os.Environ(), "HOME="+home)
		cmd.Stdin = bytes.NewReader(tarball)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
	}
	mine := filepath.Join(home, ".claude/skills/own/SKILL.md")
	_ = os.MkdirAll(filepath.Dir(mine), 0o755)
	_ = os.WriteFile(mine, []byte("the owner's own skill"), 0o644)

	install(testSkills)
	for _, d := range SkillDirs {
		if b, err := os.ReadFile(filepath.Join(home, d, "java/references/jpa.md")); err != nil || string(b) != "jpa" {
			t.Errorf("%s: %v %q", d, err, b)
		}
	}
	install(testSkills[1:]) // 3d-print turned off
	for _, d := range SkillDirs {
		if _, err := os.Stat(filepath.Join(home, d, "3d-print")); !os.IsNotExist(err) {
			t.Errorf("%s: a skill turned off must be removed (%v)", d, err)
		}
	}
	if _, err := os.Stat(mine); err != nil {
		t.Errorf("a skill Unire did not install must stay: %v", err)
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
