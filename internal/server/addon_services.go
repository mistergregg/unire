package server

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"path"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/mistergregg/unire/addons"
	"github.com/mistergregg/unire/internal/safe"
)

// Services of add-ons: containers Unire starts while an add-on is on and its
// settings call for them (addons/settings.go). They run on their own Docker
// network, "unire-addons", which has a route out (a search engine needs one)
// but is not the sandbox network: sandboxes cannot reach a service. Only Unire
// calls it, by name when it runs in a container, else through a port published
// on 127.0.0.1. A container keeps running when Unire restarts; it is replaced
// when what it was made from (image, settings, files) changes, and removed when
// it is no longer wanted.

const (
	addonNetwork   = "unire-addons"
	serviceLabel   = "unire.addon-service"
	maxServiceBlob = 256 << 10 // a file copied into a service
	healthWait     = 2 * time.Minute
)

// Docker and health calls, replaced in tests. stdin may be nil.
var (
	dockerCLI = func(ctx context.Context, stdin []byte, args ...string) (string, error) {
		ctx, cancel := context.WithTimeout(ctx, 15*time.Minute) // the first start pulls the image
		defer cancel()
		cmd := exec.CommandContext(ctx, "docker", args...)
		if stdin != nil {
			cmd.Stdin = bytes.NewReader(stdin)
		}
		out, err := cmd.CombinedOutput()
		return strings.TrimSpace(string(out)), err
	}
	serviceHealthy = func(ctx context.Context, url string) bool {
		ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
		defer cancel()
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
		if err != nil {
			return false
		}
		resp, err := addonHTTP.Do(req)
		if err != nil {
			return false
		}
		resp.Body.Close()
		return resp.StatusCode >= 200 && resp.StatusCode < 300
	}
	serviceInContainer = func() bool { _, err := os.Stat("/.dockerenv"); return err == nil }
	servicePollEvery   = 2 * time.Second
)

