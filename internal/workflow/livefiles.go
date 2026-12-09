package workflow

import (
	"bytes"
	"context"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/mistergregg/unire/internal/runner"
)

// Live files: while the agent works, Unire looks in the workspace for files it
// can show (see Options.LiveExts) that the agent has saved, and hands each new
// version to Options.OnLiveFile, so the owner can watch a document being made.
// A file counts as saved once its size and time are the same on two looks in a
// row, so a half-written file is never shown. Files that were already there when
// the turn started are only shown once they change.

// LiveMaxFile is the largest file shown live.
const LiveMaxFile = 20 << 20

// liveMaxFiles is how many matching files one look lists at most.
const liveMaxFiles = 200

// LiveFile is one saved version of a file in the workspace.
type LiveFile struct {
	Path string // relative to /workspace, like "repo/report.docx"
	Data []byte
}

type liveStat struct {
	mtime string
	size  int64
}

// liveFind lists matching files as "<mtime>\t<size>\t<path>" lines. Hidden
// folders (.git, the skills folders, Unire's own), node_modules and office
// lock files are skipped.
func liveFind(exts []string) []string {
	argv := []string{"find", workspace, "-mindepth", "1",
		"(", "-name", ".*", "-o", "-name", "node_modules", "-o", "-name", "~$*", ")", "-prune", "-o",
		"-type", "f", "-size", "-" + strconv.Itoa(LiveMaxFile/1024+1) + "k", "("}
	for i, e := range exts {
		if i > 0 {
			argv = append(argv, "-o")
		}
		if strings.HasPrefix(e, ".") {
			argv = append(argv, "-iname", "*"+e)
		} else {
			argv = append(argv, "-iname", e) // a file name pattern
		}
	}
	return append(argv, ")", "-printf", `%T@\t%s\t%P\n`)
}

// liveLook lists the matching files in the workspace.
func (w *worker) liveLook(ctx context.Context, exts []string) (map[string]liveStat, bool) {
	var out bytes.Buffer
	if err := w.sb.Exec(ctx, runner.ExecOpts{Argv: liveFind(exts), Stdout: &out}); err != nil && out.Len() == 0 {
		return nil, false
	}
	files := map[string]liveStat{}
	for _, line := range strings.Split(out.String(), "\n") {
		parts := strings.SplitN(line, "\t", 3)
		if len(parts) != 3 || parts[2] == "" || len(files) >= liveMaxFiles {
			continue
		}
		size, err := strconv.ParseInt(parts[1], 10, 64)
		if err != nil || size <= 0 || size > LiveMaxFile {
			continue
		}
		files[parts[2]] = liveStat{mtime: parts[0], size: size}
	}
	return files, true
}

// watchLiveFiles reports saved files until ctx ends. A last look is made then,
// so a file saved just before the agent finished is still shown.
func (w *worker) watchLiveFiles(ctx context.Context, done context.Context) {
	exts := cleanExts(w.opt.LiveExts)
	if len(exts) == 0 || w.opt.OnLiveFile == nil {
		return
	}
	poll := w.opt.LivePoll
	if poll <= 0 {
		poll = 2 * time.Second
	}
	start, ok := w.liveLook(ctx, exts)
	if !ok {
		return
	}
	shown := start // what the owner has seen (or what was there before the turn)
	var last map[string]liveStat
	look := func(final bool) {
		now, ok := w.liveLook(ctx, exts)
		if !ok {
			return
		}
		for p, st := range now {
			if shown[p] == st {
				continue
			}
			if prev, seen := last[p]; !final && (!seen || prev != st) {
				continue // still changing, or new since the last look: wait for one more
			}
			data, err := w.readFile(ctx, workspace+"/"+p, LiveMaxFile+1)
			if err != nil || len(data) == 0 || len(data) > LiveMaxFile || int64(len(data)) != st.size {
				continue // changed while being read: try again next time
			}
			shown[p] = st
			w.opt.OnLiveFile(LiveFile{Path: p, Data: []byte(data)})
		}
		last = now
	}
	t := time.NewTicker(poll)
	defer t.Stop()
	for {
		select {
		case <-done.Done():
			if ctx.Err() == nil {
				look(true) // the agent stopped: anything still unseen is as saved as it gets
			}
			return
		case <-t.C:
			look(false)
		}
	}
}

// cleanExts keeps extensions like ".docx" and file name patterns like
// "unire-report*.json", lower-cased, once each.
func cleanExts(list []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, e := range list {
		e = strings.ToLower(strings.TrimSpace(e))
		if strings.ContainsAny(e, "*?") {
			if len(e) < 3 || len(e) > 60 || strings.ContainsAny(e[:1], "*?") || strings.ContainsAny(e, "[]\\/ ") || seen[e] {
				continue
			}
			seen[e] = true
			out = append(out, e)
			continue
		}
		if !strings.HasPrefix(e, ".") {
			e = "." + e
		}
		if len(e) < 2 || len(e) > 12 || path.Ext(e) != e || strings.ContainsAny(e, "*?[]\\/ ") || seen[e] {
			continue
		}
		seen[e] = true
		out = append(out, e)
	}
	return out
}
