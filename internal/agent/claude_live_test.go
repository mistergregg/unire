package agent

import (
	"io"
	"testing"
)

// started tells the driver Claude has taken the messages written so far.
func started(d *claudeLive) {
	d.mu.Lock()
	var ids []string
	for id := range d.state {
		ids = append(ids, id)
	}
	d.mu.Unlock()
	for _, id := range ids {
		d.Line(`{"type":"command_lifecycle","command_uuid":"` + id + `","state":"started"}`)
	}
}

// The order Claude Code 2.1 writes these in when the agent starts a background
// agent and ends its turn: the run must not count as done until the turn that
// reports the background agent's result has ended.
func TestClaudeLiveWaitsForBackgroundTasks(t *testing.T) {
	_, drv, err := claude{}.StartLive(LiveOptions{Mode: HandsOff})
	if err != nil {
		t.Fatal(err)
	}
	d := drv.(*claudeLive)
	if err := d.Begin(io.Discard, "review it"); err != nil {
		t.Fatal(err)
	}
	started(d)
	steps := []struct {
		line string
		done bool
	}{
		{`{"type":"system","subtype":"init","session_id":"s"}`, false},
		{`{"type":"system","subtype":"background_tasks_changed","tasks":[{"task_id":"a1","task_type":"local_agent"}]}`, false},
		{`{"type":"system","subtype":"task_started","task_id":"a1","is_backgrounded":true}`, false},
		{`{"type":"assistant","message":{"content":[{"type":"text","text":"A reviewer is looking."}]}}`, false},
		{`{"type":"result","subtype":"success","result":"A reviewer is looking."}`, false}, // the reviewer still works
		{`{"type":"system","subtype":"task_updated","task_id":"a1","patch":{"status":"completed"}}`, false},
		{`{"type":"system","subtype":"task_notification","task_id":"a1","status":"completed"}`, false},
		{`{"type":"system","subtype":"background_tasks_changed","tasks":[]}`, false}, // its report is still to come
		{`{"type":"system","subtype":"init","session_id":"s"}`, false},
		{`{"type":"assistant","message":{"content":[{"type":"text","text":"The reviewer found nothing."}]}}`, false},
		{`{"type":"result","subtype":"success","result":"The reviewer found nothing.","origin":{"kind":"task-notification"}}`, true},
	}
	for i, s := range steps {
		d.Line(s.line)
		if got := d.Done(); got != s.done {
			t.Fatalf("after line %d (%s): Done = %v, want %v", i, s.line, got, s.done)
		}
	}
}

// A task that finishes within the turn that started it is reported in a turn of
// its own all the same.
func TestClaudeLiveBackgroundTaskFinishedBeforeTheTurnEnded(t *testing.T) {
	_, drv, _ := claude{}.StartLive(LiveOptions{Mode: HandsOff})
	d := drv.(*claudeLive)
	_ = d.Begin(io.Discard, "x")
	started(d)
	for _, l := range []string{
		`{"type":"system","subtype":"background_tasks_changed","tasks":[{"task_id":"a1"}]}`,
		`{"type":"system","subtype":"task_started","task_id":"a1","is_backgrounded":true}`,
		`{"type":"system","subtype":"task_notification","task_id":"a1","status":"completed"}`,
		`{"type":"system","subtype":"background_tasks_changed","tasks":[]}`,
		`{"type":"result","subtype":"success","result":"launched."}`,
	} {
		d.Line(l)
	}
	if d.Done() {
		t.Fatal("done before the turn reporting the task")
	}
	d.Line(`{"type":"result","subtype":"success","result":"pong","origin":{"kind":"task-notification"}}`)
	if !d.Done() {
		t.Fatal("not done after the report")
	}
}

// Two background agents finish; Claude reports both in one turn, or folds a
// notification into a turn that is already running. Neither may leave the run
// waiting for a report that will never come.
func TestClaudeLiveReportCoversEveryNotification(t *testing.T) {
	_, drv, _ := claude{}.StartLive(LiveOptions{Mode: HandsOff})
	d := drv.(*claudeLive)
	_ = d.Begin(io.Discard, "x")
	started(d)
	for _, l := range []string{
		`{"type":"system","subtype":"background_tasks_changed","tasks":[{"task_id":"a1"},{"task_id":"a2"}]}`,
		`{"type":"system","subtype":"task_started","task_id":"a1","is_backgrounded":true}`,
		`{"type":"system","subtype":"task_started","task_id":"a2","is_backgrounded":true}`,
		`{"type":"result","subtype":"success","result":"launched."}`,
		`{"type":"system","subtype":"task_notification","task_id":"a1","status":"completed"}`,
		`{"type":"system","subtype":"task_notification","task_id":"a2","status":"completed"}`,
		`{"type":"system","subtype":"background_tasks_changed","tasks":[]}`,
		`{"type":"system","subtype":"init","session_id":"s"}`,
	} {
		d.Line(l)
	}
	if d.Done() {
		t.Fatal("done before the report")
	}
	d.Line(`{"type":"result","subtype":"success","result":"both found nothing.","origin":{"kind":"task-notification"}}`)
	if !d.Done() {
		t.Fatal("still waiting after one turn reported both")
	}
}

// Claude Code 2.1.325: a foreground subagent runs a command in the background.
// Both send task_notification when they end, but neither is reported in a turn
// of its own: the run is done when the agent's turn ends.
func TestClaudeLiveNotificationsWithoutAReport(t *testing.T) {
	_, drv, _ := claude{}.StartLive(LiveOptions{Mode: HandsOff})
	d := drv.(*claudeLive)
	_ = d.Begin(io.Discard, "x")
	started(d)
	for _, l := range []string{
		`{"type":"system","subtype":"init","session_id":"s"}`,
		`{"type":"system","subtype":"task_started","task_id":"a8","is_backgrounded":false,"task_type":"local_agent"}`,
		`{"type":"system","subtype":"background_tasks_changed","tasks":[{"task_id":"b0","task_type":"local_bash"}]}`,
		`{"type":"system","subtype":"task_started","task_id":"b0","owned_by_subagent":true,"is_backgrounded":true,"task_type":"local_bash"}`,
		`{"type":"system","subtype":"task_notification","task_id":"b0","status":"completed"}`,
		`{"type":"system","subtype":"background_tasks_changed","tasks":[]}`,
		`{"type":"system","subtype":"task_notification","task_id":"a8","status":"completed"}`,
	} {
		d.Line(l)
	}
	if d.Done() {
		t.Fatal("done before the turn ended")
	}
	d.Line(`{"type":"result","subtype":"success","result":"hi"}`)
	if !d.Done() {
		t.Fatal("still waiting for a report that never comes")
	}
}

// Claude Code 2.1.325 registers a plain foreground command that runs for a few
// seconds as a task, and sends task_notification when it ends. No report turn
// follows: the run is done when the turn ends.
func TestClaudeLiveForegroundCommandIsNotReported(t *testing.T) {
	_, drv, _ := claude{}.StartLive(LiveOptions{Mode: HandsOff})
	d := drv.(*claudeLive)
	_ = d.Begin(io.Discard, "x")
	started(d)
	for _, l := range []string{
		`{"type":"system","subtype":"init","session_id":"s"}`,
		`{"type":"system","subtype":"task_started","task_id":"bz","is_backgrounded":false,"task_type":"local_bash"}`,
		`{"type":"system","subtype":"task_notification","task_id":"bz","status":"completed"}`,
		`{"type":"result","subtype":"success","result":"ok"}`,
	} {
		d.Line(l)
	}
	if !d.Done() {
		t.Fatal("waiting for a report after a foreground command")
	}
}