// addonHTTP is how Unire calls an add-on's service. It never follows a redirect: a
// service must not be able to send Unire to another address (the owner's network, a
// cloud metadata address, Unire itself) and have what is there handed back.
var addonHTTP = &http.Client{
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

// Defaults for a service that declares no limits, so a bad or careless add-on cannot
// take the whole host: memory, processes and CPU.
const (
	defaultServiceMemory = "512m"
	servicePidsLimit     = "512"
	serviceCPUs          = "2"
)

// Service states, as Settings shows them.
const (
	svcStarting    = "starting"
	svcRunning     = "running"
	svcFailed      = "failed"
	svcUnavailable = "unavailable" // Docker cannot be used
	svcOff         = "off"         // the add-on's settings do not call for it
	svcStopped     = "stopped"     // the add-on is off
)

type serviceState struct {
	State string `json:"state"`
	Error string `json:"error,omitempty"`
	URL   string `json:"-"`
}

type serviceView struct {
	Name string `json:"name"`
	serviceState
}

// addonServices is what is known about running services.
type addonServices struct {
	syncMu sync.Mutex // one sync at a time
	mu     sync.Mutex
	state  map[string]serviceState // by container name
}

func serviceName(addonID, name string) string { return "unire-addon-" + addonID + "-" + name }

func (as *addonServices) set(name string, st serviceState) {
	as.mu.Lock()
	defer as.mu.Unlock()
	if as.state == nil {
		as.state = map[string]serviceState{}
	}
	as.state[name] = st
}

func (as *addonServices) get(name string) (serviceState, bool) {
	as.mu.Lock()
	defer as.mu.Unlock()
	st, ok := as.state[name]
	return st, ok
}

func (as *addonServices) forget(name string) {
	as.mu.Lock()
	defer as.mu.Unlock()
	delete(as.state, name)
}

// serviceViews are the services of a as Settings shows them.
func (s *Server) serviceViews(a addons.Addon, enabled bool) []serviceView {
	out := make([]serviceView, 0, len(a.Services))
	for _, v := range a.Services {
		st := serviceState{State: svcStopped}
		if enabled {
			if !v.When.Matches(func(k string) string { return s.addonValueOf(a, k) }) {
				st.State = svcOff
			} else if got, ok := s.addonSvc.get(serviceName(a.ID, v.Name)); ok {
				st = got
			} else {
				st.State = svcStarting
			}
		}
		out = append(out, serviceView{v.Name, st})
	}
	return out
}

// addonServiceURL is where Unire can call a running service of an add-on.
func (s *Server) addonServiceURL(addonID, name string) (string, bool) {
	st, ok := s.addonSvc.get(serviceName(addonID, name))
	return st.URL, ok && st.State == svcRunning && st.URL != ""
}

// serviceSpec is one container that should exist.
type serviceSpec struct {
	name   string // the container's name
	svc    addons.Service
	args   []string // docker create arguments after the image-independent ones
	files  map[string][]byte
	hash   string
	failed error // the settings or files could not be filled in
}

// desiredServices are the containers the add-ons that are on call for.
func (s *Server) desiredServices() []serviceSpec {
	var out []serviceSpec
	for _, a := range s.enabledAddons() {
		for _, v := range a.Services {
			if !v.When.Matches(func(k string) string { return s.addonValueOf(a, k) }) {
				continue
			}
			sp := serviceSpec{name: serviceName(a.ID, v.Name), svc: v, files: map[string][]byte{}}
			sp.failed = s.fillService(a, &sp)
			out = append(out, sp)
		}
	}
	return out
}

// fillService expands the settings in a service's environment and files and
// works out its hash.
func (s *Server) fillService(a addons.Addon, sp *serviceSpec) error {
	v := sp.svc
	h := sha256.New()
	fmt.Fprintf(h, "%s\n%d\n%s\n%q\n", v.Image, v.Port, v.Memory, v.Command)
	keys := make([]string, 0, len(v.Env))
	for k := range v.Env {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		val, err := s.expandForService(a, v.Env[k])
		if err != nil {
			return err
		}
		sp.args = append(sp.args, "-e", k+"="+val)
		fmt.Fprintf(h, "env %s=%s\n", k, val)
	}
	dsts := make([]string, 0, len(v.Files))
	for d := range v.Files {
		dsts = append(dsts, d)
	}
	sort.Strings(dsts)
	for _, dst := range dsts {
		if a.Files == nil {
			return fmt.Errorf("the add-on has no files")
		}
		st, err := fs.Stat(a.Files, v.Files[dst])
		if err != nil || !st.Mode().IsRegular() {
			return fmt.Errorf("file %s is missing from the add-on", v.Files[dst])
		}
		if st.Size() > maxServiceBlob {
			return fmt.Errorf("file %s is over %d KB", v.Files[dst], maxServiceBlob>>10)
		}
		raw, err := fs.ReadFile(a.Files, v.Files[dst])
		if err != nil {
			return err
		}
		text, err := s.expandForService(a, string(raw))
		if err != nil {
			return fmt.Errorf("%s: %v", v.Files[dst], err)
		}
		sp.files[dst] = []byte(text)
		fmt.Fprintf(h, "file %s\n%s\n", dst, text)
	}
	sp.hash = hex.EncodeToString(h.Sum(nil))
	return nil
}

// startAddonServices brings the services in line with the add-ons that are on
// and their settings, in the background.
func (s *Server) startAddonServices() {
	s.bgWG.Add(1)
	go func() {
		defer s.bgWG.Done()
		// A panic while managing an add-on's containers must not end Unire: the add-on's
		// services show as failed, with the reason, and everything else carries on.
		defer safe.Recover("add-on services", s.failServices)
		s.syncAddonServices(s.bgCtx)
	}()
}

// failServices marks the services of every add-on that is on as failed, after an
// internal error. It must not panic itself.
func (s *Server) failServices(err error) {
	defer func() { _ = recover() }()
	msg := err.Error()
	if len(msg) > 400 {
		msg = msg[:400] + "..."
	}
	for _, a := range s.enabledAddons() {
		for _, v := range a.Services {
			s.addonSvc.set(serviceName(a.ID, v.Name), serviceState{State: svcFailed, Error: msg})
		}
	}
}

// syncAddonServices removes the containers that are no longer wanted and
// starts or replaces the ones that are.
func (s *Server) syncAddonServices(ctx context.Context) {
	s.addonSvc.syncMu.Lock()
	defer s.addonSvc.syncMu.Unlock()
	want := s.desiredServices()

	out, err := dockerCLI(ctx, nil, "ps", "-a", "--filter", "label="+serviceLabel+"=1",
		"--format", `{{.Names}}|{{.State}}|{{.Label "unire.hash"}}`)
	if err != nil {
		for _, sp := range want {
			s.addonSvc.set(sp.name, serviceState{State: svcUnavailable, Error: "Unire cannot use Docker here (is the Docker socket mounted?)"})
		}
		return
	}
	have := map[string][2]string{} // name -> state, hash
	for _, line := range strings.Split(out, "\n") {
		if p := strings.Split(strings.TrimSpace(line), "|"); len(p) == 3 && p[0] != "" {
			have[p[0]] = [2]string{p[1], p[2]}
		}
	}
	wanted := map[string]bool{}
	for _, sp := range want {
		wanted[sp.name] = true
	}
	for name := range have {
		if !wanted[name] {
			_, _ = dockerCLI(ctx, nil, "rm", "-f", name)
			s.addonSvc.forget(name)
		}
	}
	if len(want) == 0 {
		return
	}
	if why := s.ensureAddonNetwork(ctx); why != "" {
		for _, sp := range want {
			s.addonSvc.set(sp.name, serviceState{State: svcUnavailable, Error: why})
		}
		return
	}
	for _, sp := range want {
		if ctx.Err() != nil {
			return
		}
		s.startService(ctx, sp, have[sp.name])
	}
}

func (s *Server) startService(ctx context.Context, sp serviceSpec, have [2]string) {
	fail := func(err error) {
		msg := err.Error()
		if len(msg) > 400 {
			msg = msg[:400] + "..."
		}
		s.addonSvc.set(sp.name, serviceState{State: svcFailed, Error: msg})
	}
	if sp.failed != nil {
		fail(sp.failed)
		return
	}
	s.addonSvc.set(sp.name, serviceState{State: svcStarting})
	switch {
	case have[1] == sp.hash && have[0] == "running":
		// already what is wanted
	case have[1] == sp.hash:
		if out, err := dockerCLI(ctx, nil, "start", sp.name); err != nil {
			fail(fmt.Errorf("could not start %s: %s", sp.name, out))
			return
		}
	default:
		if have[1] != "" || have[0] != "" {
			_, _ = dockerCLI(ctx, nil, "rm", "-f", sp.name)
		}
		if err := s.createService(ctx, sp); err != nil {
			fail(err)
			return
		}
	}
	url, err := s.serviceAddress(ctx, sp)
	if err != nil {
		fail(err)
		return
	}
	s.watchService(sp, url)
}

func (s *Server) createService(ctx context.Context, sp serviceSpec) error {
	args := []string{"create", "--name", sp.name, "--network", addonNetwork, "--restart", "unless-stopped",
		"--label", "unire=1", "--label", serviceLabel + "=1", "--label", "unire.hash=" + sp.hash}
	mem := sp.svc.Memory
	if mem == "" {
		mem = defaultServiceMemory
	}
	args = append(args, "-m", mem, "--pids-limit", servicePidsLimit, "--cpus", serviceCPUs)
	if !serviceInContainer() {
		// Unire is not on the Docker network, so reach the service through a port on this host only.
		args = append(args, "-p", fmt.Sprintf("127.0.0.1::%d", sp.svc.Port))
	}
	args = append(args, sp.args...)
	args = append(args, sp.svc.Image)
	args = append(args, sp.svc.Command...)
	if out, err := dockerCLI(ctx, nil, args...); err != nil {
		return fmt.Errorf("could not create %s: %s", sp.name, lastLines(out, 3))
	}
	dsts := make([]string, 0, len(sp.files))
	for d := range sp.files {
		dsts = append(dsts, d)
	}
	sort.Strings(dsts)
	for _, dst := range dsts {
		var buf bytes.Buffer
		tw := tar.NewWriter(&buf)
		if err := tw.WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: path.Base(dst), Mode: 0o644, Size: int64(len(sp.files[dst]))}); err != nil {
			return err
		}
		if _, err := tw.Write(sp.files[dst]); err != nil {
			return err
		}
		if err := tw.Close(); err != nil {
			return err
		}
		if out, err := dockerCLI(ctx, buf.Bytes(), "cp", "-", sp.name+":"+path.Dir(dst)); err != nil {
			_, _ = dockerCLI(ctx, nil, "rm", "-f", sp.name)
			return fmt.Errorf("could not copy %s into %s: %s", dst, sp.name, lastLines(out, 3))
		}
	}
	if out, err := dockerCLI(ctx, nil, "start", sp.name); err != nil {
		_, _ = dockerCLI(ctx, nil, "rm", "-f", sp.name)
		return fmt.Errorf("could not start %s: %s", sp.name, lastLines(out, 3))
	}
	return nil
}

