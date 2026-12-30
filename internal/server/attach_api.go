package server

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/mistergregg/unire/internal/sessions"
)

// Files the owner attaches to a message come base64-encoded in its JSON body, or,
// as the page sends anything but an image, uploaded on their own first (POST
// /api/uploads, streamed to disk) and named in the message by the id the upload
// got. They are checked, saved to the data directory and handed to the agent by
// the session manager (see sessions/attach.go); the log keeps only a reference.

// maxMessageBody is the largest body a message may have: the most the files may
// weigh together, base64-encoded (with each one's padding and data: URL prefix),
// and the text.
const maxMessageBody = sessions.MaxAttachmentsTotal/3*4 + sessions.MaxAttachments*256 + 1<<20

// imageIn is an attached file as the page sends it.
type imageIn struct {
	Name   string `json:"name"`
	Data   string `json:"data"`   // base64, optionally as a data: URL
	Upload string `json:"upload"` // or: the id of a file uploaded before
}

// uploadKeep is how long an upload no message took stays before it is deleted.
const uploadKeep = 24 * time.Hour

var uploadID = regexp.MustCompile(`^[0-9a-f]{32}$`)

// uploadsDir holds uploads until a message takes them. It is inside the
// attachments folder (so a message can move an upload into place), under a name
// no session id has.
func (s *Server) uploadsDir() string { return filepath.Join(s.attachmentsDir(), "uploads") }

// uploadPath is where an upload is, or "" for an id Unire did not give.
func (s *Server) uploadPath(id string) string {
	if !uploadID.MatchString(id) {
		return ""
	}
	return filepath.Join(s.uploadsDir(), id)
}

// upload takes a file to attach to a message, as the raw body (its name in
// ?name=), and writes it to disk as it arrives, so its size costs no memory.
func (s *Server) upload(w http.ResponseWriter, r *http.Request) {
	name := r.URL.Query().Get("name")
	tooBig := fmt.Sprintf("%s is too big (%s at most)", name, sessions.SizeText(sessions.MaxAttachmentSize))
	if r.ContentLength > sessions.MaxAttachmentSize {
		writeErr(w, http.StatusRequestEntityTooLarge, tooBig)
		return
	}
	dir := s.uploadsDir()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		serverError(w)
		return
	}
	sweepUploads(dir, time.Now())
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	id := hex.EncodeToString(b)
	p := filepath.Join(dir, id)
	f, err := os.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		serverError(w)
		return
	}
	n, err := io.Copy(f, http.MaxBytesReader(w, r.Body, sessions.MaxAttachmentSize))
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		_ = os.Remove(p)
		var mb *http.MaxBytesError
		if errors.As(err, &mb) {
			writeErr(w, http.StatusRequestEntityTooLarge, tooBig)
		} else {
			writeErr(w, http.StatusBadRequest, "the upload of "+name+" did not finish")
		}
		return
	}
	if err := sessions.CheckAttachments([]sessions.Attachment{{Name: name, From: p}}); err != nil {
		_ = os.Remove(p)
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"upload": id, "name": name, "size": n})
}

// deleteUpload drops an upload the owner took off a message before sending it.
func (s *Server) deleteUpload(w http.ResponseWriter, r *http.Request) {
	if p := s.uploadPath(r.PathValue("id")); p != "" {
		_ = os.Remove(p)
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// sweepUploads deletes uploads older than uploadKeep: ones no message took.
func sweepUploads(dir string, now time.Time) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, e := range entries {
		if info, err := e.Info(); err == nil && info.Mode().IsRegular() && now.Sub(info.ModTime()) > uploadKeep {
			_ = os.Remove(filepath.Join(dir, e.Name()))
		}
	}
}

// readMessage reads the JSON body of a message that may carry images.
func readMessage(w http.ResponseWriter, r *http.Request, v any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, maxMessageBody)
	if err := json.NewDecoder(r.Body).Decode(v); err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			writeErr(w, http.StatusRequestEntityTooLarge, fmt.Sprintf("attach at most %d files, %d MB each and %d MB together", sessions.MaxAttachments, sessions.MaxAttachmentSize>>20, sessions.MaxAttachmentsTotal>>20))
		} else {
			writeErr(w, http.StatusBadRequest, "invalid request body")
		}
		return false
	}
	return true
}

// decodeImages turns the files the page sent into attachments, and checks them.
func (s *Server) decodeImages(in []imageIn) ([]sessions.Attachment, error) {
	if len(in) > sessions.MaxAttachments {
		return nil, fmt.Errorf("attach at most %d files to a message", sessions.MaxAttachments)
	}
	var out []sessions.Attachment
	for _, im := range in {
		if im.Upload != "" {
			p := s.uploadPath(im.Upload)
			if p == "" {
				return nil, fmt.Errorf("%s could not be read", im.Name)
			}
			if _, err := os.Stat(p); err != nil {
				return nil, fmt.Errorf("%s is no longer uploaded: attach it again", im.Name)
			}
			out = append(out, sessions.Attachment{Name: im.Name, From: p})
			continue
		}
		data := im.Data
		if strings.HasPrefix(data, "data:") {
			_, data, _ = strings.Cut(data, ",")
		}
		b, err := base64.StdEncoding.DecodeString(data)
		if err != nil {
			return nil, fmt.Errorf("%s could not be read", im.Name)
		}
		out = append(out, sessions.Attachment{Name: im.Name, Data: b})
	}
	if err := sessions.CheckAttachments(out); err != nil {
		return nil, err
	}
	return out, nil
}

// attachmentsDir holds what owners attached, a folder per session.
func (s *Server) attachmentsDir() string { return filepath.Join(s.dataDir, "attachments") }

// getAttachment serves a file attached to a message of a session.
func (s *Server) getAttachment(w http.ResponseWriter, r *http.Request) {
	x, ok := s.lookupSession(w, r)
	if !ok {
		return
	}
	p := sessions.AttachmentPath(s.attachmentsDir(), x.ID, r.PathValue("file"))
	if p == "" {
		writeErr(w, http.StatusNotFound, "no such attachment")
		return
	}
	// An attachment never changes, so the page may keep it.
	w.Header().Set("Cache-Control", "private, max-age=86400, immutable")
	if !sessions.IsImageFile(p) {
		// Anything but an image is only ever downloaded: served as the page's own
		// origin, an HTML or SVG file could otherwise run in it.
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("Content-Disposition", `attachment; filename="`+filepath.Base(p)+`"`)
		w.Header().Set("Content-Security-Policy", "sandbox")
		f, err := os.Open(p)
		if err != nil {
			writeErr(w, http.StatusNotFound, "no such attachment")
			return
		}
		defer f.Close()
		_, _ = io.Copy(w, f)
		return
	}
	http.ServeFile(w, r, p)
}
