package matrix

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wsoham22/silent-truncation/internal/runner"
)

func reports() []*runner.Report {
	return []*runner.Report{
		{Client: "curl", Library: "curl", Version: "8", Results: []runner.Outcome{{Fault: "F02", Verdict: runner.Silent, Note: "a|b"}}},
		{Client: "openai-python", Library: "openai-python", Version: "3", Results: []runner.Outcome{{Fault: "F01", Verdict: runner.OK}}},
	}
}

func TestRenderOrdersClientsAndMarksCells(t *testing.T) {
	var b strings.Builder
	if err := Render(&b, reports()); err != nil {
		t.Fatal(err)
	}
	out := b.String()
	if !strings.HasPrefix(out, "| Fault | openai-python | curl |") {
		t.Fatalf("clients not in canonical order:\n%s", out)
	}
	if !strings.Contains(out, "| F01 disconnect | OK | — |") || !strings.Contains(out, "| F02 truncation | — | **SILENT** |") {
		t.Fatalf("cells wrong:\n%s", out)
	}
}

func TestNotesEscapesPipes(t *testing.T) {
	var b strings.Builder
	if err := Notes(&b, reports()); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(b.String(), `a\|b`) {
		t.Fatalf("pipe not escaped:\n%s", b.String())
	}
}

func TestInjectReplacesOnlyBetweenMarkers(t *testing.T) {
	path := filepath.Join(t.TempDir(), "README.md")
	before := "# Title\n\n" + StartMarker + "\nold table\n" + EndMarker + "\n\nTail stays.\n"
	if err := os.WriteFile(path, []byte(before), 0o644); err != nil {
		t.Fatal(err)
	}
	for range 2 { // idempotent
		if err := Inject(path, reports()); err != nil {
			t.Fatal(err)
		}
	}
	b, _ := os.ReadFile(path)
	got := string(b)
	if strings.Contains(got, "old table") || !strings.HasPrefix(got, "# Title\n\n"+StartMarker) ||
		!strings.HasSuffix(got, EndMarker+"\n\nTail stays.\n") || strings.Count(got, "| Fault |") != 1 {
		t.Fatalf("inject result:\n%s", got)
	}
}

func TestHTMLRendersCellsAndEscapesNotes(t *testing.T) {
	reps := reports()
	reps[0].Results[0].Note = `<script>alert(1)</script>`
	var b strings.Builder
	if err := HTML(&b, reps); err != nil {
		t.Fatal(err)
	}
	out := b.String()
	for _, want := range []string{`class="v silent"`, `class="v ok"`, "<b>1</b><span>silent", "openai-python<small>"} {
		if !strings.Contains(out, want) {
			t.Errorf("page missing %q", want)
		}
	}
	if strings.Contains(out, "<script>alert") {
		t.Error("note was not HTML-escaped")
	}
}

func TestInjectNeedsMarkers(t *testing.T) {
	path := filepath.Join(t.TempDir(), "README.md")
	os.WriteFile(path, []byte("no markers"), 0o644)
	if err := Inject(path, reports()); err == nil {
		t.Fatal("expected an error without markers")
	}
}
