package server

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/mistergregg/unire/addons"
)

// Cleaning up: each source update leaves its earlier download under
// <data>/addon-sources, and each new mix of add-ons (or a source update that
// changes their files) leaves an image unire-sandbox-addons:<set>. Clean up
// keeps what is in use and the two before it, and deletes the rest.

// keepPrevious is how many earlier versions are kept besides the one in use.
const keepPrevious = 2

// addonImage is one tag of an add-on image.
type addonImage struct {
	Tag     string // <set> or <set>-<build>
	Created time.Time
}

var (
	dockerAddonImages = func(ctx context.Context) ([]addonImage, error) {
		out, err := exec.CommandContext(ctx, "docker", "image", "ls", addonRepo, "--format", "{{.Tag}}\t{{.CreatedAt}}").Output()
		if err != nil {
			return nil, err
		}
		var list []addonImage
		sc := bufio.NewScanner(bytes.NewReader(out))
		for sc.Scan() {
			tag, created, ok := strings.Cut(sc.Text(), "\t")
			if !ok || tag == "" || tag == "<none>" {
				continue
			}
			t, _ := time.Parse("2006-01-02 15:04:05 -0700 MST", created)
			list = append(list, addonImage{Tag: tag, Created: t})
		}
		return list, sc.Err()
	}
	dockerRemoveImage = func(ctx context.Context, ref string) error {
		out, err := exec.CommandContext(ctx, "docker", "image", "rm", ref).CombinedOutput()
		if err != nil {
			return fmt.Errorf("%v: %s", err, strings.TrimSpace(string(out)))
		}
		return nil
	}
	// dockerImagesBytes is the disk space all images use (docker system df).
	dockerImagesBytes = func(ctx context.Context) (int64, error) {
		out, err := exec.CommandContext(ctx, "docker", "system", "df", "--format", "{{.Type}}\t{{.Size}}").Output()
		if err != nil {
			return 0, err
		}
		for _, line := range strings.Split(string(out), "\n") {
			if typ, size, ok := strings.Cut(line, "\t"); ok && typ == "Images" {
				return parseDockerSize(size)
			}
		}
		return 0, fmt.Errorf("docker system df did not list images")
	}
)

// parseDockerSize reads sizes as docker prints them: "1.23GB", "512kB", "0B".
func parseDockerSize(s string) (int64, error) {
	s = strings.TrimSpace(s)
	units := []struct {
		suffix string
		mult   float64
	}{{"TB", 1e12}, {"GB", 1e9}, {"MB", 1e6}, {"kB", 1e3}, {"KB", 1e3}, {"B", 1}}
	for _, u := range units {
		if strings.HasSuffix(s, u.suffix) {
			n, err := strconv.ParseFloat(strings.TrimSuffix(s, u.suffix), 64)
			if err != nil {
				return 0, err
			}
			return int64(n * u.mult), nil
		}
	}
	return 0, fmt.Errorf("unknown size %q", s)
}

// formatBytes writes a size the way docker does (1000-based).
func formatBytes(n int64) string {
	switch {
	case n >= 1e9:
		return fmt.Sprintf("%.1f GB", float64(n)/1e9)
	case n >= 1e6:
		return fmt.Sprintf("%.0f MB", float64(n)/1e6)
	case n >= 1e3:
		return fmt.Sprintf("%.0f kB", float64(n)/1e3)
	}
	return fmt.Sprintf("%d B", n)
}

// cleanupResult is what Clean up did.
type cleanupResult struct {
	Freed     int64  `json:"freed"`
	Downloads int    `json:"downloads"`     // old source downloads deleted
	DownBytes int64  `json:"downloadBytes"` // and their size
	Images    int    `json:"images"`        // old add-on images deleted
	ImgBytes  int64  `json:"imageBytes"`    // disk space that freed (measured)
	Skipped   int    `json:"skipped"`       // images Docker would not delete (in use)
	Message   string `json:"message"`
}

func (s *Server) cleanupAddons(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Minute)
	defer cancel()
	addonSourcesMu.Lock() // no source changes while its folders are looked at
	res := cleanupResult{}
	res.Downloads, res.DownBytes = s.cleanupDownloads()
	addonSourcesMu.Unlock()
	var err error
	res.Images, res.ImgBytes, res.Skipped, err = s.cleanupImages(ctx)
	res.Freed = res.DownBytes + res.ImgBytes
	res.Message = cleanupMessage(res, err)
	writeJSON(w, http.StatusOK, res)
}

func cleanupMessage(res cleanupResult, imgErr error) string {
	var parts []string
	if res.Images > 0 {
		parts = append(parts, plural(res.Images, "1 old add-on image", "%d old add-on images")+" ("+formatBytes(res.ImgBytes)+")")
	}
	if res.Downloads > 0 {
		parts = append(parts, plural(res.Downloads, "1 old download", "%d old downloads")+" ("+formatBytes(res.DownBytes)+")")
	}
	msg := "Nothing to clean up."
	if len(parts) > 0 {
		msg = "Freed " + formatBytes(res.Freed) + ": deleted " + strings.Join(parts, " and ") + "."
	}
	if res.Skipped > 0 {
		msg += " " + plural(res.Skipped, "1 image in use by a running chat was kept", "%d images in use by a running chat were kept") + "; clean up again later."
	}
	if imgErr != nil {
		msg += " Images were not checked: " + imgErr.Error() + "."
	}
	return msg
}

