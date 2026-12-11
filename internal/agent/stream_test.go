package agent

import (
	"strings"
	"testing"
)

func TestClaudeStreamCommandAsksForTheEventStream(t *testing.T) {
	a, _ := Get("claude")
	s := a.(Streamer)
	got, err := s.StreamCommand("do it", HandsOff, "ref-1")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"claude", "-p", "--output-format", "stream-json", "--verbose", "--dangerously-skip-permissions", "--session-id", "ref-1", "--", "do it"}
	if strings.Join(got, "\x00") != strings.Join(want, "\x00") {
		t.Errorf("StreamCommand = %v\nwant %v", got, want)
	}
	// Anything that is not an unattended run with a prompt is the plain command.
	plain, _ := a.Command("x", AskFirst, "")
	if got, _ := s.StreamCommand("x", AskFirst, ""); strings.Join(got, " ") != strings.Join(plain, " ") {
		t.Errorf("an interactive run must not stream: %v", got)
	}
}

func TestClaudeEvents(t *testing.T) {
	a, _ := Get("claude")
	s := a.(Streamer)
	cases := []struct {
		line     string
		progress string
		text     string
		answer   string
		known    bool
	}{
		{`{"type":"system","subtype":"init","session_id":"s"}`, "", "", "", true},
		{`{"type":"assistant","message":{"content":[{"type":"text","text":"I will look at the config."}]}}`, "says: I will look at the config.", "I will look at the config.", "", true},
		{`{"type":"assistant","message":{"content":[{"type":"tool_use","name":"Read","input":{"file_path":"lib/main.dart"}}]}}`, "Read lib/main.dart", "", "", true},
		{`{"type":"assistant","message":{"content":[{"type":"tool_use","name":"Bash","input":{"command":"flutter test"}}]}}`, "Bash flutter test", "", "", true},
		{`{"type":"assistant","message":{"content":[{"type":"thinking","thinking":"The user wants\n a plan"}]}}`, "thinking: The user wants a plan", "", "", true},
		{`{"type":"user","message":{"content":[{"type":"tool_result","content":"ok"}]}}`, "", "", "", true},
		{`{"type":"result","subtype":"success","is_error":false,"result":"All done."}`, "", "", "All done.", true},
		// Lines a real Claude Code run printed.
		{`{"type":"rate_limit_event","rate_limit_info":{"status":"allowed","unifiedWindows":{"five_hour":{"utilization":0.34,"status":"allowed"},"seven_day":{"utilization":0.72,"status":"allowed"}}},"session_id":"s"}`, "usage: 34% of the 5-hour limit, 72% of the 7-day limit", "", "", true},
		{`{"type":"rate_limit_event","rate_limit_info":{"status":"allowed"}}`, "", "", "", true},
		{`{"type":"some_future_event","x":1}`, "", "", "", true},
		{`some plain text the CLI printed`, "", "", "", false},
		{`{"unrelated":true}`, "", "", "", false},
		{`{not json`, "", "", "", false},
	}
	for _, c := range cases {
		ev := s.ParseEvent(c.line)
		if ev.Known != c.known || ev.Progress != c.progress || ev.Text != c.text || ev.Answer != c.answer {
			t.Errorf("ParseEvent(%s) = %+v", c.line, ev)
		}
	}
}

