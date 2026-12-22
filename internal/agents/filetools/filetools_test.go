package filetools

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/baalimago/clai/pkg/text/models"
)

type fakeTool struct {
	name   string
	output string
	lastIn models.Input
}

func (f *fakeTool) Call(input models.Input) (string, error) {
	f.lastIn = input
	return f.output, nil
}

func (f *fakeTool) Specification() models.Specification {
	return models.Specification{
		Name: f.name,
		Inputs: &models.InputSchema{
			Type: "object",
			Properties: map[string]models.ParameterObject{
				"hidden": {Type: "boolean", Description: "search hidden"},
				"path":   {Type: "string", Description: "path"},
			},
		},
	}
}

func TestNew_KnownNamesAndRGHidesHidden(t *testing.T) {
	for _, name := range []string{"cat", "rows_between", "ls", "rg"} {
		tool, ok := New(name, NewBudget(DefaultRunBytes))
		if !ok {
			t.Fatalf("New(%q) not found", name)
		}
		if got := tool.Specification().Name; got != name {
			t.Errorf("New(%q) spec name = %q", name, got)
		}
	}
	if _, ok := New("write_file", NewBudget(DefaultRunBytes)); ok {
		t.Error("New(write_file) must not be bounded here")
	}

	rg, _ := New("rg", NewBudget(DefaultRunBytes))
	if _, ok := rg.Specification().Inputs.Properties["hidden"]; ok {
		t.Error("rg specification still exposes hidden")
	}
	cat, _ := New("cat", NewBudget(DefaultRunBytes))
	if _, ok := cat.Specification().Inputs.Properties["file"]; !ok {
		t.Error("cat specification lost its file property")
	}
}

func TestBounded_TruncatesLargeResult(t *testing.T) {
	inner := &fakeTool{name: "cat", output: strings.Repeat("a", 100)}
	tool := newBounded(inner, 20, NewBudget(1000), false)
	out, err := tool.Call(models.Input{"file": "f"})
	if err != nil {
		t.Fatalf("Call: %v", err)
	}
	if !strings.HasPrefix(out, strings.Repeat("a", 20)+"\n[... filetools truncated:") {
		t.Fatalf("output not clipped at 20 bytes: %q", out)
	}
	for _, want := range []string{"showing 20 of 100 bytes", "80 omitted"} {
		if !strings.Contains(out, want) {
			t.Errorf("notice %q missing %q", out, want)
		}
	}
}

func TestBounded_SmallResultUnchanged(t *testing.T) {
	inner := &fakeTool{name: "ls", output: "a\nb\n"}
	tool := newBounded(inner, 100, NewBudget(100), false)
	out, err := tool.Call(models.Input{})
	if err != nil {
		t.Fatalf("Call: %v", err)
	}
	if out != "a\nb\n" {
		t.Errorf("small output = %q, want unchanged", out)
	}
}

func TestBounded_SharedRunBudgetLimitsSecondCall(t *testing.T) {
	budget := NewBudget(30)
	inner := &fakeTool{name: "cat", output: strings.Repeat("x", 50)}
	tool := newBounded(inner, 20, budget, false)

	first, _ := tool.Call(models.Input{})
	if !strings.Contains(first, "showing 20 of 50 bytes") {
		t.Fatalf("first call = %q, want 20 bytes shown", first)
	}
	second, _ := tool.Call(models.Input{})
	if !strings.HasPrefix(second, strings.Repeat("x", 10)+"\n") {
		t.Fatalf("second call = %q, want remaining 10 bytes", second)
	}
	if !strings.Contains(second, "run output budget exhausted") {
		t.Errorf("second call must explain the budget limit: %q", second)
	}
	third, _ := tool.Call(models.Input{})
	if !strings.Contains(third, "showing 0 of 50 bytes") ||
		!strings.Contains(third, "run output budget exhausted") {
		t.Errorf("exhausted call = %q, want zero shown and budget notice", third)
	}
}

func TestBounded_RgDropsHiddenInput(t *testing.T) {
	inner := &fakeTool{name: "rg", output: "hit"}
	tool := newBounded(inner, 100, NewBudget(100), true)
	input := models.Input{"pattern": "x", "hidden": true}
	if _, err := tool.Call(input); err != nil {
		t.Fatalf("Call: %v", err)
	}
	if _, ok := inner.lastIn["hidden"]; ok {
		t.Errorf("hidden reached inner tool: %v", inner.lastIn)
	}
	if inner.lastIn["pattern"] != "x" {
		t.Errorf("pattern lost: %v", inner.lastIn)
	}
	if input["hidden"] != true {
		t.Error("Call mutated the caller's input")
	}
}

func TestBounded_UTF8Boundary(t *testing.T) {
	inner := &fakeTool{name: "cat", output: strings.Repeat("å", 40)}
	tool := newBounded(inner, 21, NewBudget(100), false)
	out, err := tool.Call(models.Input{})
	if err != nil {
		t.Fatalf("Call: %v", err)
	}
	if !utf8.ValidString(out) {
		t.Fatalf("output is not valid UTF-8: %q", out)
	}
	if strings.Count(out, "å") != 10 {
		t.Errorf("kept %d runes, want 10 (20 bytes at boundary 21)", strings.Count(out, "å"))
	}
}
