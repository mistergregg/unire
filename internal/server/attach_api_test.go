package server

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/mistergregg/unire/internal/sessions"
)

// attachedPaths finds the attachments a message names.
var attachedPaths = regexp.MustCompile(regexp.QuoteMeta(sessions.AttachmentDir) + `/[0-9a-f]+\.(png|jpg|gif|webp)`)

// Enough of each format for its type to be recognised.
var (
	pngData  = append([]byte("\x89PNG\r\n\x1a\n"), make([]byte, 64)...)
	jpegData = append([]byte("\xff\xd8\xff\xe0"), make([]byte, 64)...)
	gifData  = append([]byte("GIF89a"), make([]byte, 64)...)
	webpData = append([]byte("RIFF\x00\x00\x00\x00WEBPVP8 "), make([]byte, 64)...)
)

func image(name string, data []byte) map[string]any {
	return map[string]any{"name": name, "data": base64.StdEncoding.EncodeToString(data)}
}

func TestAttachedFilesAreChecked(t *testing.T) {
	e := newEnv(t)
	base := withServer(t, e, "tok")
	many := []any{}
	for i := 0; i < sessions.MaxAttachments+1; i++ {
		many = append(many, image("a.png", pngData))
	}
	big := append(append([]byte(nil), pngData...), make([]byte, sessions.MaxImageSize)...)
	for _, c := range []struct {
		name   string
		images []any
		want   string
	}{
		{"too big", []any{image("huge.png", big)}, "huge.png is too big"},
		{"too many", many, "at most 5 files"},
		{"not base64", []any{map[string]any{"name": "x.png", "data": "%%%"}}, "could not be read"},
		{"empty", []any{image("x.png", nil)}, "is empty"},
	} {
		code, raw := e.do("POST", "/api/sessions", map[string]any{"agent": "claude", "prompt": "look", "repos": []any{repoRef(base, "greg/api")}, "images": c.images})
		if code != http.StatusBadRequest || !strings.Contains(raw, c.want) {
			t.Errorf("%s: start = %d %s, want 400 with %q", c.name, code, raw, c.want)
		}
	}
	// A body bigger than the most a message may carry is refused before it is read.
	huge := strings.Repeat("A", maxMessageBody+1)
	if code, _ := e.do("POST", "/api/sessions", map[string]any{"prompt": "x", "images": []any{map[string]any{"name": "x.png", "data": huge}}}); code != http.StatusRequestEntityTooLarge {
		t.Errorf("an oversized body = %d, want 413", code)
	}
	// Every accepted format, at the limit of how many.
	ok := []any{image("a.png", pngData), image("b.jpg", jpegData), image("c.gif", gifData), image("d.webp", webpData), image("e.png", pngData)}
	if code, raw := e.do("POST", "/api/sessions", map[string]any{"agent": "claude", "prompt": "look", "repos": []any{repoRef(base, "greg/api")}, "images": ok}); code != http.StatusCreated {
		t.Errorf("five good images = %d %s", code, raw)
	}
}