func TestAntigravityStreamCommandAndEvents(t *testing.T) {
	a, _ := Get("antigravity")
	s := a.(Streamer)
	got, _ := s.StreamCommand("-x do it", HandsOff, "")
	want := []string{"agy", "--dangerously-skip-permissions", "--output-format=stream-json", "--print=-x do it"}
	if strings.Join(got, "\x00") != strings.Join(want, "\x00") {
		t.Errorf("StreamCommand = %v, want %v", got, want)
	}
	// The result event is a line agy really printed.
	res := s.ParseEvent(`{"event":"result","result":{"conversation_id":"","status":"ERROR","response":"","error":"authentication failed or timed out","duration_seconds":0,"num_turns":0,"finished_reason":"error"}}`)
	if !res.Known || res.Answer != "" || !strings.HasPrefix(res.Progress, "agent error: authentication failed") {
		t.Errorf("error result = %+v", res)
	}
	ok := s.ParseEvent(`{"event":"result","result":{"status":"OK","response":"The app looks great.","finished_reason":"stop"}}`)
	if !ok.Known || ok.Answer != "The app looks great." || ok.Progress != "" {
		t.Errorf("result = %+v", ok)
	}
	// Lines in the format the CLI's headless documentation describes.
	for line, want := range map[string]string{
		`{"event":"init","conversation_id":"c1","init":{"cwd":"/workspace","tools":["run_command"],"permission_mode":"always-proceed"}}`:                                                                                                             "",
		`{"event":"step_update","step_update":{"conversation_id":"c1","step_index":4,"state":"DONE","step_type":"tool","tool_name":"run_command","tool_info":{"name":"run_command","parameters":{"CommandLine":"flutter analyze"},"output":"..."}}}`: "run_command flutter analyze",
		`{"event":"step_update","step_update":{"step_index":5,"state":"ACTIVE","step_type":"tool","tool_name":"view_file","tool_info":{"parameters":{"AbsolutePath":"/workspace/gbr-site/nginx.conf"}}}}`:                                            "view_file /workspace/gbr-site/nginx.conf",
		`{"event":"step_update","step_update":{"step_index":6,"state":"DONE","step_type":"tool","tool_name":"run_command","tool_info":{"parameters":{"CommandLine":"false"},"error":{"type":"EXIT","message":"exit status 1"}}}}`:                    "run_command false (failed: exit status 1)",
		`{"event":"step_update","step_update":{"step_index":7,"state":"DONE","step_type":"agent_response","text_delta":"The site is fine."}}`:                                                                                                        "says: The site is fine.",
		`{"event":"step_update","step_update":{"step_index":7,"state":"ACTIVE","step_type":"agent_response","text_delta":"The si"}}`:                                                                                                                 "",
		`{"event":"step_update","step_update":{"step_index":8,"state":"DONE","step_type":"checkpoint","duration_seconds":3.2,"usage":{"total_tokens":10}}}`:                                                                                          "",
		`{"event":"step_update","step_update":{"step_index":0,"state":"DONE","step_type":"user_input","text_delta":"the prompt"}}`:                                                                                                                   "",
		`{"event":"step_update","step_update":{"step_index":9,"state":"DONE","subagent_info":{"subagents":[]}}}`:                                                                                                                                     "subagent finished",
		`{"event":"something_new","message":"hello there"}`: "something_new: hello there",
	} {
		if ev := s.ParseEvent(line); !ev.Known || ev.Progress != want || ev.Answer != "" {
			t.Errorf("ParseEvent(%s) = %+v, want progress %q", line, ev, want)
		}
	}
	// A reply that arrives in pieces is kept together by its step number.
	part := s.ParseEvent(`{"event":"step_update","step_update":{"step_index":7,"state":"ACTIVE","step_type":"agent_response","text_delta":"The si"}}`)
	if part.Fragment != "The si" || part.Step != 7 {
		t.Errorf("fragment = %+v", part)
	}
	if st := s.ParseEvent(`{"event":"result","result":{"status":"INTERRUPTED","response":""}}`); st.Progress != "interrupted" {
		t.Errorf("interrupted result = %+v", st)
	}
	if ev := s.ParseEvent("Authentication required."); ev.Known {
		t.Error("plain text is not part of the stream")
	}
}

