package workflow

import (
	"fmt"
	"strings"

	"github.com/mistergregg/unire/internal/agent"
)

const (
	repeatFailedLimit = 5
	repeatAnyLimit    = 10
	cycleFailRepeats  = 3
	cycleAnyRepeats   = 4
	maxLoopHistory    = 24
)

// LoopError reports that an agent was stopped because it got stuck repeating
// the same step without making progress.
type LoopError struct {
	Reason string
}

func (e *LoopError) Error() string {
	return "stopped: " + e.Reason
}

type toolStep struct {
	key     string
	label   string
	done    bool
	failed  bool
	mutates bool
}

// loopDetector watches discrete tool steps and flags when an agent repeats the
// same failing action, the same action overall, or a short cycle without
// making file changes.
type loopDetector struct {
	steps []toolStep
}

func (d *loopDetector) reset() {
	d.steps = nil
}

func (d *loopDetector) record(te agent.ToolEvent) string {
	if te.Changed {
		d.reset()
		return ""
	}
	if te.Done {
		matched := false
		for i := len(d.steps) - 1; i >= 0; i-- {
			if !d.steps[i].done && (te.Key == "" || d.steps[i].key == te.Key) {
				d.steps[i].done = true
				d.steps[i].failed = te.Failed
				matched = true
				if d.steps[i].mutates && !te.Failed {
					d.reset()
					return ""
				}
				break
			}
		}
		if !matched {
			if te.Key == "" {
				return ""
			}
			if te.Mutates && !te.Failed {
				d.reset()
				return ""
			}
			d.steps = append(d.steps, toolStep{
				key:     te.Key,
				label:   te.Label,
				done:    true,
				failed:  te.Failed,
				mutates: te.Mutates,
			})
		}
	} else {
		if te.Key == "" {
			return ""
		}
		d.steps = append(d.steps, toolStep{
			key:     te.Key,
			label:   te.Label,
			mutates: te.Mutates,
		})
	}
	if len(d.steps) > maxLoopHistory {
		d.steps = append([]toolStep(nil), d.steps[len(d.steps)-maxLoopHistory:]...)
	}
	return d.check()
}

func (d *loopDetector) check() string {
	n := len(d.steps)
	if n >= repeatFailedLimit {
		tail := d.steps[n-repeatFailedLimit:]
		if allSameKey(tail) && allFailed(tail) {
			return fmt.Sprintf("the agent repeated the same failing step %d times without progress (%s)", repeatFailedLimit, stepLabel(tail[0]))
		}
	}
	if n >= repeatAnyLimit {
		tail := d.steps[n-repeatAnyLimit:]
		if allSameKey(tail) {
			return fmt.Sprintf("the agent repeated the same step %d times without progress (%s)", repeatAnyLimit, stepLabel(tail[0]))
		}
	}
	for p := 2; p <= 3; p++ {
		if n >= p*cycleFailRepeats {
			tail := d.steps[n-p*cycleFailRepeats:]
			if repeatsPeriod(tail, p) && allFailed(tail) {
				return fmt.Sprintf("the agent got stuck in a repeating %d-step failing loop without progress (%s)", p, cycleLabel(tail[:p]))
			}
		}
		if n >= p*cycleAnyRepeats {
			tail := d.steps[n-p*cycleAnyRepeats:]
			if repeatsPeriod(tail, p) {
				return fmt.Sprintf("the agent got stuck in a repeating %d-step loop without progress (%s)", p, cycleLabel(tail[:p]))
			}
		}
	}
	return ""
}

func allSameKey(steps []toolStep) bool {
	if len(steps) == 0 {
		return false
	}
	first := steps[0].key
	for _, s := range steps[1:] {
		if s.key != first {
			return false
		}
	}
	return true
}

func allFailed(steps []toolStep) bool {
	for _, s := range steps {
		if !s.done || !s.failed {
			return false
		}
	}
	return true
}

func repeatsPeriod(steps []toolStep, p int) bool {
	if len(steps) < p*2 || allSameKey(steps[:p]) {
		return false
	}
	for i := p; i < len(steps); i++ {
		if steps[i].key != steps[i%p].key {
			return false
		}
	}
	return true
}

func stepLabel(s toolStep) string {
	if s.label != "" {
		return s.label
	}
	return s.key
}

func cycleLabel(cycle []toolStep) string {
	parts := make([]string, len(cycle))
	for i, s := range cycle {
		parts[i] = stepLabel(s)
	}
	return strings.Join(parts, " -> ")
}
