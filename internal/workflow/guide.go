package workflow

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"regexp"
	"strings"

	"github.com/mistergregg/unire/internal/runner"
)

// Guide is what the agent is told about one set of extra tools in the sandbox
// (an add-on). A task that mentions one of Words gets the whole Text in its
// prompt. Any other task gets one line (Name and Brief) and the path of a file
// holding Text, so the agent can read it if the work turns out to need it.
type Guide struct {
	ID    string   // names the file Text is written to: GuideDir/<ID>.md
	Name  string   // what the tools are for, shown to the agent
	Brief string   // one line on what is there
	Text  string   // the whole guide
	Words []string // words or phrases (any case) that mean a task needs Text
}

// GuideDir is the sandbox folder the guides are written to.
const GuideDir = "/tmp/unire-addons"

// Needed reports whether text mentions one of g's words as a whole word.
func (g Guide) Needed(text string) bool {
	if len(g.Words) == 0 || text == "" {
		return false
	}
	alts := make([]string, len(g.Words))
	for i, w := range g.Words {
		alts[i] = regexp.QuoteMeta(w)
	}
	re := regexp.MustCompile(`(?i)(?:^|[^\pL\pN])(?:` + strings.Join(alts, "|") + `)(?:$|[^\pL\pN])`)
	return re.MatchString(text)
}

func (g Guide) path() string { return GuideDir + "/" + g.ID + ".md" }

// writeGuides puts each guide's text in the sandbox. A guide that cannot be
// written is left out of the result, so its text goes in the prompt instead.
func (w *worker) writeGuides(ctx context.Context, guides []Guide) map[string]bool {
	written := map[string]bool{}
	for _, g := range guides {
		err := w.writeFileIn(ctx, g.path(), g.Text)
		if err != nil {
			fmt.Fprintf(w.opt.Err, "add-ons: could not write the %s guide, so it goes in the prompt: %v\n", g.Name, err)
			continue
		}
		written[g.ID] = true
	}
	return written
}

// guidePrompt is the prompt text for guides, given the task: the whole guide
// for each one the task needs (or whose file could not be written), and a
// short list of the others with where their guides are.
func guidePrompt(guides []Guide, task string, written map[string]bool) (text string, full []string) {
	var whole []string
	var brief strings.Builder
	for _, g := range guides {
		if g.Needed(task) || !written[g.ID] {
			whole = append(whole, g.Text)
			full = append(full, g.ID)
			continue
		}
		fmt.Fprintf(&brief, "- %s: %s Guide: %s\n", g.Name, g.Brief, g.path())
	}
	if brief.Len() > 0 {
		whole = append(whole, "# Add-ons\n\nThe sandbox also has these tools. Before you use one, read its guide (cat the file).\n\n"+brief.String())
	}
	return strings.Join(whole, "\n"), full
}

// logGuides says in the run's log which add-on guides went in the prompt whole.
func logGuides(out io.Writer, full []string, total int) {
	switch {
	case len(full) == 0:
		fmt.Fprintf(out, "add-ons: %d listed in the prompt, guides in %s\n", total, GuideDir)
	case len(full) == total:
		fmt.Fprintf(out, "add-ons: whole guides in the prompt (%s)\n", strings.Join(full, ", "))
	default:
		fmt.Fprintf(out, "add-ons: whole guides in the prompt (%s), the others listed\n", strings.Join(full, ", "))
	}
}

// writeFileIn is writeFile for a path whose folder may not exist yet.
func (w *worker) writeFileIn(ctx context.Context, path, content string) error {
	var errb bytes.Buffer
	err := w.sb.Exec(ctx, runner.ExecOpts{
		Argv:  []string{"sh", "-c", `mkdir -p "${1%/*}" && cat > "$1"`, "sh", path},
		Stdin: strings.NewReader(content), Stderr: &errb,
	})
	if err != nil {
		return fmt.Errorf("%v: %s", err, strings.TrimSpace(errb.String()))
	}
	return nil
}
