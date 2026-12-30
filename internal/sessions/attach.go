package sessions

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/mistergregg/unire/internal/agent"
)

// Attachments: files the owner adds to a message (the first one, a reply, or a
// message to a working agent): images, or any other file (a log, a document, a
// long text pasted into the message box). Each is saved under Config.Attachments,
// in a folder per session, and copied into the sandbox before the agent reads the
// message, whose text names where it is. Every agent can open a file, so this
// works the same for all of them. The log keeps only a short reference: an
// "attach" event, "<message>\n<file> <name>\n…", where <message> is empty for the
// turn's prompt or a steer message's id, and <file> is the stored file's name.

// Limits on what the owner may attach to one message. Any file may be as big as
// MaxAttachmentSize (an archive, a log, a dump for the agent to go through), but
// an image only MaxImageSize, since agents send images to their model as they are.
// A big file is uploaded on its own first and streamed to disk (Attachment.From);
// MaxAttachmentsTotal bounds only the files sent inside a message's body, which
// the server holds in memory while it reads it.
const (
	MaxAttachments      = 5
	MaxAttachmentSize   = 1 << 30   // bytes, per file
	MaxImageSize        = 5 << 20   // bytes, per image
	MaxAttachmentsTotal = 100 << 20 // bytes, the files sent inside one message together
)

// AttachmentDir is where attachments are put in the sandbox: in the workspace but
// outside every repo, so nothing is committed.
const AttachmentDir = "/workspace/.unire/attachments"

// Attachment is a file the owner sent with a message: its content (Data), or a file
// already on the host (From, an upload), which is moved into place when it is saved.
type Attachment struct {
	Name string // the file name it had on the owner's computer
	Data []byte
	From string
}

// probe is the start of an attachment's content (enough to tell its type) and its size.
func (a Attachment) probe() (head []byte, size int64, err error) {
	if a.From == "" {
		head = a.Data
		if len(head) > 512 {
			head = head[:512]
		}
		return head, int64(len(a.Data)), nil
	}
	f, err := os.Open(a.From)
	if err != nil {
		return nil, 0, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, 0, err
	}
	head = make([]byte, 512)
	n, err := io.ReadFull(f, head)
	if err != nil && !errors.Is(err, io.ErrUnexpectedEOF) && !errors.Is(err, io.EOF) {
		return nil, 0, err
	}
	return head[:n], st.Size(), nil
}

// imageTypes are the images shown in the chat, by detected content type, and the
// extension they are stored with. Only content detected as one of these may be
// stored under an image extension, so the page never shows anything else as one.
var imageTypes = map[string]string{"image/png": "png", "image/jpeg": "jpg", "image/gif": "gif", "image/webp": "webp"}

// IsImageFile reports whether a stored attachment is an image the page can show.
func IsImageFile(file string) bool {
	ext := strings.TrimPrefix(path.Ext(file), ".")
	for _, e := range imageTypes {
		if e == ext {
			return true
		}
	}
	return false
}

var extRe = regexp.MustCompile(`^[a-z0-9]{1,10}$`)

// attachExt is the extension an attachment is stored with: from its content for an
// image, else from its name (when it is a plain one and not an image's), else txt
// for text and bin for anything else.
func attachExt(a Attachment) string {
	head, _, _ := a.probe()
	kind := http.DetectContentType(head)
	if ext, ok := imageTypes[kind]; ok {
		return ext
	}
	ext := strings.ToLower(strings.TrimPrefix(path.Ext(attachName(a.Name)), "."))
	if extRe.MatchString(ext) && !IsImageFile("x."+ext) {
		return ext
	}
	if strings.HasPrefix(kind, "text/") {
		return "txt"
	}
	return "bin"
}

// CheckAttachments says what is wrong with a message's attachments, if anything:
// too many, empty, or too big.
func CheckAttachments(list []Attachment) error {
	if len(list) > MaxAttachments {
		return fmt.Errorf("attach at most %d files to a message", MaxAttachments)
	}
	total := 0
	for _, a := range list {
		name := attachName(a.Name)
		head, size, err := a.probe()
		if err != nil {
			return fmt.Errorf("%s could not be read", name)
		}
		_, image := imageTypes[http.DetectContentType(head)]
		switch {
		case size == 0:
			return fmt.Errorf("%s is empty", name)
		case image && size > MaxImageSize:
			return fmt.Errorf("%s is too big (%d MB at most for an image)", name, MaxImageSize>>20)
		case size > MaxAttachmentSize:
			return fmt.Errorf("%s is too big (%s at most)", name, SizeText(MaxAttachmentSize))
		}
		total += len(a.Data)
	}
	if total > MaxAttachmentsTotal {
		return fmt.Errorf("the files are too big together (%d MB at most per message)", MaxAttachmentsTotal>>20)
	}
	return nil
}

