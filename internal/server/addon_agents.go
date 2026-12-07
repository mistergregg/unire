package server

import (
	"encoding/json"
	"fmt"
	"sort"

	"github.com/mistergregg/unire/internal/agent"
)

// Which agents an add-on is for. By default an add-on is for every agent: its skill is
// installed for each and its tools are given to each. The owner can pick some agents
// for an add-on (for example only the Ollama ones, which have no search of their own);
// the choice is kept in one setting, "addons_agents": add-on id -> agent ids. An
// add-on that is not in it is for every agent. The sandbox image is shared, so the
// tools an add-on installs are there for all; this only decides who is told about it.
const addonAgentsSetting = "addons_agents"

// addonAgentMap is the saved choices (add-on id -> agent ids).
func (s *Server) addonAgentMap() map[string][]string {
	v, _, _ := s.store.Setting(addonAgentsSetting)
	m := map[string][]string{}
	if v != "" {
		_ = json.Unmarshal([]byte(v), &m)
	}
	return m
}

// addonAgentIDs are the agents an add-on is for, every agent when none was chosen.
func (s *Server) addonAgentIDs(id string) []string {
	if list, ok := s.addonAgentMap()[id]; ok && len(list) > 0 {
		return list
	}
	return agent.Names()
}

// addonRestrictedTo is the chosen agents of an add-on, or nil when it is for every agent.
func (s *Server) addonRestrictedTo(id string) []string {
	if list, ok := s.addonAgentMap()[id]; ok && len(list) > 0 {
		return list
	}
	return nil
}

// addonUsableBy reports whether the add-on is for this agent.
func (s *Server) addonUsableBy(id, agentID string) bool {
	list := s.addonRestrictedTo(id)
	if list == nil {
		return true
	}
	for _, a := range list {
		if a == agentID {
			return true
		}
	}
	return false
}

type agentOption struct {
	ID    string `json:"id"`
	Label string `json:"label"`
}

func agentOptions() []agentOption {
	infos := agent.Infos()
	out := make([]agentOption, 0, len(infos))
	for _, in := range infos {
		out = append(out, agentOption{in.ID, in.Label})
	}
	return out
}

// setAddonAgents saves the owner's choices for the add-ons in choices. An add-on
// whose list holds every agent goes back to "every agent". It checks everything
// before saving anything.
func (s *Server) setAddonAgents(choices map[string][]string, known func(id string) bool) error {
	all := agent.Names()
	isAgent := map[string]bool{}
	for _, a := range all {
		isAgent[a] = true
	}
	m := s.addonAgentMap()
	for id, list := range choices {
		if !known(id) {
			return fmt.Errorf("unknown add-on %q", id)
		}
		seen := map[string]bool{}
		var clean []string
		for _, a := range list {
			if !isAgent[a] {
				return fmt.Errorf("unknown agent %q", a)
			}
			if !seen[a] {
				seen[a] = true
				clean = append(clean, a)
			}
		}
		if len(clean) == 0 {
			return fmt.Errorf("pick at least one agent for %s, or turn the add-on off", id)
		}
		sort.Strings(clean)
		if len(clean) == len(all) {
			delete(m, id)
		} else {
			m[id] = clean
		}
	}
	raw, _ := json.Marshal(m)
	return s.store.SetSetting(addonAgentsSetting, string(raw))
}
