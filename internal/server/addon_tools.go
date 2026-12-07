package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/mistergregg/unire/addons"
	"github.com/mistergregg/unire/internal/safe"
	"github.com/mistergregg/unire/internal/tools"
)

// Agent commands that add-ons declare ("tools" in addon.json, docs/addon-settings.md).
// Unire knows nothing about what they do: while the add-on is on and the service
// that implements a tool is wanted, the agent is given the command, and a call is
// handed to the service as a POST with {"tool", "args"} and answered with what the
// service returns as plain text. The sandbox never talks to the service: Unire does.

const addonToolMaxBody = 256 << 10 // the most of an answer given to an agent

// addonToolTimeout is how long a call may take; a variable so tests can shorten it.
var addonToolTimeout = 2 * time.Minute

type addonTools struct{ s *Server }

// declared returns the tool, its add-on and its service for a name, if that add-on is
// on and the service is wanted (its "when" holds).
func (t addonTools) declared(name string) (addons.Addon, addons.AgentTool, addons.Service, bool) {
	for _, a := range t.s.enabledAddons() {
		for _, tl := range a.Tools {
			if tl.Name != name {
				continue
			}
			for _, sv := range a.Services {
				if sv.Name == tl.Service && sv.When.Matches(func(k string) string { return t.s.addonValueOf(a, k) }) {
					return a, tl, sv, true
				}
			}
		}
	}
	return addons.Addon{}, addons.AgentTool{}, addons.Service{}, false
}

// Tools are the commands to give an agent now: those of add-ons the owner chose it for. A tool is given as soon as its service
// is wanted, not when it is running, so the agent can say what is wrong if it is not.
func (t addonTools) Tools(agent string) (out []tools.Tool) {
	// Whatever is wrong with an add-on, it must not stop a chat from starting.
	defer safe.Recover("add-on tools", func(error) { out = nil })
	seen := map[string]bool{}
	for _, a := range t.s.enabledAddons() {
		if !t.s.addonUsableBy(a.ID, agent) {
			continue
		}
		for _, tl := range a.Tools {
			if seen[tl.Name] {
				continue
			}
			if _, _, _, ok := t.declared(tl.Name); ok {
				seen[tl.Name] = true
				out = append(out, tools.Tool{Name: tl.Name, Usage: tl.Usage, Live: true})
			}
		}
	}
	return out
}

func (t addonTools) Call(ctx context.Context, tool, args string) (answer string, ok bool) {
	defer safe.Recover("add-on tool "+tool, func(error) {
		answer, ok = "unire: "+tool+" failed inside Unire. Tell the owner if you need it; go on without it.", true
	})
	a, tl, sv, ok := t.declared(tool)
	if !ok {
		return "", false
	}
	base, running := t.s.addonServiceURL(a.ID, sv.Name)
	if !running {
		state := "starting"
		if st, known := t.s.addonSvc.get(serviceName(a.ID, sv.Name)); known {
			state = st.State
			if st.Error != "" {
				state += ": " + st.Error
			}
		}
		return fmt.Sprintf("unire: %s is not available right now: the %s add-on's %s service is %s. Tell the owner if you need it; go on without it.", tool, a.Name, sv.Name, state), true
	}
	body, _ := json.Marshal(map[string]string{"tool": tool, "args": strings.TrimSpace(args)})
	ctx, cancel := context.WithTimeout(ctx, addonToolTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(base, "/")+tl.Path, bytes.NewReader(body))
	if err != nil {
		return "unire: " + tool + " could not be sent: " + err.Error(), true
	}
	req.Header.Set("Content-Type", "application/json")
	client := t.s.httpClient
	if client == nil {
		client = addonHTTP // never follows a redirect
	}
	resp, err := client.Do(req)
	if err != nil {
		return "unire: " + tool + " failed: " + err.Error(), true
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, addonToolMaxBody+1))
	text := cleanAnswer(string(raw))
	if len(raw) > addonToolMaxBody {
		text = cleanAnswer(string(raw[:addonToolMaxBody])) + "\n[Cut here: the answer is longer than the limit.]"
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Sprintf("unire: %s failed (%d): %s", tool, resp.StatusCode, oneLineText(text, 300)), true
	}
	if text == "" {
		return "unire: " + tool + " answered with nothing.", true
	}
	return text, true
}

// cleanAnswer makes what a service answered into text that is safe to hand on: valid
// UTF-8, no NUL or other control characters except line breaks and tabs.
func cleanAnswer(s string) string {
	s = strings.ToValidUTF8(s, "\uFFFD")
	s = strings.Map(func(r rune) rune {
		if r < 0x20 && r != '\n' && r != '\t' && r != '\r' || r == 0x7f {
			return -1
		}
		return r
	}, s)
	return strings.TrimSpace(s)
}

func oneLineText(s string, max int) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > max {
		return string(r[:max]) + "..."
	}
	return s
}