func TestGrokStreamCommandAsksForTheEventStream(t *testing.T) {
	a, _ := Get("grok")
	s := a.WithModel("grok-x").(Streamer)
	got, err := s.StreamCommand("do it", HandsOff, "ref-1")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"grok", "--no-auto-update", "--trust", "--session-id", "ref-1", "--model", "grok-x", "--always-approve", "--output-format", "stream-json", "--single=do it"}
	if strings.Join(got, "\x00") != strings.Join(want, "\x00") {
		t.Errorf("StreamCommand = %v\nwant %v", got, want)
	}
	plain, _ := a.Command("x", AskFirst, "")
	if got, _ := a.(Streamer).StreamCommand("x", AskFirst, ""); strings.Join(got, "\x00") != strings.Join(plain, "\x00") {
		t.Errorf("an interactive run must not stream: %v", got)
	}
}

func TestGrokEventsKeepThinkingOutOfTheAnswer(t *testing.T) {
	a, _ := Get("grok")
	s := a.(Streamer)
	think := s.ParseEvent(`{"type":"thinking","subtype":"delta","text":"The owner wants\n another try.","session_id":"sess-1"}`)
	if !think.Known || think.Think != "The owner wants\n another try." || think.Answer != "" || think.Text != "" || think.Fragment != "" || think.Progress != "thinking" || think.Conversation != "sess-1" {
		t.Errorf("thinking = %+v", think)
	}
	if done := s.ParseEvent(`{"type":"thinking","subtype":"completed","session_id":"sess-1"}`); !done.Known || !done.ThinkDone || done.Think != "" {
		t.Errorf("thinking completed = %+v", done)
	}
	shell := s.ParseEvent(`{"type":"tool_call","subtype":"started","tool_call":{"shellToolCall":{"args":{"command":"grok usage --json"}},"startedAtMs":"1"},"session_id":"sess-1"}`)
	if !shell.Known || shell.Progress != "shell grok usage --json" || shell.Answer != "" {
		t.Errorf("shell = %+v", shell)
	}
	if again := s.ParseEvent(`{"type":"tool_call","subtype":"completed","tool_call":{"shellToolCall":{"args":{"command":"grok usage --json"},"result":{"success":{"stdout":"ok"}}}}}`); !again.Known || again.Progress != "" {
		t.Errorf("a finished tool should not be repeated: %+v", again)
	}
	read := s.ParseEvent(`{"type":"tool_call","subtype":"started","tool_call":{"readToolCall":{"args":{"path":"internal/agent/grok.go"}}}}`)
	if read.Progress != "read internal/agent/grok.go" {
		t.Errorf("read = %+v", read)
	}
	failed := s.ParseEvent(`{"type":"tool_call","subtype":"completed","tool_call":{"readToolCall":{"args":{"path":"missing"},"result":{"error":{"errorMessage":"no such file"}}}}}`)
	if failed.Progress != "read missing (failed: no such file)" {
		t.Errorf("failed read = %+v", failed)
	}
	fn := s.ParseEvent(`{"type":"tool_call","subtype":"started","tool_call":{"function":{"name":"grep","arguments":"{\"pattern\":\"usage\"}"}}}`)
	if fn.Progress != "grep usage" {
		t.Errorf("function = %+v", fn)
	}
	said := s.ParseEvent(`{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"Usage is not reported."}]},"session_id":"sess-1"}`)
	if said.Fragment != "Usage is not reported." || said.Text != "" || said.Answer != "" || said.Progress != "says: Usage is not reported." {
		t.Errorf("assistant = %+v", said)
	}
	res := s.ParseEvent(`{"type":"result","subtype":"success","is_error":false,"result":"Usage is not reported.","session_id":"sess-1"}`)
	if res.Answer != "Usage is not reported." || res.Think != "" || res.Progress != "" {
		t.Errorf("result = %+v", res)
	}
	bad := s.ParseEvent(`{"type":"result","subtype":"error_during_execution","is_error":true,"result":"partial","errors":["timed out"]}`)
	if bad.Answer != "partial" || !strings.HasPrefix(bad.Progress, "agent error: timed out") {
		t.Errorf("error result = %+v", bad)
	}
	if ev := s.ParseEvent(`{"type":"retry","subtype":"starting","attempt":1}`); ev.Progress != "retrying" || !ev.Known {
		t.Errorf("retry = %+v", ev)
	}
	if ev := s.ParseEvent(`{"type":"plan","entries":[]}`); !ev.Known || ev.Answer != "" || ev.Think != "" || ev.Fragment != "" {
		t.Errorf("an unused event was not kept out of the reply: %+v", ev)
	}
	if ev := s.ParseEvent("Error: not logged in"); ev.Known {
		t.Error("plain text is not part of the stream")
	}
}

