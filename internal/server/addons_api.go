package server

import (
	"fmt"
	"log"
	"net/http"
	"strings"
	"sync"

	"github.com/mistergregg/unire/addons"
	"github.com/mistergregg/unire/internal/runner"
	"github.com/mistergregg/unire/internal/workflow"
)

// Add-ons are optional tool sets for the sandbox (see package addons). The ones
// turned on are kept as a comma-separated list in the "addons" setting.

// enabledAddons are the add-ons that are on, from the catalog.
func (s *Server) enabledAddons() []addons.Addon {
	v, _, _ := s.store.Setting("addons")
	list, _ := s.addonCatalog()
	on := addons.Pick(list, strings.Split(v, ","))
	for i := range on {
		on[i].BuildValues = s.addonBuildValues(on[i])
	}
	return on
}

// addonBuildValues are the values of the add-on's build settings that have one.
func (s *Server) addonBuildValues(a addons.Addon) map[string]string {
	var out map[string]string
	for _, st := range a.Settings {
		if v := s.addonValue(a, st); st.Build && v != "" {
			if out == nil {
				out = map[string]string{}
			}
			out[st.Key] = v
		}
	}
	return out
}

// sandboxSetup is what the add-ons that are on set up in every sandbox from
// their settings: environment, and files in the home folder.
func (s *Server) sandboxSetup(on []addons.Addon) (map[string]string, []workflow.SandboxFile) {
	env := map[string]string{}
	var files []workflow.SandboxFile
	for _, a := range on {
		if a.Sandbox.Empty() {
			continue
		}
		e, f, problems := a.SandboxSetup(func(key string) string { return s.addonValueOf(a, key) })
		for _, p := range problems {
			log.Printf("add-on %s: sandbox: %s", a.ID, p)
		}
		for k, v := range e {
			env[k] = v
		}
		for _, x := range f {
			files = append(files, workflow.SandboxFile{To: x.To, Text: x.Text, Remove: x.Remove})
		}
	}
	return env, files
}

// sessionRunner is the runner new runs use, and the skills the agent is given:
// with add-ons that install tools on, sandboxes start in the image that has
// them (built on this host when needed); otherwise the sandbox image from
// Settings. Every add-on that is on gives the agent its skill.
func (s *Server) sessionRunner(sb Sandbox) (runner.Runner, []workflow.Skill) {
	on := s.enabledAddons()
	skills := s.addonSkills(on)
	if len(addons.Installed(on)) == 0 {
		return s.runnerFactory(sb), skills
	}
	return addonRunner{s: s, sb: sb, list: addons.Installed(on)}, skills
}

// addonSkills are the skills of the add-ons on, each for the agents the owner chose.
func (s *Server) addonSkills(on []addons.Addon) []workflow.Skill {
	var out []workflow.Skill
	for _, a := range on {
		if len(a.Skill) > 0 {
			out = append(out, workflow.Skill{ID: a.ID, Files: a.Skill, Agents: s.addonRestrictedTo(a.ID)})
		}
	}
	return out
}

type addonView struct {
	addons.Addon
	Enabled bool `json:"enabled"`
	// Agents are the ids of the agents the add-on is for (all of them unless the owner chose).
	Agents   []string      `json:"agents"`
	Settings []settingView `json:"settings"`
	Services []serviceView `json:"services"`
}

type serverOption struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

