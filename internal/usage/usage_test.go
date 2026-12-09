package usage

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestScanClaudeCountsEachMessageOnce(t *testing.T) {
	recs, _, err := ScanClaude("testdata/claude", time.Time{})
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
	recs, _, err := ScanCodex("testdata/codex", time.Time{})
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
	recs, _, err := ScanClaude("testdata/claude", time.Now().Add(time.Hour))
	if err != nil || len(recs) != 0 {
		t.Fatalf("recs = %v, err = %v", recs, err)
	}
	if recs, _, err := ScanClaude("testdata/no-existe", time.Time{}); err != nil || len(recs) != 0 {
		t.Fatalf("una carpeta inexistente no es error: %v %v", recs, err)
	}
}

const brief = `{"type":"user","timestamp":"2026-12-04T10:00:00Z","message":{"role":"user","content":"# Rol: implementer · SquadronAI\n- Referencia: AI-700"}}` + "\n"

func reply(id, model string, in, out int, at string) string {
	return fmt.Sprintf(`{"type":"assistant","timestamp":%q,"message":{"id":%q,"model":%q,"usage":{"input_tokens":%d,"output_tokens":%d}}}`, at, id, model, in, out) + "\n"
}

// Una sesión que cambia de modelo da un registro por modelo: si todo se
// cobrara al precio del último, el costo de la tarea saldría mal.
func TestScanClaudeSplitsByModel(t *testing.T) {
	dir := t.TempDir()
	log := brief +
		reply("m1", "claude-opus-5-5", 100, 10, "2026-12-04T10:00:05Z") +
		reply("m2", "claude-haiku-5-5", 2000, 200, "2026-12-04T10:00:09Z") +
		reply("m3", "claude-opus-5-5", 300, 30, "2026-12-04T10:00:20Z")
	path := filepath.Join(dir, "s.jsonl")
	if err := os.WriteFile(path, []byte(log), 0o600); err != nil {
		t.Fatal(err)
	}
	recs, skipped, err := ScanClaude(dir, time.Time{})
	if err != nil || len(skipped) != 0 || len(recs) != 2 {
		t.Fatalf("recs = %+v, skipped = %v, err = %v", recs, skipped, err)
	}
	opus, haiku := recs[0], recs[1]
	if opus.Model != "claude-opus-5-5" || opus.Source != path || opus.Calls != 2 || opus.InputTokens != 400 || opus.OutputTokens != 40 {
		t.Fatalf("opus = %+v", opus)
	}
	if haiku.Model != "claude-haiku-5-5" || haiku.Source != path+"#claude-haiku-5-5" || haiku.InputTokens != 2000 || haiku.Ref != "AI-700" {
		t.Fatalf("haiku = %+v", haiku)
	}
}

// La carpeta de registros, o una de sus subcarpetas, puede ser un enlace
// simbólico: hay que seguirlo, o el consumo sale en cero.
func TestScanFollowsSymlinks(t *testing.T) {
	real, root := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(real, "s.jsonl"), []byte(brief+reply("m1", "claude-opus-5-5", 100, 10, "2026-12-04T10:00:05Z")), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, filepath.Join(root, "proyecto")); err != nil {
		t.Fatal(err)
	}
	// Un enlace que apunta a su propia carpeta no cuelga la lectura.
	if err := os.Symlink(root, filepath.Join(root, "bucle")); err != nil {
		t.Fatal(err)
	}
	if recs, _, err := ScanClaude(root, time.Time{}); err != nil || len(recs) != 1 {
		t.Fatalf("subcarpeta enlazada: recs = %+v, err = %v", recs, err)
	}
	link := filepath.Join(t.TempDir(), "projects")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	if recs, _, err := ScanClaude(link, time.Time{}); err != nil || len(recs) != 1 {
		t.Fatalf("raíz enlazada: recs = %+v, err = %v", recs, err)
	}
}

// Un registro que no se puede leer se salta y se informa; los demás cuentan.
func TestScanSkipsUnreadableLogs(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "bien.jsonl"), []byte(brief+reply("m1", "claude-opus-5-5", 100, 10, "2026-12-04T10:00:05Z")), 0o600); err != nil {
		t.Fatal(err)
	}
	bad := filepath.Join(dir, "sin-permiso.jsonl")
	if err := os.WriteFile(bad, []byte(brief), 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(bad, 0o600) })
	recs, skipped, err := ScanClaude(dir, time.Time{})
	if err != nil || len(recs) != 1 || len(skipped) != 1 || !strings.Contains(skipped[0], "sin-permiso.jsonl") {
		t.Fatalf("recs = %+v, skipped = %v, err = %v", recs, skipped, err)
	}
}
