package usecases_test

import (
	"sort"
	"testing"
)

// modelCoverage counts, across the rapid.Check runs of a model-based test, which outcomes the
// commands produced and which model states were reached ("test your generators", Hughes section 4):
// a model test that never reaches the interesting states passes without testing anything. A nil
// *modelCoverage counts nothing, so the plain property and its coverage twin share one harness.
type modelCoverage struct {
	outcomes map[string]int
	states   map[string]int
}

func newModelCoverage() *modelCoverage {
	return &modelCoverage{outcomes: map[string]int{}, states: map[string]int{}}
}

// ran records one outcome of one command (e.g. "scan:applied", "void:after-handover").
func (c *modelCoverage) ran(outcome string) {
	if c != nil {
		c.outcomes[outcome]++
	}
}

// reached records the model state after a step.
func (c *modelCoverage) reached(state string) {
	if c != nil {
		c.states[state]++
	}
}

// require fails unless every outcome and every state was seen at least once.
func (c *modelCoverage) require(t *testing.T, outcomes, states []string) {
	t.Helper()
	var missing []string
	for _, o := range outcomes {
		if c.outcomes[o] == 0 {
			missing = append(missing, "outcome "+o)
		}
	}
	for _, s := range states {
		if c.states[s] == 0 {
			missing = append(missing, "state "+s)
		}
	}
	sort.Strings(missing)
	if len(missing) > 0 {
		t.Fatalf("generator never reached %v (outcomes %v, states %v)", missing, c.outcomes, c.states)
	}
	t.Logf("outcomes %v", c.outcomes)
	t.Logf("states %v", c.states)
}
