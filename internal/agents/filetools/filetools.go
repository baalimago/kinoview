// Package filetools provides bounded wrappers over the clai file tools. A
// single tool result and one agent run each have a byte budget, so a large
// file or a broad search cannot resend megabytes of context on every model
// step. The ripgrep wrapper also drops the hidden-file option: an agent
// searching a home directory must never scan clai's own conversation store.
package filetools

import (
	"fmt"
	"maps"
	"sync"
	"unicode/utf8"

	"github.com/baalimago/clai/pkg/text/models"
	clai_tools "github.com/baalimago/clai/pkg/tools"
)

const (
	// MaxCatBytes caps one cat result.
	MaxCatBytes = 24 * 1024
	// MaxRowsBetweenBytes caps one rows_between result.
	MaxRowsBetweenBytes = 24 * 1024
	// MaxLSBytes caps one ls result.
	MaxLSBytes = 8 * 1024
	// MaxRGBytes caps one rg result.
	MaxRGBytes = 16 * 1024
	// DefaultRunBytes is the total tool-output budget for one agent run.
	DefaultRunBytes = 256 * 1024
)

// Budget is the shared output allowance for one agent run: every bounded
// file tool called by that agent consumes from the same counter.
type Budget struct {
	mu        sync.Mutex
	remaining int
}

// NewBudget builds a run budget of total bytes. Values <= 0 disable the
// cumulative limit while leaving the per-result caps in force.
func NewBudget(total int) *Budget {
	return &Budget{remaining: total}
}

// take claims up to want bytes and reports whether the run budget limited
// the claim.
func (b *Budget) take(want int) (int, bool) {
	if b == nil {
		return want, false
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.remaining <= 0 {
		return 0, true
	}
	if want > b.remaining {
		taken := b.remaining
		b.remaining = 0
		return taken, true
	}
	b.remaining -= want
	return want, false
}

// boundedTool clips one inner clai tool's output to a per-result cap and
// the shared run budget. It never mutates the provided input.
type boundedTool struct {
	inner      models.LLMTool
	maxBytes   int
	budget     *Budget
	dropHidden bool
}

// New returns the bounded file tool with the given canonical name over
// budget. The second result reports whether the name is known.
func New(name string, budget *Budget) (models.LLMTool, bool) {
	switch name {
	case "cat":
		return newBounded(clai_tools.Cat, MaxCatBytes, budget, false), true
	case "rows_between":
		return newBounded(clai_tools.RowsBetween, MaxRowsBetweenBytes, budget, false), true
	case "ls":
		return newBounded(clai_tools.LS, MaxLSBytes, budget, false), true
	case "rg":
		return newBounded(clai_tools.RipGrep, MaxRGBytes, budget, true), true
	}
	return nil, false
}

func newBounded(inner models.LLMTool, maxBytes int, budget *Budget, dropHidden bool) models.LLMTool {
	return &boundedTool{
		inner:      inner,
		maxBytes:   maxBytes,
		budget:     budget,
		dropHidden: dropHidden,
	}
}

func (t *boundedTool) Call(input models.Input) (string, error) {
	in := input
	if t.dropHidden {
		in = maps.Clone(input)
		delete(in, "hidden")
	}
	out, err := t.inner.Call(in)
	if err != nil {
		return "", err
	}
	return t.clip(out), nil
}

func (t *boundedTool) Specification() models.Specification {
	spec := t.inner.Specification()
	if t.dropHidden && spec.Inputs != nil {
		inputs := *spec.Inputs
		inputs.Properties = maps.Clone(spec.Inputs.Properties)
		delete(inputs.Properties, "hidden")
		spec.Inputs = &inputs
	}
	return spec
}

// clip bounds out to the per-result cap and the run budget. An ASCII-safe
// notice names the omitted byte count and the way forward.
func (t *boundedTool) clip(out string) string {
	want := min(len(out), t.maxBytes)
	if want == 0 && len(out) == 0 {
		return out
	}
	taken, budgetLimited := t.budget.take(want)
	if taken >= len(out) {
		return out
	}
	kept := utf8Boundary(out, taken)
	omitted := len(out) - kept
	hint := "narrow the path or pattern, or page with rows_between"
	if budgetLimited && kept < want {
		hint = "run output budget exhausted; finish the task with what you have"
	}
	return out[:kept] + fmt.Sprintf(
		"\n[... filetools truncated: showing %d of %d bytes (%d omitted); %s]",
		kept, len(out), omitted, hint,
	)
}

// utf8Boundary steps back to a rune start so truncation never emits a broken
// UTF-8 sequence.
func utf8Boundary(s string, n int) int {
	if n >= len(s) {
		return len(s)
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return n
}
