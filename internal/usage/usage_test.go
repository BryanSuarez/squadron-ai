package usage

import (
	"testing"
	"time"
)

func TestScanClaudeCountsEachMessageOnce(t *testing.T) {
	recs, err := ScanClaude("testdata/claude", time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	if len(recs) != 1 {
		t.Fatalf("se esperaba solo el registro de la squad, got %+v", recs)
	}
	r := recs[0]
	if r.Role != "planner" || r.Ref != "AI-611" || r.Model != "claude-opus-5-5" || r.Provider != "claudeAgent" {
		t.Fatalf("got %+v", r)
	}
	// msg_1 aparece dos veces (un bloque por línea) y cuenta una.
	if r.Calls != 2 || r.InputTokens != 1015 || r.CachedTokens != 11000 || r.OutputTokens != 500 {
		t.Fatalf("tokens = %+v", r)
	}
	if got := r.FinishedAt.Sub(r.StartedAt); got != 27*time.Second {
		t.Fatalf("duración = %v", got)
	}
}

func TestScanCodexUsesTheLastTotal(t *testing.T) {
	recs, err := ScanCodex("testdata/codex", time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	if len(recs) != 1 {
		t.Fatalf("se esperaba solo el registro de la squad, got %+v", recs)
	}
	r := recs[0]
	if r.Role != "planner" || r.Ref != "AI-611" || r.Model != "gpt-6.2-sol" {
		t.Fatalf("got %+v", r)
	}
	if r.InputTokens != 100 || r.CachedTokens != 1300 || r.OutputTokens != 88 || r.Calls != 2 {
		t.Fatalf("tokens = %+v", r)
	}
}

func TestSinceFiltersOldFiles(t *testing.T) {
	recs, err := ScanClaude("testdata/claude", time.Now().Add(time.Hour))
	if err != nil || len(recs) != 0 {
		t.Fatalf("recs = %v, err = %v", recs, err)
	}
	if recs, err := ScanClaude("testdata/no-existe", time.Time{}); err != nil || len(recs) != 0 {
		t.Fatalf("una carpeta inexistente no es error: %v %v", recs, err)
	}
}
