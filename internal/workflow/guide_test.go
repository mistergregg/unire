package workflow

import (
	"strings"
	"testing"

	"github.com/mistergregg/unire/internal/tools"
)

var testGuides = []Guide{
	{ID: "3d-print", Name: "3D printing", Brief: "OpenSCAD and unire-3d.", Text: "# 3D add-on\n\nuse unire-3d info\n", Words: []string{"stl", "3d", "step file"}},
	{ID: "cad", Name: "Electronics", Brief: "KiCad.", Text: "# CAD add-on\n\nuse kicad-cli\n", Words: []string{"pcb", "kicad"}},
}

func TestGuideNeededMatchesWholeWords(t *testing.T) {
	g := testGuides[0]
	for _, c := range []struct {
		text string
		want bool
	}{
		{"Make an STL of a phone stand", true},
		{"a 3D printed bracket", true},
		{"export a STEP file", true},
		{"(stl)", true},
		{"fix the login page", false},
		{"the stlink driver", false},       // a longer word
		{"next step: file the bug", false}, // not the phrase
		{"", false},
	} {
		if got := g.Needed(c.text); got != c.want {
			t.Errorf("Needed(%q) = %v, want %v", c.text, got, c.want)
		}
	}
}

func TestGuidePromptIsWholeOnlyWhenNeeded(t *testing.T) {
	all := map[string]bool{"3d-print": true, "cad": true}
	p, full := guidePrompt(testGuides, "Why is the chat slow?", all)
	if strings.Contains(p, "unire-3d info") || strings.Contains(p, "kicad-cli") || len(full) != 0 {
		t.Errorf("an unrelated task got whole guides: %v\n%s", full, p)
	}
	for _, want := range []string{"# Add-ons", "3D printing: OpenSCAD and unire-3d.", GuideDir + "/3d-print.md", GuideDir + "/cad.md"} {
		if !strings.Contains(p, want) {
			t.Errorf("list is missing %q:\n%s", want, p)
		}
	}
	p, full = guidePrompt(testGuides, "Design a PCB in KiCad", all)
	if !strings.Contains(p, "kicad-cli") || strings.Contains(p, "unire-3d info") || !strings.Contains(p, GuideDir+"/3d-print.md") || strings.Join(full, ",") != "cad" {
		t.Errorf("a PCB task: %v\n%s", full, p)
	}
	// A guide whose file could not be written goes in whole.
	if p, _ := guidePrompt(testGuides, "hello", map[string]bool{"cad": true}); !strings.Contains(p, "unire-3d info") || strings.Contains(p, "kicad-cli") {
		t.Errorf("an unwritten guide must be in the prompt:\n%s", p)
	}
	if p, _ := guidePrompt(nil, "an STL", nil); p != "" {
		t.Errorf("no guides, but %q", p)
	}
}

func TestAddonGuidesAreWrittenAndListed(t *testing.T) {
	run1 := func(task string) (string, *fakeSandbox) {
		sb := &fakeSandbox{}
		o := opts(nil)
		o.Tools = tools.ForNewConversation()
		o.Guides = testGuides
		spec := baseSpec()
		spec.Prompt = task
		if _, err := run(t, sb, spec, o); err != nil {
			t.Fatal(err)
		}
		for _, c := range sb.calls {
			if len(c.Argv) > 0 && c.Argv[0] == "claude" {
				return c.Argv[len(c.Argv)-1], sb
			}
		}
		return "", sb
	}
	p, sb := run1("Rename the settings page")
	if !strings.Contains(p, "# Add-ons") || strings.Contains(p, "unire-3d info") || !strings.Contains(p, "# Unire tools") {
		t.Errorf("unrelated task:\n%s", p)
	}
	if got := sb.files[GuideDir+"/3d-print.md"]; got != testGuides[0].Text {
		t.Errorf("3d guide file = %q", got)
	}
	if got := sb.files[GuideDir+"/cad.md"]; got != testGuides[1].Text {
		t.Errorf("cad guide file = %q", got)
	}
	if p, _ := run1("Make an STL for a wall hook"); !strings.Contains(p, "unire-3d info") || strings.Contains(p, "kicad-cli") {
		t.Errorf("3D task:\n%s", p)
	}
}