// serviceAddress is where Unire calls the service.
func (s *Server) serviceAddress(ctx context.Context, sp serviceSpec) (string, error) {
	if serviceInContainer() {
		return fmt.Sprintf("http://%s:%d", sp.name, sp.svc.Port), nil
	}
	out, err := dockerCLI(ctx, nil, "port", sp.name, fmt.Sprintf("%d/tcp", sp.svc.Port))
	if err != nil {
		return "", fmt.Errorf("could not find the port of %s: %s", sp.name, lastLines(out, 2))
	}
	line := strings.TrimSpace(strings.Split(out, "\n")[0])
	if i := strings.LastIndex(line, ":"); i >= 0 {
		return "http://127.0.0.1" + line[i:], nil
	}
	return "", fmt.Errorf("unexpected port answer from docker: %q", line)
}

// watchService marks the service running once it answers its health path (at
// once when it has none), or failed if it does not within healthWait.
func (s *Server) watchService(sp serviceSpec, url string) {
	if sp.svc.Health == "" {
		s.addonSvc.set(sp.name, serviceState{State: svcRunning, URL: url})
		return
	}
	s.addonSvc.set(sp.name, serviceState{State: svcStarting, URL: url})
	s.bgWG.Add(1)
	go func() {
		defer s.bgWG.Done()
		defer safe.Recover("add-on service health check", func(err error) {
			s.addonSvc.set(sp.name, serviceState{State: svcFailed, Error: err.Error()})
		})
		deadline := time.Now().Add(healthWait)
		for {
			if serviceHealthy(s.bgCtx, url+sp.svc.Health) {
				s.addonSvc.set(sp.name, serviceState{State: svcRunning, URL: url})
				return
			}
			if s.bgCtx.Err() != nil {
				return
			}
			if time.Now().After(deadline) {
				s.addonSvc.set(sp.name, serviceState{State: svcFailed, Error: "it did not answer " + sp.svc.Health + " within " + healthWait.String()})
				return
			}
			select {
			case <-s.bgCtx.Done():
				return
			case <-time.After(servicePollEvery):
			}
		}
	}()
}

// ensureAddonNetwork makes the network services run on and joins Unire to it
// when Unire runs in a container. It returns why it cannot, or "".
func (s *Server) ensureAddonNetwork(ctx context.Context) string {
	if _, err := dockerCLI(ctx, nil, "network", "inspect", addonNetwork); err != nil {
		if out, err := dockerCLI(ctx, nil, "network", "create", "--label", "unire=1", addonNetwork); err != nil {
			return "could not create the " + addonNetwork + " network: " + lastLines(out, 2)
		}
	}
	if !serviceInContainer() {
		return ""
	}
	self := os.Getenv("UNIRE_CONTAINER_NAME")
	if self == "" {
		self, _ = os.Hostname()
	}
	if out, err := dockerCLI(ctx, nil, "network", "connect", addonNetwork, self); err != nil && !strings.Contains(out, "already exists") {
		return "could not join the " + addonNetwork + " network (set UNIRE_CONTAINER_NAME to this container's name): " + lastLines(out, 2)
	}
	return ""
}

// lastLines is the last n lines of docker's output, which is where the reason is.
func lastLines(s string, n int) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, " ")
}
