package usage

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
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

// El hilo del tech lead no empieza con un encargo: se reconoce por la marca
// que sq imprime, y su consumo se reparte entre las tareas que atendió.
func TestScanClaudeChargesTheLeadThread(t *testing.T) {
	dir := t.TempDir()
	created := time.UnixMilli(1765000000000)
	a, b := Mark("AI-1", created), Mark("org/repo#7", created)
	asst := func(id string, in, out int, at string) string {
		return fmt.Sprintf(`{"type":"assistant","timestamp":"2026-12-04T03:%s.000Z","message":{"id":%q,"model":"claude-opus-5-5","usage":{"input_tokens":%d,"cache_read_input_tokens":1000,"output_tokens":%d}}}`, at, id, in, out)
	}
	result := func(text string) string {
		return `{"type":"user","message":{"role":"user","content":[{"type":"tool_result","content":` + strconv.Quote(text) + `}]}}`
	}
	log := strings.Join([]string{
		`{"type":"user","timestamp":"2026-12-04T03:00:00.000Z","message":{"role":"user","content":"trabaja AI-1 con la squad"}}`,
		asst("m1", 100, 10, "00:10"), // antes de la primera marca: es de la primera tarea
		result(`{"queue": [{"thread": "` + a + `"}, {"thread": "` + b + `"}]}`), // un listado no dice en cuál trabaja
		asst("m2", 200, 20, "00:20"),
		result(`{"task": {"ref": "AI-1", "thread": "` + a + `"}}`),
		asst("m3", 300, 30, "00:30"),
		asst("m3", 300, 35, "00:31"), // el mismo mensaje repetido: vale el último, una vez
		result(`{"task": {"thread": "` + b + `"}}`),
		asst("m4", 400, 40, "00:40"),
	}, "\n")
	if err := os.WriteFile(filepath.Join(dir, "lead.jsonl"), []byte(log), 0o600); err != nil {
		t.Fatal(err)
	}
	recs, skipped, err := ScanClaude(dir, time.Time{})
	if err != nil || len(skipped) != 0 || len(recs) != 2 {
		t.Fatalf("recs = %+v, skipped = %v, err = %v", recs, skipped, err)
	}
	first, second := recs[0], recs[1]
	if first.Ref != "AI-1" || first.Role != LeadRole || first.InputTokens != 600 || first.OutputTokens != 65 || first.Calls != 3 || first.TaskStamp != 1765000000000 {
		t.Fatalf("AI-1 = %+v", first)
	}
	if second.Ref != "org/repo#7" || second.InputTokens != 400 || second.OutputTokens != 40 || second.CachedTokens != 1000 {
		t.Fatalf("org/repo#7 = %+v", second)
	}
	if first.Source == second.Source {
		t.Fatal("cada tarea necesita su propia fuente o una pisa a la otra al guardar")
	}
}

func TestScanCodexChargesTheLeadThread(t *testing.T) {
	dir := t.TempDir()
	created := time.UnixMilli(1765000000000)
	total := func(in, cached, out int) string {
		return fmt.Sprintf(`{"timestamp":"2026-12-04T03:00:00.000Z","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":%d,"cached_input_tokens":%d,"output_tokens":%d}}}}`, in, cached, out)
	}
	output := func(m string) string {
		return `{"payload":{"type":"function_call_output","output":` + strconv.Quote(`{"thread": "`+m+`"}`) + `}}`
	}
	log := strings.Join([]string{
		`{"payload":{"type":"turn_context","model":"gpt-6.2-sol"}}`,
		`{"payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"revisa los PRs pendientes"}]}}`,
		total(1000, 400, 50), // 600 nuevos antes de la marca: van a la primera tarea
		output(Mark("AI-1", created)),
		total(3000, 1400, 150),
		output(Mark("AI-2", created)),
		total(3500, 1500, 250),
	}, "\n")
	if err := os.WriteFile(filepath.Join(dir, "rollout-lead.jsonl"), []byte(log), 0o600); err != nil {
		t.Fatal(err)
	}
	recs, _, err := ScanCodex(dir, time.Time{})
	if err != nil || len(recs) != 2 {
		t.Fatalf("recs = %+v, err = %v", recs, err)
	}
	if r := recs[0]; r.Ref != "AI-1" || r.Model != "gpt-6.2-sol" || r.InputTokens != 1600 || r.CachedTokens != 1400 || r.OutputTokens != 150 {
		t.Fatalf("AI-1 = %+v", r)
	}
	if r := recs[1]; r.Ref != "AI-2" || r.InputTokens != 400 || r.CachedTokens != 100 || r.OutputTokens != 100 {
		t.Fatalf("AI-2 = %+v", r)
	}
}

// Una conversación que no le preguntó nada a sq sigue sin contarse.
func TestScanIgnoresThreadsWithoutAMark(t *testing.T) {
	recs, _, err := ScanClaude("testdata/claude", time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range recs {
		if r.Role == LeadRole {
			t.Fatalf("no debía haber hilos de tech lead: %+v", r)
		}
	}
}
