package workflow

import (
	"archive/tar"
	"bytes"
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/mistergregg/unire/internal/runner"
)

// Skill is an add-on's skill: instructions the agent finds in its own skills
// folder and opens when the work needs them, the way it does outside Unire.
// Nothing about it goes in the prompt.
type Skill struct {
	ID    string            // the folder name in each skills folder
	Files map[string][]byte // path within the skill -> content; SKILL.md is one
}

// SkillDirs are the skills folders the agents read, under the sandbox user's
// home: Claude Code reads .claude/skills; Codex and Antigravity read
// .agents/skills.
var SkillDirs = []string{".claude/skills", ".agents/skills"}

// installSkillsScript unpacks the tar on stdin into each skills folder ($@),
// first removing the skills Unire put there before ($HOME/.unire-skills lists
// them), so an add-on turned off is gone. Skills the agent or the owner put
// there themselves are left alone.
const installSkillsScript = `set -e
cd "$HOME"
t=$(mktemp)
cat > "$t"
if [ -f .unire-skills ]; then
  while read -r id; do
    [ -n "$id" ] || continue
    for d in "$@"; do rm -rf "$d/$id"; done
  done < .unire-skills
fi
: > .unire-skills
for d in "$@"; do
  mkdir -p "$d"
  tar -x -f "$t" -C "$d" --no-same-owner
done
tar -t -f "$t" | cut -d/ -f1 | sort -u > .unire-skills
rm -f "$t"`

// installSkills puts skills in the agents' skills folders in the sandbox. A
// failure is logged, not fatal: the agent can still work without them.
func (w *worker) installSkills(ctx context.Context, skills []Skill) {
	if len(skills) == 0 {
		return
	}
	tarball, err := skillsTar(skills)
	if err == nil {
		var errb bytes.Buffer
		err = w.sb.Exec(ctx, runner.ExecOpts{
			Argv:  append([]string{"sh", "-c", installSkillsScript, "sh"}, SkillDirs...),
			Stdin: bytes.NewReader(tarball), Stderr: &errb,
		})
		if err != nil {
			err = fmt.Errorf("%v: %s", err, strings.TrimSpace(errb.String()))
		}
	}
	if err != nil {
		fmt.Fprintf(w.opt.Err, "add-ons: could not install the skills: %v\n", err)
		return
	}
	ids := make([]string, len(skills))
	for i, s := range skills {
		ids[i] = s.ID
	}
	fmt.Fprintf(w.opt.Err, "add-ons: skills installed for the agent (%s)\n", strings.Join(ids, ", "))
}

// skillsTar is every skill as <id>/<path> entries.
func skillsTar(skills []Skill) ([]byte, error) {
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	for _, s := range skills {
		if s.ID == "" || strings.ContainsAny(s.ID, "/.") {
			return nil, fmt.Errorf("bad skill id %q", s.ID)
		}
		paths := make([]string, 0, len(s.Files))
		for p := range s.Files {
			paths = append(paths, p)
		}
		sort.Strings(paths)
		for _, p := range paths {
			if p == "" || strings.HasPrefix(p, "/") || strings.Contains("/"+p+"/", "/../") {
				return nil, fmt.Errorf("bad path %q in skill %s", p, s.ID)
			}
			data := s.Files[p]
			if err := tw.WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: s.ID + "/" + p, Mode: 0o644, Size: int64(len(data))}); err != nil {
				return nil, err
			}
			if _, err := tw.Write(data); err != nil {
				return nil, err
			}
		}
	}
	if err := tw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