// cleanupDownloads deletes, under <data>/addon-sources: for each source, the
// downloads older than the one in use and the keepPrevious before it; the
// downloads of sources no longer in the list; and fetches that never finished.
func (s *Server) cleanupDownloads() (removed int, freed int64) {
	root := s.addonSourcesDir()
	entries, err := os.ReadDir(root)
	if err != nil {
		return 0, 0
	}
	type version struct {
		name string
		mod  time.Time
	}
	bySource := map[string][]version{} // prefix -> versions
	keep := map[string]bool{}
	prefixes := []string{}
	for _, src := range s.addonSources() {
		p := s.sourcePrefix(src)
		prefixes = append(prefixes, p)
		if src.SHA != "" {
			keep[filepath.Base(s.sourceDir(src))] = true
		}
	}
	// Longest prefix first, so owner/a-b is not taken for a version of owner/a.
	sort.Slice(prefixes, func(i, j int) bool { return len(prefixes[i]) > len(prefixes[j]) })
	var drop []string
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		name := e.Name()
		info, err := e.Info()
		if err != nil {
			continue
		}
		if strings.HasPrefix(name, ".fetch-") {
			if time.Since(info.ModTime()) > time.Hour { // a fetch that never finished
				drop = append(drop, name)
			}
			continue
		}
		owner := ""
		for _, p := range prefixes {
			if rest, ok := strings.CutPrefix(name, p); ok && rest != "" && !strings.Contains(rest, "-") {
				owner = p
				break
			}
		}
		if owner == "" {
			drop = append(drop, name) // a source that was removed
			continue
		}
		if !keep[name] {
			bySource[owner] = append(bySource[owner], version{name, info.ModTime()})
		}
	}
	for _, vs := range bySource {
		sort.Slice(vs, func(i, j int) bool { return vs[i].mod.After(vs[j].mod) })
		for i, v := range vs {
			if i >= keepPrevious {
				drop = append(drop, v.name)
			}
		}
	}
	for _, name := range drop {
		dir := filepath.Join(root, name)
		size := dirSize(dir)
		if err := os.RemoveAll(dir); err != nil {
			continue
		}
		s.sources.forget(dir)
		removed++
		freed += size
	}
	return removed, freed
}

// sourcePrefix is the start of the folder names of src's downloads.
func (s *Server) sourcePrefix(src addonSource) string {
	return safeName(src.ServerID+"-"+strings.ReplaceAll(src.Repo, "/", "__")) + "-"
}

func dirSize(dir string) int64 {
	var n int64
	_ = filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
		if err == nil && d.Type().IsRegular() {
			if info, err := d.Info(); err == nil {
				n += info.Size()
			}
		}
		return nil
	})
	return n
}

// cleanupImages deletes the add-on images of sets other than the one for the
// add-ons that are on and the keepPrevious newest others. Docker refuses to
// delete an image a running sandbox uses; those are counted as skipped. The
// space freed is measured, since the images share most of their layers.
func (s *Server) cleanupImages(ctx context.Context) (removed int, freed int64, skipped int, err error) {
	images, err := dockerAddonImages(ctx)
	if err != nil {
		return 0, 0, 0, fmt.Errorf("could not list them (is Docker reachable?)")
	}
	current := ""
	if on := addons.Installed(s.enabledAddons()); len(on) > 0 {
		if _, ch, err := addons.Context(on); err == nil {
			current = addonSetKey(s.sandbox().Image, ch)
		}
	}
	newest := map[string]time.Time{}
	for _, im := range images {
		set, _, _ := strings.Cut(im.Tag, "-")
		if im.Created.After(newest[set]) {
			newest[set] = im.Created
		}
	}
	others := []string{}
	for set := range newest {
		if set != current {
			others = append(others, set)
		}
	}
	sort.Slice(others, func(i, j int) bool { return newest[others[i]].After(newest[others[j]]) })
	keep := map[string]bool{current: true}
	for i, set := range others {
		if i < keepPrevious {
			keep[set] = true
		}
	}
	before, sizeErr := dockerImagesBytes(ctx)
	failed := map[string]bool{} // sets with a tag Docker would not delete
	tried := map[string]bool{}
	for _, im := range images {
		set, _, _ := strings.Cut(im.Tag, "-")
		if keep[set] {
			continue
		}
		tried[set] = true
		if err := dockerRemoveImage(ctx, addonRepo+":"+im.Tag); err != nil {
			failed[set] = true
		}
	}
	skipped = len(failed)
	removed = len(tried) - skipped
	if sizeErr == nil && removed > 0 {
		if after, err := dockerImagesBytes(ctx); err == nil && after < before {
			freed = before - after
		}
	}
	return removed, freed, skipped, nil
}