// SizeText says a size limit in MB, or GB from 1 GB up.
func SizeText(n int64) string {
	if n >= 1<<30 && n%(1<<30) == 0 {
		return fmt.Sprintf("%d GB", n>>30)
	}
	return fmt.Sprintf("%d MB", n>>20)
}

// attachName makes a file name safe to show and to put on one line of the log.
func attachName(name string) string {
	name = path.Base(strings.ReplaceAll(name, "\\", "/"))
	name = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, name)
	name = strings.TrimSpace(name)
	if r := []rune(name); len(r) > 100 {
		name = string(r[:100])
	}
	if name == "" || name == "." || name == "/" {
		return "image"
	}
	return name
}

// savedAttachment is an attachment written to Unire's data directory.
type savedAttachment struct {
	file string // stored file name: "<id>.<ext>"
	name string // the owner's name for it
	host string // where it is on the host
}

func (a savedAttachment) sandboxPath() string { return AttachmentDir + "/" + a.file }

// storedFile matches a stored attachment's file name.
var (
	storedFile  = regexp.MustCompile(`^[0-9a-f]{12}\.[a-z0-9]{1,10}$`)
	sessionIDRe = regexp.MustCompile(`^[0-9a-f]+$`)
)

// AttachmentPath is where a stored attachment of a session is on the host, or ""
// when the name is not one Unire gave a file (so a request cannot reach elsewhere).
func AttachmentPath(dir, id, file string) string {
	if dir == "" || !storedFile.MatchString(file) || !sessionIDRe.MatchString(id) {
		return ""
	}
	return filepath.Join(dir, id, file)
}

// RemoveAttachments deletes what was saved for a session.
func RemoveAttachments(dir, id string) {
	if dir == "" || !sessionIDRe.MatchString(id) {
		return
	}
	_ = os.RemoveAll(filepath.Join(dir, id))
}

// saveAttachments writes a message's attachments to the session's folder.
func (m *Manager) saveAttachments(sessionID string, list []Attachment) ([]savedAttachment, error) {
	if len(list) == 0 {
		return nil, nil
	}
	if err := CheckAttachments(list); err != nil {
		return nil, err
	}
	root := m.config().Attachments
	if root == "" {
		return nil, errors.New("this Unire cannot keep attachments")
	}
	dir := filepath.Join(root, sessionID)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("could not save the attachments: %w", err)
	}
	var out []savedAttachment
	for _, a := range list {
		s := savedAttachment{file: newID() + "." + attachExt(a), name: attachName(a.Name)}
		s.host = filepath.Join(dir, s.file)
		if err := storeAttachment(a, s.host); err != nil {
			removeSaved(out)
			return nil, fmt.Errorf("could not save the attachments: %w", err)
		}
		out = append(out, s)
	}
	return out, nil
}

// storeAttachment writes an attachment to where it is kept: an upload is moved
// there (copied when it is on another file system), anything else written.
func storeAttachment(a Attachment, to string) error {
	if a.From == "" {
		return os.WriteFile(to, a.Data, 0o600)
	}
	if os.Rename(a.From, to) == nil {
		return nil
	}
	in, err := os.Open(a.From)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(to, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		_ = os.Remove(to)
		return err
	}
	if err := out.Close(); err != nil {
		_ = os.Remove(to)
		return err
	}
	_ = os.Remove(a.From)
	return nil
}

func removeSaved(list []savedAttachment) {
	for _, a := range list {
		_ = os.Remove(a.host)
	}
}

// attachEvent is the log's reference to a message's attachments (see the top of this file).
func attachEvent(message string, list []savedAttachment) string {
	lines := []string{message}
	for _, a := range list {
		lines = append(lines, a.file+" "+a.name)
	}
	return strings.Join(lines, "\n")
}

// attachNote is what the agent is told after the message: where the images are.
func attachNote(list []savedAttachment) string {
	if len(list) == 0 {
		return ""
	}
	var parts []string
	for _, a := range list {
		parts = append(parts, a.sandboxPath()+" ("+a.name+")")
	}
	return "\n\nThe owner attached: " + strings.Join(parts, ", ") + " — open them to look."
}

// attachFiles are the copies to make into the sandbox.
func attachFiles(list []savedAttachment) []agent.File {
	var out []agent.File
	for _, a := range list {
		out = append(out, agent.File{From: a.host, To: a.sandboxPath()})
	}
	return out
}
