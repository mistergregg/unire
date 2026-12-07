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
	// Agents are the agents that get the skill (their ids). Empty: every agent.
	Agents []string
}

// ForAgent is the skills an agent is given: those for every agent and those that
// name it. A skill left out is removed from the chat's workspace like one whose
// add-on was turned off.
func ForAgent(all []Skill, agent string) []Skill {
	var out []Skill
	for _, sk := range all {
		if len(sk.Agents) == 0 || containsString(sk.Agents, agent) {
			out = append(out, sk)
		}
	}
	return out
}

func containsString(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// SkillDirs are the project skills folders the agents read, inside the chat's
// own workspace (the folder they start in, which is not a repo, so nothing here
// is committed): Claude Code and Grok read .claude/skills; Codex and
// Antigravity read .agents/skills. Each chat has its own workspace, so one
// chat's add-ons never change another's, and nothing is left in the home
// folder that every sandbox shares.
var SkillDirs = []string{".claude/skills", ".agents/skills"}

// installSkillsScript makes the skills folders in the workspace ($1) match the
// tar on stdin (which may be empty): skills it installed before that are no
// longer in the tar are removed (.unire-skills lists them), and a skill whose
// files have not changed is left as it is. Skills it did not install are left
// alone. The other arguments are the skills folders.
const installSkillsScript = `set -e
cd "$1"; shift
t=$(mktemp); cat > "$t"
new=""
if [ -s "$t" ]; then new=$(tar -t -f "$t" | cut -d/ -f1 | sort -u); fi
if [ -f .unire-skills ]; then
  while read -r id; do
    [ -n "$id" ] || continue
    case " $(echo $new) " in *" $id "*) continue ;; esac
    for d in "$@"; do rm -rf "$d/$id"; done
  done < .unire-skills
fi
if [ -n "$new" ]; then
  s=$(mktemp -d)
  tar -x -f "$t" -C "$s" --no-same-owner
  for d in "$@"; do
    mkdir -p "$d"
    for id in $new; do
      if [ -d "$d/$id" ] && diff -r -q "$s/$id" "$d/$id" >/dev/null 2>&1; then continue; fi
      rm -rf "$d/$id.unire-new"
      cp -R "$s/$id" "$d/$id.unire-new"
      rm -rf "$d/$id"
      mv "$d/$id.unire-new" "$d/$id"
    done
  done
  rm -rf "$s"
  printf '%s\n' $new > .unire-skills
else
  rm -f .unire-skills
fi
rm -f "$t"`

// installSkills makes the add-on skills in the chat's workspace match skills:
// it runs every turn, so skills of add-ons turned off since are removed even
// when none are on. A failure is logged, not fatal: the agent can still work.
func (w *worker) installSkills(ctx context.Context, skills []Skill) {
	tarball, err := skillsTar(skills)
	if err == nil {
		var errb bytes.Buffer
		err = w.sb.Exec(ctx, runner.ExecOpts{
			Argv:  append([]string{"sh", "-c", installSkillsScript, "sh", workspace}, SkillDirs...),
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
	if len(skills) == 0 {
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
