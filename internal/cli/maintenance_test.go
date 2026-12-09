package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// sq backup deja una copia que se puede abrir y conserva solo las últimas.
func TestBackupKeepsTheLatest(t *testing.T) {
	dir := t.TempDir()
	db, backups := filepath.Join(dir, "sq.db"), filepath.Join(dir, "copias")
	if r := run(t, "", "task", "add", "-db", db, "-kind", "issue", "-ref", "AI-1", "-title", "T"); r.code != 0 {
		t.Fatalf("code %d: %s", r.code, r.stderr)
	}
	// Dos respaldos viejos: con -keep 2 queda el nuevo y el más reciente de ellos.
	if err := os.MkdirAll(backups, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"squadron-20200101-000000.db", "squadron-20200102-000000.db"} {
		if err := os.WriteFile(filepath.Join(backups, name), []byte("viejo"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	r := run(t, "", "backup", "-db", db, "-dir", backups, "-keep", "2")
	if r.code != 0 {
		t.Fatalf("code %d: %s", r.code, r.stderr)
	}
	var out struct {
		Backup  string
		Removed []string
	}
	if err := json.Unmarshal([]byte(r.stdout), &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Removed) != 1 || !strings.HasSuffix(out.Removed[0], "squadron-20200101-000000.db") {
		t.Fatalf("debía borrar solo el más viejo: %v", out.Removed)
	}
	// La copia es una base de sq completa.
	if r := run(t, "", "task", "show", "-db", out.Backup, "-id", "1"); r.code != 0 || !strings.Contains(r.stdout, "AI-1") {
		t.Fatalf("la copia no tiene la tarea: code %d: %s %s", r.code, r.stdout, r.stderr)
	}
	if r := run(t, "", "backup", "-db", db, "-dir", backups, "-keep", "-1"); r.code != 2 {
		t.Fatalf("-keep negativo es un error de uso: code %d", r.code)
	}
}

// sq clean borra solo los .md viejos de briefs y reviews; nunca la base, la
// configuración ni las credenciales que viven al lado.
func TestCleanOnlyTouchesOldDrafts(t *testing.T) {
	dir := t.TempDir()
	db := filepath.Join(dir, "sq.db")
	old := time.Now().Add(-60 * 24 * time.Hour)
	write := func(rel string, aged bool) string {
		t.Helper()
		p := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		if aged {
			if err := os.Chtimes(p, old, old); err != nil {
				t.Fatal(err)
			}
		}
		return p
	}
	goes := []string{write("briefs/viejo.md", true), write("reviews/viejo.md", true)}
	stays := []string{
		write("briefs/nuevo.md", false),
		write("briefs/viejo.txt", true),
		write("briefs/sub/viejo.md", true),
		write("linear.key", true),
		write("squadron.yaml", true),
		write("sq.db", true),
		write("otra/viejo.md", true),
	}
	r := run(t, "", "clean", "-db", db, "-dry-run")
	if r.code != 0 || !strings.Contains(r.stdout, `"removed": 2`) {
		t.Fatalf("code %d: %s %s", r.code, r.stdout, r.stderr)
	}
	for _, p := range goes {
		if _, err := os.Stat(p); err != nil {
			t.Fatalf("-dry-run no debe borrar %s", p)
		}
	}
	if r := run(t, "", "clean", "-db", db); r.code != 0 || !strings.Contains(r.stdout, `"removed": 2`) {
		t.Fatalf("code %d: %s %s", r.code, r.stdout, r.stderr)
	}
	for _, p := range goes {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Fatalf("debía borrar %s", p)
		}
	}
	for _, p := range stays {
		if _, err := os.Stat(p); err != nil {
			t.Fatalf("no debía tocar %s: %v", p, err)
		}
	}
	if r := run(t, "", "clean", "-db", db, "-older", "1m"); r.code != 2 {
		t.Fatalf("un lapso de minutos borraría encargos en uso: code %d", r.code)
	}
}

// Una lección aprobada por el humano viaja en los encargos de su rol hasta
// que se retira, y no en los de otros roles.
func TestLessonsTravelInTheBrief(t *testing.T) {
	dir := t.TempDir()
	db, briefs := filepath.Join(dir, "sq.db"), filepath.Join(dir, "briefs")
	sq := func(stdin string, args ...string) cmdResult {
		t.Helper()
		return run(t, stdin, append(args, "-config", exampleConfig, "-db", db)...)
	}
	if r := run(t, "", "task", "add", "-db", db, "-kind", "issue", "-ref", "AI-611", "-title", "Spike"); r.code != 0 {
		t.Fatalf("code %d: %s", r.code, r.stderr)
	}
	if r := sq("", "task", "classify", "-id", "1", "-type", "report", "-note", "spike"); r.code != 0 {
		t.Fatalf("code %d: %s", r.code, r.stderr)
	}

	if r := sq("", "lessons", "add", "-role", "linear-ops", "-text", "No resumas los criterios de aceptación: cópialos."); r.code != 2 || !strings.Contains(r.stderr, "quote") {
		t.Fatalf("sin la cita del humano no hay lección: code %d: %s", r.code, r.stderr)
	}
	if r := sq("", "lessons", "add", "-role", "no-existe", "-text", "x", "-quote", "sí"); r.code != 2 {
		t.Fatalf("un rol que no existe es un error de uso: code %d: %s", r.code, r.stderr)
	}
	if r := sq("", "lessons", "add", "-role", "linear-ops", "-text", strings.Repeat("a", 401), "-quote", "sí"); r.code != 2 || !strings.Contains(r.stderr, "tope 400") {
		t.Fatalf("una lección larga se rechaza: code %d: %s", r.code, r.stderr)
	}
	if r := sq("", "lessons", "add", "-role", "linear-ops", "-text", "No resumas los criterios de aceptación: cópialos.", "-quote", "sí, que lo recuerde"); r.code != 0 {
		t.Fatalf("code %d: %s", r.code, r.stderr)
	}
	if r := sq("", "lessons", "add", "-role", "data-analyst", "-text", "Cita la fuente de cada cifra.", "-quote", "anótalo"); r.code != 0 {
		t.Fatalf("code %d: %s", r.code, r.stderr)
	}

	brief := func() string {
		t.Helper()
		r := sq("", "delegate", "-role", "linear-ops", "-task", "1", "-catalog", "../models/testdata/capabilities.json", "-brief-dir", briefs)
		if r.code != 0 {
			t.Fatalf("code %d: %s", r.code, r.stderr)
		}
		var out struct{ BriefPath string }
		if err := json.Unmarshal([]byte(r.stdout), &out); err != nil || out.BriefPath == "" {
			t.Fatalf("sin ruta del encargo: %v: %s", err, r.stdout)
		}
		data, err := os.ReadFile(out.BriefPath)
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	if b := brief(); !strings.Contains(b, "Lecciones del tech lead humano") || !strings.Contains(b, "cópialos") || strings.Contains(b, "Cita la fuente") {
		t.Fatalf("el encargo debe llevar la lección de su rol y no la de otro:\n%s", b)
	}
	if r := sq("", "lessons", "list", "-role", "linear-ops"); r.code != 0 || !strings.Contains(r.stdout, `"id": 1`) || strings.Contains(r.stdout, "Cita la fuente") {
		t.Fatalf("code %d: %s", r.code, r.stdout)
	}
	if r := sq("", "lessons", "retire", "-id", "1"); r.code != 0 {
		t.Fatalf("code %d: %s", r.code, r.stderr)
	}
	if b := brief(); strings.Contains(b, "Lecciones del tech lead humano") {
		t.Fatalf("una lección retirada ya no viaja:\n%s", b)
	}
	if r := sq("", "lessons", "retire", "-id", "1"); r.code == 0 {
		t.Fatal("retirar dos veces la misma lección es un error")
	}
	if r := sq("", "lessons", "list", "-all"); !strings.Contains(r.stdout, `"retired": true`) {
		t.Fatalf("-all muestra las retiradas: %s", r.stdout)
	}
}
