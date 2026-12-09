package workflow

import (
	"context"
	"fmt"
	"strings"

	"github.com/mistergregg/unire/internal/runner"
)

// SandboxFile is a file an add-on wants in the sandbox's home folder, or wants
// gone. To starts with "~/". Unire only replaces or removes a file that has the
// text "unire-managed" in it, so a file the owner made is never touched.
type SandboxFile struct {
	To     string
	Text   string
	Remove bool
}

// writeManagedScript writes stdin to $HOME/<path> ($2 with "~/" cut off) unless
// a file the owner made is there; with "rm" as $1 it removes a managed file.
const writeManagedScript = `p="$HOME/${2#\~/}"
if [ -f "$p" ] && ! grep -q unire-managed "$p"; then exit 0; fi
if [ "$1" = rm ]; then rm -f "$p"; exit 0; fi
mkdir -p "$(dirname "$p")"; cat > "$p"`

// installSandboxFiles makes the sandbox's files match files. It runs every
// turn; a failure is logged, not fatal.
func (w *worker) installSandboxFiles(ctx context.Context, files []SandboxFile) {
	for _, f := range files {
		mode := "write"
		if f.Remove {
			mode = "rm"
		}
		var errb strings.Builder
		err := w.sb.Exec(ctx, runner.ExecOpts{
			Argv:  []string{"sh", "-c", writeManagedScript, "sh", mode, f.To},
			Stdin: strings.NewReader(f.Text), Stderr: &errb,
		})
		if err != nil {
			fmt.Fprintf(w.opt.Err, "add-ons: could not set up %s: %v: %s\n", f.To, err, strings.TrimSpace(errb.String()))
		}
	}
}
