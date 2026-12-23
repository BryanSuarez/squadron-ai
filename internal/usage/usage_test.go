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

// Si el tech lead recortó el puntero, la tarea sale del archivo del encargo.
func TestIdentifyFindsTheTaskInTheBrief(t *testing.T) {
	brief := filepath.Join(t.TempDir(), "AI-947-data-analyst-1.md")
	if err := os.WriteFile(brief, []byte("# Rol: data-analyst · SquadronAI\n\n## Tarea\n\n- Referencia: AI-947\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ name, text, ref string }{
		{"puntero completo", "# Rol: reviewer · SquadronAI\n\n- Referencia: AI-1\n\nTu encargo completo está en `" + brief + "`.", "AI-1"},
		{"puntero recortado", "# Rol: data-analyst · SquadronAI\n\nTu encargo completo está en `" + brief + "`.", "AI-947"},
		{"encargo borrado", "# Rol: data-analyst · SquadronAI\n\nTu encargo completo está en `/no/existe.md`.", ""},
	} {
		if _, ref, ok := identify(c.text); !ok || ref != c.ref {
			t.Errorf("%s: ref = %q, ok = %v; se esperaba %q", c.name, ref, ok, c.ref)
		}
	}
}

// claudeRun es un comando y su salida, como los guarda Claude Code.
func claudeRun(id, command, at, output string) string {
	return fmt.Sprintf(`{"type":"assistant","timestamp":"2026-12-04T%[1]s.000Z","message":{"role":"assistant","content":[{"type":"tool_use","id":%[2]q,"name":"Bash","input":{"command":%[3]s}}]}}`+"\n"+
		`{"type":"user","timestamp":"2026-12-04T%[1]s.000Z","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":%[2]q,"content":%[4]s}]}}`,
		at, id, strconv.Quote(command), strconv.Quote(output))
}

// codexRun es un comando y su salida, como los guarda Codex.
func codexRun(id, command, output string) string {
	return fmt.Sprintf(`{"timestamp":"2026-12-04T03:00:00.000Z","payload":{"type":"custom_tool_call","call_id":%[1]q,"name":"exec","input":%[2]s}}`+"\n"+
		`{"timestamp":"2026-12-04T03:00:00.000Z","payload":{"type":"custom_tool_call_output","call_id":%[1]q,"output":[{"type":"input_text","text":%[3]s}]}}`,
		id, strconv.Quote(command), strconv.Quote(output))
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
	log := strings.Join([]string{
		`{"type":"user","timestamp":"2026-12-04T03:00:00.000Z","message":{"role":"user","content":"trabaja AI-1 con la squad"}}`,
		asst("m1", 100, 10, "00:10"), // justo antes de la primera marca: es de la primera tarea
		claudeRun("c1", "sq task add -kind issue -ref AI-1 && sq task list", "03:00:11", `{"queue": [{"thread": "`+a+`"}, {"thread": "`+b+`"}]}`), // un listado no dice en cuál trabaja
		asst("m2", 200, 20, "00:20"),
		claudeRun("c2", "sq task move -id 1 -to analyzing", "03:00:21", `{"task": {"ref": "AI-1", "thread": "`+a+`"}}`),
		asst("m3", 300, 30, "00:30"),
		asst("m3", 300, 35, "00:31"), // el mismo mensaje repetido: vale el último, una vez
		claudeRun("c3", "sq delegate -role team-pr-reviewer -task 2 -catalog c.json", "03:00:32", `{"task": {"thread": "`+b+`"}}`),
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
	log := strings.Join([]string{
		`{"payload":{"type":"turn_context","model":"gpt-6.2-sol"}}`,
		`{"payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"revisa los PRs pendientes"}]}}`,
		total(1000, 400, 50), // 600 nuevos antes de la marca: van a la primera tarea
		codexRun("c1", "sq task classify -id 1 -type report", `{"thread": "`+Mark("AI-1", created)+`"}`),
		total(3000, 1400, 150),
		codexRun("c2", "sq task show -id 9", `{"thread": "`+Mark("AI-9", created)+`"}`), // consultar otra no cambia de tarea
		codexRun("c3", "sq task move -id 2 -to analyzing", `{"thread": "`+Mark("AI-2", created)+`"}`),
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

// Mirar una tarea no es dirigirla: una conversación que la consulta, o que lee
// el hilo de la squad, no le carga su consumo. Pasó con AI-947: una consulta
// le cobró 2 millones de tokens ajenos y la dejó sin presupuesto.
func TestScanIgnoresThreadsThatOnlyLook(t *testing.T) {
	m := Mark("AI-947", time.UnixMilli(1765000000000))
	claude, codex := t.TempDir(), t.TempDir()
	log := strings.Join([]string{
		`{"type":"user","timestamp":"2026-12-04T03:00:00.000Z","message":{"role":"user","content":"revisa cómo va AI-947"}}`,
		`{"type":"assistant","timestamp":"2026-12-04T03:00:01.000Z","message":{"id":"m1","model":"claude-opus-5-6","usage":{"input_tokens":2000000,"output_tokens":90000}}}`,
		claudeRun("c1", "sq task show -id 10", "03:00:02", `{"thread": "`+m+`"}`),
		// El hilo de la squad, leído con otra herramienta: trae el comando y
		// la marca en el texto, pero no los corrió esta conversación.
		`{"type":"assistant","timestamp":"2026-12-04T03:00:03.000Z","message":{"role":"assistant","content":[{"type":"tool_use","id":"c2","name":"t3_thread_read","input":{"threadId":"x"}}]}}`,
		`{"type":"user","timestamp":"2026-12-04T03:00:04.000Z","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"c2","content":"$ sq task move -id 10 -to analyzing ` + m + `"}]}}`,
	}, "\n")
	if err := os.WriteFile(filepath.Join(claude, "mira.jsonl"), []byte(log), 0o600); err != nil {
		t.Fatal(err)
	}
	log = strings.Join([]string{
		`{"payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"revisa cómo va AI-947"}]}}`,
		codexRun("c1", "sq task show -id 10", `{"thread": "`+m+`"}`),
		`{"payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":5000,"output_tokens":50}}}}`,
	}, "\n")
	if err := os.WriteFile(filepath.Join(codex, "rollout-mira.jsonl"), []byte(log), 0o600); err != nil {
		t.Fatal(err)
	}
	if recs, _, err := ScanClaude(claude, time.Time{}); err != nil || len(recs) != 0 {
		t.Fatalf("Claude: recs = %+v, err = %v", recs, err)
	}
	if recs, _, err := ScanCodex(codex, time.Time{}); err != nil || len(recs) != 0 {
		t.Fatalf("Codex: recs = %+v, err = %v", recs, err)
	}
}

// Si una conversación larga termina dirigiendo una tarea, se le cobra lo de
// los últimos minutos (leerla, leer la skill), no todo lo que se habló antes.
func TestScanDropsTheTalkBeforeTheTask(t *testing.T) {
	dir := t.TempDir()
	asst := func(id, at string, in int) string {
		return fmt.Sprintf(`{"type":"assistant","timestamp":"2026-12-04T%s.000Z","message":{"id":%q,"model":"claude-opus-5-6","usage":{"input_tokens":%d}}}`, at, id, in)
	}
	log := strings.Join([]string{
		`{"type":"user","timestamp":"2026-12-04T03:00:00.000Z","message":{"role":"user","content":"hola"}}`,
		asst("m1", "03:00:00", 900000), // una hora antes, de otro tema
		asst("m2", "03:55:00", 100),    // lee la tarea
		claudeRun("c1", "sq task add -kind issue -ref AI-1 -title X", "04:00:00", `{"thread": "`+Mark("AI-1", time.UnixMilli(1765000000000))+`"}`),
		asst("m3", "04:01:00", 20),
	}, "\n")
	if err := os.WriteFile(filepath.Join(dir, "largo.jsonl"), []byte(log), 0o600); err != nil {
		t.Fatal(err)
	}
	recs, _, err := ScanClaude(dir, time.Time{})
	if err != nil || len(recs) != 1 || recs[0].InputTokens != 120 || recs[0].Calls != 2 {
		t.Fatalf("recs = %+v, err = %v", recs, err)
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