func (s *Server) getAddons(w http.ResponseWriter, _ *http.Request) {
	all, sources := s.addonCatalog()
	on := s.enabledAddons()
	ids := map[string]bool{}
	for _, a := range on {
		ids[a.ID] = true
	}
	list := make([]addonView, 0, len(all))
	for _, a := range all {
		list = append(list, addonView{Addon: a, Enabled: ids[a.ID], Agents: s.addonAgentIDs(a.ID), Settings: s.settingViews(a), Services: s.serviceViews(a, ids[a.ID])})
	}
	servers := []serverOption{}
	if gs, err := s.store.GitServers(); err == nil {
		for _, g := range gs {
			servers = append(servers, serverOption{g.ID, g.Name})
		}
	}
	if sources == nil {
		sources = []sourceView{}
	}
	resp := map[string]any{"addons": list, "sources": sources, "servers": servers, "base": s.sandbox().Image, "agentOptions": agentOptions()}
	if b := s.addonBuilds.status(s.sandbox().Image, on); b != nil {
		resp["build"] = b
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) putAddons(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Enabled []string `json:"enabled"`
		// Agents are the agents each add-on is for (add-on id -> agent ids). Left out:
		// the choices stay as they are.
		Agents map[string][]string `json:"agents"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	all, _ := s.addonCatalog()
	for _, id := range req.Enabled {
		if len(addons.CleanIn(all, []string{id})) == 0 {
			writeErr(w, http.StatusBadRequest, fmt.Sprintf("unknown add-on %q", id))
			return
		}
	}
	if req.Agents != nil {
		known := func(id string) bool { return len(addons.CleanIn(all, []string{id})) == 1 }
		if err := s.setAddonAgents(req.Agents, known); err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
	}
	if err := s.store.SetSetting("addons", strings.Join(addons.CleanIn(all, req.Enabled), ",")); err != nil {
		serverError(w)
		return
	}
	s.startAddonBuild()
	s.startAddonServices()
	s.getAddons(w, r)
}

// startAddonBuild starts building the image for the add-ons that are on, so it
// is ready by the next chat. A build that is running or done is not started again.
func (s *Server) startAddonBuild() {
	on := addons.Installed(s.enabledAddons())
	if len(on) == 0 {
		return
	}
	base := s.sandbox().Image
	s.bgWG.Add(1)
	go func() {
		defer s.bgWG.Done()
		_, _ = s.addonBuilds.image(s.bgCtx, s.bgCtx, &s.bgWG, base, on, false, nil)
	}()
}

// sourceRequest names a source: a repo on one of the git servers.
type sourceRequest struct {
	ServerID string `json:"serverId"`
	Repo     string `json:"repo"`
}

func (s *Server) readSourceRequest(w http.ResponseWriter, r *http.Request) (sourceRequest, bool) {
	var req sourceRequest
	if !readJSON(w, r, &req) {
		return req, false
	}
	req.Repo = strings.Trim(strings.TrimSpace(req.Repo), "/")
	req.Repo = strings.TrimSuffix(req.Repo, ".git")
	if i := strings.Index(req.Repo, "://"); i >= 0 { // a pasted URL: keep owner/name
		rest := req.Repo[i+3:]
		if _, p, ok := strings.Cut(rest, "/"); ok {
			req.Repo = p
		}
	}
	if !repoName.MatchString(req.Repo) || strings.Contains(req.Repo, "..") {
		writeErr(w, http.StatusBadRequest, "give the repo as owner/name")
		return req, false
	}
	if s.isDefault(req.ServerID, req.Repo) {
		return req, true // the default source has no git server
	}
	if req.ServerID == "" {
		if gs, err := s.store.GitServers(); err == nil && len(gs) > 0 {
			req.ServerID = gs[0].ID
		}
	}
	if _, ok, err := s.store.GitServer(req.ServerID); err != nil || !ok {
		writeErr(w, http.StatusBadRequest, "add the git server in Servers first")
		return req, false
	}
	return req, true
}

func sameSource(a addonSource, r sourceRequest) bool {
	return a.ServerID == r.ServerID && strings.EqualFold(a.Repo, r.Repo)
}

// addonSourcesMu keeps two changes to the sources list from losing one another.
var addonSourcesMu sync.Mutex

func (s *Server) addAddonSource(w http.ResponseWriter, r *http.Request) {
	req, ok := s.readSourceRequest(w, r)
	if !ok {
		return
	}
	if s.addonDefault.Repo != "" && strings.EqualFold(req.Repo, s.addonDefault.Repo) {
		writeErr(w, http.StatusBadRequest, req.Repo+" is already there: it is the default source")
		return
	}
	for _, src := range s.addonSources() {
		if sameSource(src, req) {
			writeErr(w, http.StatusBadRequest, req.Repo+" is already a source")
			return
		}
	}
	src, err := s.fetchAddonSource(r.Context(), addonSource{ServerID: req.ServerID, Repo: req.Repo})
	if err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	if l := s.sources.load(s.sourceDir(src), src.Repo); len(l.addons) == 0 {
		msg := "no add-ons found in " + src.Repo + " (an add-on is a folder with a SKILL.md, or an install.sh and an addon.json)"
		if len(l.problems) > 0 {
			msg += ": " + strings.Join(l.problems, "; ")
		}
		writeErr(w, http.StatusBadRequest, msg)
		return
	}
	addonSourcesMu.Lock()
	err = s.saveAddonSources(append(s.addonSources(), src))
	addonSourcesMu.Unlock()
	if err != nil {
		serverError(w)
		return
	}
	s.getAddons(w, r)
}

func (s *Server) updateAddonSource(w http.ResponseWriter, r *http.Request) {
	req, ok := s.readSourceRequest(w, r)
	if !ok {
		return
	}
	var cur *addonSource
	list := s.addonSources()
	for i := range list {
		if sameSource(list[i], req) {
			cur = &list[i]
		}
	}
	if cur == nil {
		writeErr(w, http.StatusNotFound, req.Repo+" is not a source")
		return
	}
	src, err := s.fetchAddonSource(r.Context(), *cur)
	s.sources.setErr(*cur, err)
	if err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	addonSourcesMu.Lock()
	list = s.addonSources()
	for i := range list {
		if sameSource(list[i], req) {
			list[i] = src
		}
	}
	err = s.saveAddonSources(list)
	addonSourcesMu.Unlock()
	if err != nil {
		serverError(w)
		return
	}
	s.startAddonBuild()
	s.startAddonServices()
	s.getAddons(w, r)
}

func (s *Server) removeAddonSource(w http.ResponseWriter, r *http.Request) {
	var req sourceRequest
	if !readJSON(w, r, &req) {
		return
	}
	if s.isDefault(req.ServerID, req.Repo) {
		writeErr(w, http.StatusBadRequest, req.Repo+" is the default source and is always there")
		return
	}
	addonSourcesMu.Lock()
	var keep []addonSource
	found := false
	for _, src := range s.addonSources() {
		if sameSource(src, req) {
			found = true
			continue
		}
		keep = append(keep, src)
	}
	var err error
	if found {
		err = s.saveAddonSources(keep)
	}
	addonSourcesMu.Unlock()
	if !found {
		writeErr(w, http.StatusNotFound, req.Repo+" is not a source")
		return
	}
	if err != nil {
		serverError(w)
		return
	}
	// Its add-ons that were on are turned off.
	all, _ := s.addonCatalog()
	v, _, _ := s.store.Setting("addons")
	if err := s.store.SetSetting("addons", strings.Join(addons.CleanIn(all, strings.Split(v, ",")), ",")); err != nil {
		serverError(w)
		return
	}
	s.getAddons(w, r)
}