func TestClip(t *testing.T) {
	if got := clip("  a \n b  ", 10); got != "a b" {
		t.Errorf("clip = %q", got)
	}
	if got := clip(strings.Repeat("x", 50), 10); got != strings.Repeat("x", 9)+"…" {
		t.Errorf("clip long = %q", got)
	}
}

// Claude names the model it runs in its init event and on each message, so a
// turn on the default model still records which one that was.
func TestClaudeEventsNameTheModel(t *testing.T) {
	a, _ := Get("claude")
	s := a.(Streamer)
	for line, want := range map[string]string{
		`{"type":"system","subtype":"init","session_id":"s","model":"model-a"}`:                        "model-a",
		`{"type":"assistant","message":{"model":"model-b","content":[{"type":"text","text":"hi"}]}}`:   "model-b",
		`{"type":"user","message":{"content":[{"type":"tool_result","content":"ok"}]}}`:                "",
		`{"type":"result","subtype":"success","is_error":false,"result":"All done.","session_id":"s"}`: "",
	} {
		if got := s.ParseEvent(line).Model; got != want {
			t.Errorf("%s: model = %q, want %q", line, got, want)
		}
	}
}

func TestStreamersEmitToolEvents(t *testing.T) {
	c, _ := Get("claude")
	cs := c.(Streamer)
	use := cs.ParseEvent(`{"type":"assistant","message":{"content":[{"type":"tool_use","id":"t1","name":"Edit","input":{"file_path":"a.txt","old_string":"x","new_string":"y"}}]}}`)
	if len(use.Tools) != 1 || use.Tools[0].Done || !use.Tools[0].Mutates {
		t.Errorf("claude tool_use = %+v", use.Tools)
	}
	res := cs.ParseEvent(`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"t1","is_error":true}]}}`)
	if len(res.Tools) != 1 || !res.Tools[0].Done || !res.Tools[0].Failed {
		t.Errorf("claude tool_result = %+v", res.Tools)
	}

	g, _ := Get("grok")
	gs := g.(Streamer)
	gStart := gs.ParseEvent(`{"type":"tool_call","subtype":"started","tool_call":{"shellToolCall":{"args":{"command":"check"}}}}`)
	if len(gStart.Tools) != 1 || gStart.Tools[0].Done {
		t.Errorf("grok start = %+v", gStart.Tools)
	}
	gFail := gs.ParseEvent(`{"type":"tool_call","subtype":"completed","tool_call":{"shellToolCall":{"args":{"command":"check"},"result":{"failure":{"error":"exit 1"}}}}}`)
	if len(gFail.Tools) != 1 || !gFail.Tools[0].Done || !gFail.Tools[0].Failed {
		t.Errorf("grok fail = %+v", gFail.Tools)
	}

	a, _ := Get("antigravity")
	as := a.(Streamer)
	active := as.ParseEvent(`{"event":"step_update","step_update":{"step_index":1,"state":"ACTIVE","step_type":"tool","tool_name":"run","tool_info":{"parameters":{"command":"check"}}}}`)
	if len(active.Tools) != 0 {
		t.Errorf("antigravity ACTIVE should not emit tool steps: %+v", active.Tools)
	}
	done := as.ParseEvent(`{"event":"step_update","step_update":{"step_index":1,"state":"DONE","step_type":"tool","tool_name":"run","tool_info":{"parameters":{"command":"check"},"error":{"message":"fail"}}}}`)
	if len(done.Tools) != 1 || !done.Tools[0].Done || !done.Tools[0].Failed {
		t.Errorf("antigravity DONE = %+v", done.Tools)
	}
}
