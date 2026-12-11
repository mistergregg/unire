package workflow

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mistergregg/unire/internal/agent"
	"github.com/mistergregg/unire/internal/runner"
)

func TestLoopDetectorStopsRepeatingFailedStep(t *testing.T) {
	var d loopDetector
	for i := 0; i < repeatFailedLimit-1; i++ {
		if r := d.record(agent.ToolEvent{Key: "command:check", Label: "check"}); r != "" {
			t.Fatalf("started %d triggered early: %q", i+1, r)
		}
		if r := d.record(agent.ToolEvent{Key: "command:check", Label: "check", Done: true, Failed: true}); r != "" {
			t.Fatalf("failure %d triggered early: %q", i+1, r)
		}
	}
	if r := d.record(agent.ToolEvent{Key: "command:check", Label: "check"}); r != "" {
		t.Fatalf("start before %dth failure triggered early: %q", repeatFailedLimit, r)
	}
	got := d.record(agent.ToolEvent{Key: "command:check", Label: "check", Done: true, Failed: true})
	if got == "" || !strings.Contains(got, "5 times") || !strings.Contains(got, "check") {
		t.Fatalf("5th failure reason = %q; want loop message", got)
	}
}

func TestLoopDetectorResetsOnFileChangeOrDifferentCommand(t *testing.T) {
	var d loopDetector
	for round := 0; round < 15; round++ {
		if r := d.record(agent.ToolEvent{Key: "command:check", Label: "check"}); r != "" {
			t.Fatalf("round %d check start: %q", round, r)
		}
		if r := d.record(agent.ToolEvent{Key: "command:check", Label: "check", Done: true, Failed: true}); r != "" {
			t.Fatalf("round %d check fail: %q", round, r)
		}
		if r := d.record(agent.ToolEvent{Done: true, Changed: true}); r != "" {
			t.Fatalf("round %d changed: %q", round, r)
		}
	}

	// Successful mutating step also resets; failed mutating step does not.
	for i := 0; i < repeatFailedLimit-1; i++ {
		d.record(agent.ToolEvent{Key: "edit:a", Label: "edit a", Mutates: true})
		if r := d.record(agent.ToolEvent{Done: true, Failed: true}); r != "" {
			t.Fatalf("failed edit %d triggered early: %q", i+1, r)
		}
	}
	d.record(agent.ToolEvent{Key: "edit:a", Label: "edit a", Mutates: true})
	if r := d.record(agent.ToolEvent{Done: true, Failed: false}); r != "" {
		t.Fatalf("successful edit should reset, got %q", r)
	}
	// After reset, another single failed edit must not trigger.
	d.record(agent.ToolEvent{Key: "edit:a", Label: "edit a", Mutates: true})
	if r := d.record(agent.ToolEvent{Done: true, Failed: true}); r != "" {
		t.Fatalf("after reset triggered early: %q", r)
	}
}

func TestLoopDetectorStopsRepeatedNonFailingAndCyclingSteps(t *testing.T) {
	var same loopDetector
	for i := 0; i < repeatAnyLimit-1; i++ {
		same.record(agent.ToolEvent{Key: "command:ls", Label: "ls"})
		if r := same.record(agent.ToolEvent{Key: "command:ls", Label: "ls", Done: true}); r != "" {
			t.Fatalf("non-failing %d triggered early: %q", i+1, r)
		}
	}
	same.record(agent.ToolEvent{Key: "command:ls", Label: "ls"})
	if r := same.record(agent.ToolEvent{Key: "command:ls", Label: "ls", Done: true}); r == "" {
		t.Fatal("expected repeatAnyLimit to trigger")
	}

	var cycle loopDetector
	for i := 0; i < cycleFailRepeats-1; i++ {
		for _, cmd := range []string{"a", "b"} {
			cycle.record(agent.ToolEvent{Key: "command:" + cmd, Label: cmd})
			if r := cycle.record(agent.ToolEvent{Key: "command:" + cmd, Label: cmd, Done: true, Failed: true}); r != "" {
				t.Fatalf("cycle %d %s triggered early: %q", i+1, cmd, r)
			}
		}
	}
	cycle.record(agent.ToolEvent{Key: "command:a", Label: "a"})
	cycle.record(agent.ToolEvent{Key: "command:a", Label: "a", Done: true, Failed: true})
	cycle.record(agent.ToolEvent{Key: "command:b", Label: "b"})
	if r := cycle.record(agent.ToolEvent{Key: "command:b", Label: "b", Done: true, Failed: true}); r == "" || !strings.Contains(r, "2-step failing loop") {
		t.Fatalf("cycle reason = %q; want 2-step failing loop", r)
	}
}