// waitCopied waits until a file named like suffix has been copied into the sandbox,
// and then a moment for the message that names it to be handed to the agent (which
// reads it once the test lets it go on).
func (e *env) waitCopied(suffix string) {
	e.t.Helper()
	for i := 0; i < 300; i++ {
		e.box.mu.Lock()
		found := false
		for p := range e.box.files {
			found = found || strings.HasSuffix(p, suffix)
		}
		e.box.mu.Unlock()
		if found {
			time.Sleep(100 * time.Millisecond)
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	e.t.Fatalf("no %s file was copied into the sandbox", suffix)
}

func TestAttachedImagesReachTheAgentInEveryKindOfMessage(t *testing.T) {
	e := newEnv(t)
	base := withServer(t, e, "tok")
	e.box.mu.Lock()
	e.box.block = make(chan struct{})
	e.box.mu.Unlock()

	// The first message.
	code, first := e.launch(base, map[string]any{"prompt": "what is wrong here?", "images": []any{image("screen shot.png", pngData)}})
	if code != http.StatusCreated {
		t.Fatalf("launch = %d %v", code, first)
	}
	id := first["id"].(string)
	if first["prompt"] != "what is wrong here?" {
		t.Errorf("the owner's words are kept as written: %q", first["prompt"])
	}
	e.waitStatus(id, "running")

	// A message while the agent works.
	code, raw := e.do("POST", "/api/sessions/"+id+"/steer", map[string]any{"text": "and this one", "images": []any{image("b.jpg", jpegData)}})
	if code != http.StatusOK {
		t.Fatalf("steer = %d %s", code, raw)
	}
	var steer map[string]string
	json.Unmarshal([]byte(raw), &steer)
	e.waitCopied(".jpg")
	e.box.mu.Lock()
	close(e.box.block)
	e.box.block = nil
	e.box.mu.Unlock()
	e.waitStatus(id, "done")

	// A reply.
	code, second := replyTo(e, id, map[string]any{"prompt": "now this", "images": []any{image("c.webp", webpData)}})
	if code != http.StatusCreated {
		t.Fatalf("reply = %d %v", code, second)
	}
	id2 := second["id"].(string)
	e.waitStatus(id2, "done")

	e.box.mu.Lock()
	told := append([]string(nil), e.box.prompts...)
	files := map[string][]byte{}
	for k, v := range e.box.files {
		files[k] = v
	}
	unready := append([]string(nil), e.box.unready...)
	e.box.mu.Unlock()

	// Each message named its image, and the image was in the sandbox before the agent read it.
	want := map[string][]byte{"what is wrong here?": pngData, "and this one": jpegData, "now this": webpData}
	for words, data := range want {
		found := false
		for _, p := range told {
			if !strings.Contains(p, words) {
				continue
			}
			found = true
			paths := attachedPaths.FindAllString(p, -1)
			if len(paths) != 1 || !strings.Contains(p, "The owner attached: "+paths[0]) {
				t.Errorf("the message %q should name its one image: %q", words, p)
				continue
			}
			if string(files[paths[0]]) != string(data) {
				t.Errorf("%s was not copied into the sandbox", paths[0])
			}
		}
		if !found {
			t.Errorf("the agent was never told %q: %q", words, told)
		}
	}
	if len(unready) > 0 {
		t.Errorf("messages named images before they were in the sandbox: %v", unready)
	}

	// The log keeps a reference, not the image, and the message as the owner wrote it.
	_, logs := e.do("GET", "/api/sessions/"+id+"/logs", nil)
	var res struct {
		Events []struct{ Kind, Text string }
	}
	json.Unmarshal([]byte(logs), &res)
	var attach []string
	for _, ev := range res.Events {
		switch ev.Kind {
		case "attach":
			attach = append(attach, ev.Text)
		case "steer":
			if ev.Text != steer["id"]+"\nnext\nand this one" {
				t.Errorf("a steer event is unchanged: %q", ev.Text)
			}
		}
	}
	file := regexp.MustCompile(`^[0-9a-f]{12}\.(png|jpg)`)
	if len(attach) != 2 || !strings.HasPrefix(attach[0], "\n") || !strings.HasSuffix(attach[0], " screen shot.png") ||
		!strings.HasPrefix(attach[1], steer["id"]+"\n") || !strings.HasSuffix(attach[1], " b.jpg") {
		t.Fatalf("attach events = %q", attach)
	}
	if strings.Contains(logs, base64.StdEncoding.EncodeToString(pngData)[:20]) {
		t.Error("the image itself must not be in the log")
	}

	// The page can show it.
	name, _, _ := strings.Cut(strings.TrimPrefix(attach[0], "\n"), " ")
	if !file.MatchString(name) {
		t.Fatalf("stored file name %q", name)
	}
	resp, err := e.c.Get(e.ts.URL + "/api/sessions/" + id + "/attachments/" + name)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != "image/png" {
		t.Errorf("attachment = %d %s", resp.StatusCode, resp.Header.Get("Content-Type"))
	}
	for _, bad := range []string{"..%2F..%2Fstore.db", "x.png", name + ".txt"} {
		if code, _ := e.do("GET", "/api/sessions/"+id+"/attachments/"+bad, nil); code != http.StatusNotFound {
			t.Errorf("attachment %q = %d, want 404", bad, code)
		}
	}
	if code, _ := e.do("GET", "/api/sessions/"+id2+"/attachments/"+name, nil); code != http.StatusNotFound {
		t.Errorf("another session's attachment = %d, want 404", code)
	}

	// Deleting the session deletes what was attached to it.
	dir := filepath.Join(e.dir, "attachments", id)
	if _, err := os.Stat(dir); err != nil {
		t.Fatalf("attachments are kept in the data directory: %v", err)
	}
	for _, s := range []string{id2, id} {
		if code, raw := e.do("DELETE", "/api/sessions/"+s, nil); code != http.StatusOK {
			t.Fatalf("delete = %d %s", code, raw)
		}
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Errorf("attachments left after delete: %v", err)
	}
}

func TestAnAttachedFileIsOnlyEverDownloaded(t *testing.T) {
	e := newEnv(t)
	base := withServer(t, e, "tok")
	html := []byte("<html><script>alert(1)</script></html>")
	code, first := e.launch(base, map[string]any{"prompt": "see the page", "images": []any{image("page.html", html), image("server.log", []byte("boom\n"))}})
	if code != http.StatusCreated {
		t.Fatalf("launch = %d %v", code, first)
	}
	id := first["id"].(string)
	e.waitStatus(id, "done")
	told := e.sentToAgent()
	paths := regexp.MustCompile(regexp.QuoteMeta(sessions.AttachmentDir)+`/[0-9a-f]{12}\.(html|log)`).FindAllString(told, -1)
	if len(paths) != 2 {
		t.Fatalf("the agent should be told about both files: %q", told)
	}
	e.box.mu.Lock()
	got := string(e.box.files[paths[0]])
	e.box.mu.Unlock()
	if got != string(html) {
		t.Errorf("%s was not copied into the sandbox: %q", paths[0], got)
	}
	resp, err := e.c.Get(e.ts.URL + "/api/sessions/" + id + "/attachments/" + filepath.Base(paths[0]))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != "application/octet-stream" ||
		!strings.HasPrefix(resp.Header.Get("Content-Disposition"), "attachment") {
		t.Errorf("a non-image file must be served as a download: %d %v", resp.StatusCode, resp.Header)
	}
}

func TestMessageBodyFitsTheLargestFiles(t *testing.T) {
	// The most a message may carry, as the page sends it (data: URLs), must fit
	// in the body the server reads.
	part := append([]byte("PK\x03\x04"), make([]byte, sessions.MaxAttachmentsTotal/2-4)...)
	in := []imageIn{}
	body := 0
	for range 2 {
		data := "data:application/x-zip-compressed;base64," + base64.StdEncoding.EncodeToString(part)
		in = append(in, imageIn{Name: "repo.zip", Data: data})
		body += len(data)
	}
	if body > maxMessageBody-(1<<20) {
		t.Errorf("%d bytes of files leave no room for the text in %d", body, maxMessageBody)
	}
	if _, err := (&Server{}).decodeImages(in); err != nil {
		t.Errorf("files at the total limit: %v", err)
	}
}

// upload sends a file the way the page does before a message names it.
func (e *env) upload(name string, data []byte) (int, map[string]any) {
	e.t.Helper()
	req, _ := http.NewRequest("POST", e.ts.URL+"/api/uploads?name="+url.QueryEscape(name), bytes.NewReader(data))
	req.Header.Set("Content-Type", "application/octet-stream")
	req.Header.Set("X-Requested-With", "unire")
	resp, err := e.c.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer resp.Body.Close()
	var res map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&res)
	return resp.StatusCode, res
}

func TestAnUploadedFileReachesTheAgent(t *testing.T) {
	e := newEnv(t)
	base := withServer(t, e, "tok")
	zip := []byte("PK\x03\x04 the project")
	code, up := e.upload("project.zip", zip)
	if code != http.StatusOK || up["upload"] == nil {
		t.Fatalf("upload = %d %v", code, up)
	}
	code, first := e.launch(base, map[string]any{"prompt": "go through it", "images": []any{map[string]any{"name": "project.zip", "upload": up["upload"]}}})
	if code != http.StatusCreated {
		t.Fatalf("launch = %d %v", code, first)
	}
	e.waitStatus(first["id"].(string), "done")

	e.box.mu.Lock()
	var copied string
	for p, b := range e.box.files {
		if strings.HasSuffix(p, ".zip") && string(b) == string(zip) {
			copied = p
		}
	}
	told := strings.Join(e.box.prompts, "\n")
	e.box.mu.Unlock()
	if copied == "" || !strings.Contains(told, copied+" (project.zip)") {
		t.Errorf("the zip was not given to the agent: copied %q, told %q", copied, told)
	}
	// The upload was moved to the chat's attachments, so it is not left behind.
	if left, _ := os.ReadDir(e.srv.uploadsDir()); len(left) != 0 {
		t.Errorf("uploads left behind: %v", left)
	}
	// A message cannot take the same upload twice.
	code, raw := e.do("POST", "/api/sessions", map[string]any{"agent": "claude", "prompt": "again", "repos": []any{repoRef(base, "greg/api")}, "images": []any{map[string]any{"name": "project.zip", "upload": up["upload"]}}})
	if code != http.StatusBadRequest || !strings.Contains(raw, "no longer uploaded") {
		t.Errorf("a used upload = %d %s", code, raw)
	}
}

func TestUploadsAreChecked(t *testing.T) {
	e := newEnv(t)
	e.setup()
	if code, res := e.upload("empty.zip", nil); code != http.StatusBadRequest || !strings.Contains(fmt.Sprint(res["error"]), "is empty") {
		t.Errorf("an empty file = %d %v", code, res)
	}
	big := append(append([]byte(nil), pngData...), make([]byte, sessions.MaxImageSize)...)
	if code, res := e.upload("big.png", big); code != http.StatusBadRequest || !strings.Contains(fmt.Sprint(res["error"]), "for an image") {
		t.Errorf("a big image = %d %v", code, res)
	}
	// A file said to be bigger than the limit is refused before it is read.
	req := httptest.NewRequest("POST", "/api/uploads?name=huge.zip", strings.NewReader("PK"))
	req.ContentLength = sessions.MaxAttachmentSize + 1
	w := httptest.NewRecorder()
	e.srv.upload(w, req)
	if w.Code != http.StatusRequestEntityTooLarge || !strings.Contains(w.Body.String(), "1 GB at most") {
		t.Errorf("a huge file = %d %s", w.Code, w.Body)
	}
	// Uploads need the page's header like any other change.
	req, _ = http.NewRequest("POST", e.ts.URL+"/api/uploads?name=x.zip", strings.NewReader("PK"))
	if resp, err := e.c.Do(req); err != nil || resp.StatusCode != http.StatusForbidden {
		t.Errorf("an upload without the header = %v %v", resp, err)
	}
	if left, _ := os.ReadDir(e.srv.uploadsDir()); len(left) != 0 {
		t.Errorf("refused uploads left behind: %v", left)
	}
	// A message can only name an upload Unire made.
	for _, id := range []string{"../../etc/passwd", "0123456789abcdef0123456789abcdef"} {
		if _, err := e.srv.decodeImages([]imageIn{{Name: "x.zip", Upload: id}}); err == nil {
			t.Errorf("upload %q accepted", id)
		}
	}
	// Taking a file off a message deletes its upload.
	_, up := e.upload("notes.txt", []byte("some notes"))
	id, _ := up["upload"].(string)
	if code, raw := e.do("DELETE", "/api/uploads/"+id, nil); code != http.StatusOK {
		t.Errorf("delete = %d %s", code, raw)
	}
	if _, err := os.Stat(e.srv.uploadPath(id)); !os.IsNotExist(err) {
		t.Errorf("the upload is still there: %v", err)
	}
}

func TestOldUploadsAreSwept(t *testing.T) {
	dir := t.TempDir()
	now := time.Now()
	for name, age := range map[string]time.Duration{"old": uploadKeep + time.Minute, "new": time.Minute} {
		p := filepath.Join(dir, name)
		os.WriteFile(p, []byte("x"), 0o600)
		os.Chtimes(p, now.Add(-age), now.Add(-age))
	}
	sweepUploads(dir, now)
	if _, err := os.Stat(filepath.Join(dir, "old")); !os.IsNotExist(err) {
		t.Errorf("an old upload was kept")
	}
	if _, err := os.Stat(filepath.Join(dir, "new")); err != nil {
		t.Errorf("a fresh upload was deleted: %v", err)
	}
}
