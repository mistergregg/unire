package server

import (
	"sort"
	"strings"
	"testing"

	"github.com/mistergregg/unire/internal/agent"
)

func addonAgentsOf(t *testing.T, e *env, id string) []string {
	t.Helper()
	return e.srv.addonAgentIDs(id)
}

func skillAgents(e *env, id string) ([]string, bool) {
	for _, sk := range e.srv.addonSkills(e.srv.enabledAddons()) {
		if sk.ID == id {
			return sk.Agents, true
		}
	}
	return nil, false
}

func TestAnAddonIsForEveryAgentUntilTheOwnerChoosesSome(t *testing.T) {
	useSvcDocker(t)
	useFakeDocker(t)
	e := newEnv(t)
	e.setup()
	withSearchSource(t, e, toolsManifest)
	e.do("PUT", "/api/addons", map[string]any{"enabled": []string{"demo"}})
	waitState(t, e, "demo", "engine", "running")
	all := agent.Names()
	if len(all) < 3 {
		t.Fatalf("need three registered agents, have %v", all)
	}

	// Default: everyone gets the skill and the tools, and the page lists every agent.
	if got := addonAgentsOf(t, e, "demo"); strings.Join(got, ",") != strings.Join(all, ",") {
		t.Errorf("default agents = %v, want all %v", got, all)
	}
	if ag, ok := skillAgents(e, "demo"); !ok || ag != nil {
		t.Errorf("an unrestricted skill must name no agents, got %v (found %v)", ag, ok)
	}
	for _, a := range all {
		if names := (addonTools{e.srv}).Tools(a); len(names) != 2 {
			t.Errorf("%s gets %d tools by default, want 2", a, len(names))
		}
	}
	_, body := e.do("GET", "/api/addons", nil)
	if !strings.Contains(body, `"agentOptions":[`) || !strings.Contains(body, `"label"`) {
		t.Errorf("the page needs the agents to choose from: %s", body)
	}

	// Choose two agents: only they get the skill and the tools.
	pick := []string{all[0], all[1]}
	code, body := e.do("PUT", "/api/addons", map[string]any{"enabled": []string{"demo"}, "agents": map[string][]string{"demo": pick}})
	if code != 200 {
		t.Fatalf("save = %d %s", code, body)
	}
	got := addonAgentsOf(t, e, "demo")
	sort.Strings(pick)
	if strings.Join(got, ",") != strings.Join(pick, ",") {
		t.Errorf("agents = %v, want %v", got, pick)
	}
	if ag, _ := skillAgents(e, "demo"); strings.Join(ag, ",") != strings.Join(pick, ",") {
		t.Errorf("the skill is for %v, want %v", ag, pick)
	}
	for i, a := range all {
		want := 0
		if i < 2 {
			want = 2
		}
		if got := len((addonTools{e.srv}).Tools(a)); got != want {
			t.Errorf("%s gets %d tools, want %d", a, got, want)
		}
	}

	// Saving the tick boxes without agents leaves the choice alone.
	e.do("PUT", "/api/addons", map[string]any{"enabled": []string{"demo"}})
	if got := addonAgentsOf(t, e, "demo"); len(got) != 2 {
		t.Errorf("a save without agents changed the choice: %v", got)
	}

	// Ticking every agent again goes back to "every agent".
	e.do("PUT", "/api/addons", map[string]any{"enabled": []string{"demo"}, "agents": map[string][]string{"demo": all}})
	if r := e.srv.addonRestrictedTo("demo"); r != nil {
		t.Errorf("every agent ticked is not a restriction, got %v", r)
	}
}

func TestBadAgentChoicesAreRefusedAndSaveNothing(t *testing.T) {
	useSvcDocker(t)
	useFakeDocker(t)
	e := newEnv(t)
	e.setup()
	withSearchSource(t, e, toolsManifest)
	all := agent.Names()
	for name, agents := range map[string]map[string][]string{
		"unknown add-on": {"ghost": {all[0]}},
		"unknown agent":  {"demo": {"skynet"}},
		"no agent":       {"demo": {}},
		"one bad":        {"demo": {all[0]}, "ghost": {all[0]}},
	} {
		if code, body := e.do("PUT", "/api/addons", map[string]any{"enabled": []string{}, "agents": agents}); code != 400 {
			t.Errorf("%s = %d %s", name, code, body)
		}
	}
	if r := e.srv.addonRestrictedTo("demo"); r != nil {
		t.Errorf("a refused request still saved %v", r)
	}
}