func TestRunLiveStopsAgentStuckInFailingCommandLoop(t *testing.T) {
	oldGrace, oldStop := interruptGrace, stopGrace
	interruptGrace, stopGrace = 200*time.Millisecond, 100*time.Millisecond
	defer func() { interruptGrace, stopGrace = oldGrace, oldStop }()

	var mu sync.Mutex
	starts := 0
	var logBuf, outBuf bytes.Buffer

	sb := &fakeSandbox{}
	sb.live = func(ctx context.Context, inner []string, o runner.ExecOpts) error {
		mu.Lock()
		starts++
		mu.Unlock()
		reqs := make(chan map[string]any, 8)
		go func() {
			sc := bufio.NewScanner(o.Stdin)
			for sc.Scan() {
				var req map[string]any
				if json.Unmarshal(sc.Bytes(), &req) == nil {
					reqs <- req
				}
			}
			close(reqs)
		}()
		send := func(v any) {
			b, _ := json.Marshal(v)
			fmt.Fprintln(o.Stdout, string(b))
		}
		for req := range reqs {
			method, _ := req["method"].(string)
			id := req["id"]
			switch method {
			case "initialize":
				send(map[string]any{"id": id, "result": map[string]any{}})
			case "thread/start":
				send(map[string]any{"id": id, "result": map[string]any{"thread": map[string]any{"id": "th-loop-1"}}})
			case "turn/start":
				send(map[string]any{"id": id, "result": map[string]any{"turn": map[string]any{"id": "tu-1"}}})
				// Simulate a model stuck retrying the exact same failing command forever,
				// with occasional text updates in between.
				for i := 0; i < 20; i++ {
					select {
					case <-ctx.Done():
						return ctx.Err()
					default:
					}
					if i > 0 {
						send(map[string]any{"method": "item/completed", "params": map[string]any{"item": map[string]any{
							"type": "agentMessage",
							"text": fmt.Sprintf("Trying again (%d)", i),
						}}})
					}
					send(map[string]any{"method": "item/started", "params": map[string]any{"item": map[string]any{
						"type":    "commandExecution",
						"command": "check-history --all",
					}}})
					send(map[string]any{"method": "item/completed", "params": map[string]any{"item": map[string]any{
						"type":     "commandExecution",
						"command":  "check-history --all",
						"exitCode": 1,
					}}})
					time.Sleep(5 * time.Millisecond)
				}
				return nil
			}
		}
		return nil
	}

	// Wrap sb.live so TERM cancels its local context, mimicking the real sandbox.
	origLive := sb.live
	var cancelLiveMu sync.Mutex
	var cancelLive context.CancelFunc
	sb.live = func(ctx context.Context, inner []string, o runner.ExecOpts) error {
		lctx, cancel := context.WithCancel(ctx)
		cancelLiveMu.Lock()
		cancelLive = cancel
		cancelLiveMu.Unlock()
		defer cancel()
		return origLive(lctx, inner, o)
	}
	sb.onSignal = func(sig string) {
		cancelLiveMu.Lock()
		c := cancelLive
		cancelLiveMu.Unlock()
		if (sig == "TERM" || sig == "KILL") && c != nil {
			c()
		}
	}

	spec := baseSpec()
	spec.Agent = "codex"
	o := opts(nil)
	o.Out, o.Err = &outBuf, &logBuf
	o.Control = make(chan agent.Steer, 1)

	res, err := run(t, sb, spec, o)
	var le *LoopError
	if !errors.As(err, &le) {
		t.Fatalf("err = %v; want *LoopError", err)
	}
	if !strings.Contains(le.Error(), "stopped:") || !strings.Contains(le.Error(), "check-history --all") {
		t.Errorf("LoopError = %q", le.Error())
	}
	if res.Conversation != "th-loop-1" {
		t.Errorf("Conversation = %q; want th-loop-1 so the owner can still reply", res.Conversation)
	}
	mu.Lock()
	if starts != 1 {
		t.Errorf("starts = %d; want 1 (must not auto-restart a looping agent)", starts)
	}
	mu.Unlock()
	if strings.Contains(logBuf.String(), "sign-in problem") {
		t.Errorf("unexpected sign-in hint in log:\n%s", logBuf.String())
	}
	if !strings.Contains(logBuf.String(), "stopped:") {
		t.Errorf("expected loop stop note in log:\n%s", logBuf.String())
	}
}

func TestStreamModeStopsAgentStuckInLoop(t *testing.T) {
	var logBuf, outBuf bytes.Buffer
	sb := &fakeSandbox{}
	sb.live = func(ctx context.Context, inner []string, o runner.ExecOpts) error {
		// Fake claude stream-json emitting the same tool call 20 times until cancelled.
		fmt.Fprintln(o.Stdout, `{"type":"system","subtype":"init","session_id":"c-loop"}`)
		for i := 0; i < 20; i++ {
			select {
			case <-ctx.Done():
				return ctx.Err()
			default:
			}
			fmt.Fprintln(o.Stdout, `{"type":"assistant","message":{"content":[{"type":"tool_use","id":"u1","name":"Bash","input":{"command":"poll-loop"}}]}}`)
			fmt.Fprintln(o.Stdout, `{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"u1","is_error":true}]}}`)
			time.Sleep(5 * time.Millisecond)
		}
		return nil
	}

	// Non-live streaming path: Control is nil, so useLive is false.
	spec := baseSpec()
	spec.Agent = "claude"
	o := opts(nil)
	o.Out, o.Err = &outBuf, &logBuf
	o.Control = nil

	// Override sb.Exec behavior by using sb.live when Stdin is nil? Wait: fakeSandbox
	// only invokes sb.live when o.Stdin != nil! Use a runner wrapper for streaming.
	stRunner := &streamTestRunner{sb: sb}
	res, err := Run(context.Background(), stRunner, spec, o)
	var le *LoopError
	if !errors.As(err, &le) {
		t.Fatalf("err = %v; want *LoopError", err)
	}
	if res.Conversation != "c-loop" {
		t.Errorf("Conversation = %q; want c-loop", res.Conversation)
	}
}

type streamTestRunner struct {
	sb *fakeSandbox
}

func (r *streamTestRunner) Start(ctx context.Context, s runner.StartSpec) (runner.Sandbox, error) {
	return &streamTestSandbox{fakeSandbox: r.sb}, nil
}

type streamTestSandbox struct {
	*fakeSandbox
}

func (s *streamTestSandbox) Exec(ctx context.Context, o runner.ExecOpts) error {
	if len(o.Argv) > 0 && o.Argv[0] == "claude" {
		return s.live(ctx, o.Argv, o)
	}
	return s.fakeSandbox.Exec(ctx, o)
}
