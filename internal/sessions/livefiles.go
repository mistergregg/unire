package sessions

import (
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"

	"github.com/mistergregg/unire/internal/workflow"
)

// Live files are the versions of a document the agent saved while it worked
// (see workflow.LiveFile). Each is kept next to the turn's attachments, so it is
// served, backed up and deleted the same way, and the chat gets a "livefile"
// event: "<path in the workspace>\n<stored file>\n<size>". The page shows the
// newest version in the side panel.

// liveKeep is how many versions of one file a turn keeps: the newest, and the
// ones before it so a viewer can show what changed.
const liveKeep = 3

var liveExtRe = regexp.MustCompile(`^[a-z0-9]{1,10}$`)

// LiveEvent is the event text for a saved version.
func LiveEvent(p, file string, size int) string {
	return p + "\n" + file + "\n" + strconv.Itoa(size)
}

// liveFileSaver keeps each saved version of a file and tells the chat.
func (m *Manager) liveFileSaver(root, sessionID string) func(workflow.LiveFile) {
	var mu sync.Mutex
	kept := map[string][]string{} // path -> stored files, oldest first
	return func(f workflow.LiveFile) {
		p := cleanLivePath(f.Path)
		ext := strings.TrimPrefix(strings.ToLower(path.Ext(p)), ".")
		if p == "" || !liveExtRe.MatchString(ext) || !sessionIDRe.MatchString(sessionID) || len(f.Data) == 0 {
			return
		}
		dir := filepath.Join(root, sessionID)
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return
		}
		file := newID() + "." + ext
		if err := os.WriteFile(filepath.Join(dir, file), f.Data, 0o600); err != nil {
			return
		}
		mu.Lock()
		list := append(kept[p], file)
		for len(list) > liveKeep {
			_ = os.Remove(filepath.Join(dir, list[0]))
			list = list[1:]
		}
		kept[p] = list
		mu.Unlock()
		_ = m.st.AddEvent(sessionID, "livefile", LiveEvent(p, file, len(f.Data)))
	}
}

// cleanLivePath makes a workspace path safe to show on one line, or "".
func cleanLivePath(p string) string {
	p = path.Clean(strings.TrimPrefix(strings.ReplaceAll(p, "\\", "/"), "/"))
	if p == "." || p == ".." || strings.HasPrefix(p, "../") || len(p) > 300 || strings.ContainsAny(p, "\n\r\x00") {
		return ""
	}
	return p
}
