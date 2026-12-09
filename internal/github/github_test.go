package github

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// fake responde según el subcomando de gh y guarda cada llamada.
type fake struct {
	responses map[string]string // prefijo de los argumentos → salida
	fail      map[string]bool   // prefijo → falla
	calls     []call
}

type call struct {
	args  string
	stdin string
	env   []string
}

func (f *fake) run(_ context.Context, stdin []byte, env []string, args ...string) ([]byte, error) {
	joined := strings.Join(args, " ")
	f.calls = append(f.calls, call{joined, string(stdin), env})
	for prefix, failing := range f.fail {
		if failing && strings.HasPrefix(joined, prefix) {
			delete(f.fail, prefix) // falla una sola vez
			return nil, errors.New("HTTP 422: Unprocessable Entity")
		}
	}
	for prefix, out := range f.responses {
		if strings.HasPrefix(joined, prefix) {
			return []byte(out), nil
		}
	}
	return nil, nil
}

func TestPullRequest(t *testing.T) {
	view, err := os.ReadFile("testdata/view.json")
	if err != nil {
		t.Fatal(err)
	}
	f := &fake{responses: map[string]string{
		"pr view 42": string(view),
		"api --paginate repos/acme/app/pulls/42/files": "f\tsrc/a.ts\nf\tsrc/b.ts\nf\tdb/migrations/003.sql\n",
	}}
	pr, err := New(f.run, nil).PullRequest(context.Background(), "acme/app", 42)
	if err != nil {
		t.Fatal(err)
	}
	if pr.Ref() != "acme/app#42" || pr.Author != "dev1" || pr.Lines() != 150 || pr.HeadSHA[:7] != "c2ecdc4" {
		t.Fatalf("pr = %+v", pr)
	}
	if want := []string{"src/a.ts", "src/b.ts", "db/migrations/003.sql"}; !slices.Equal(pr.Files, want) {
		t.Fatalf("files = %v, want %v", pr.Files, want)
	}
	// El check omitido no cuenta: 3 verdes de 3.
	if pr.Checks.State() != "green" || pr.Checks.Total != 3 {
		t.Fatalf("checks = %+v (%s)", pr.Checks, pr.Checks.State())
	}
}

func TestChecksSummary(t *testing.T) {
	cases := []struct {
		name  string
		items []rollupItem
		want  string
	}{
		{"sin checks", nil, "none"},
		{"solo omitidos es como no tener CI", []rollupItem{{Name: "Proof", Status: "COMPLETED", Conclusion: "SKIPPED"}}, "none"},
		{"uno en curso", []rollupItem{{Name: "test", Status: "IN_PROGRESS"}, {Name: "lint", Status: "COMPLETED", Conclusion: "SUCCESS"}}, "pending"},
		{"uno falló", []rollupItem{{Name: "test", Status: "COMPLETED", Conclusion: "FAILURE"}, {Name: "lint", Status: "IN_PROGRESS"}}, "red"},
		{"cancelado cuenta como falla", []rollupItem{{Name: "test", Status: "COMPLETED", Conclusion: "CANCELLED"}}, "red"},
		{"status context pendiente", []rollupItem{{Context: "ci/legacy", State: "PENDING"}}, "pending"},
		{"status context con error", []rollupItem{{Context: "ci/legacy", State: "ERROR"}}, "red"},
		{"todo verde", []rollupItem{{Name: "a", Status: "COMPLETED", Conclusion: "SUCCESS"}, {Context: "b", State: "SUCCESS"}}, "green"},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			if got := summarize(tt.items).State(); got != tt.want {
				t.Fatalf("state = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestParseRef(t *testing.T) {
	repo, n, err := ParseRef("acme/web-app#2698")
	if err != nil || repo != "acme/web-app" || n != 2698 {
		t.Fatalf("repo = %q, n = %d, err = %v", repo, n, err)
	}
	for _, bad := range []string{"AI-611", "acme/app", "acme/app#", "#12"} {
		if _, _, err := ParseRef(bad); err == nil {
			t.Errorf("%q debió fallar", bad)
		}
	}
}

func TestPostReviewFallsBackWithoutInlineComments(t *testing.T) {
	f := &fake{fail: map[string]bool{"api --method POST": true}}
	c := New(f.run, []string{"GH_TOKEN=bot"})
	r := Review{CommitID: "abc", Body: "corto", Event: "REQUEST_CHANGES",
		Comments: []Comment{{Path: "a.go", Line: 999, Side: "RIGHT", Body: "fuera del diff"}}}
	err := c.PostReview(context.Background(), "acme/app", 7, r, "todo en el cuerpo")
	if !errors.Is(err, ErrInlineRejected) {
		t.Fatalf("err = %v, want ErrInlineRejected", err)
	}
	if len(f.calls) != 2 {
		t.Fatalf("calls = %d, want 2", len(f.calls))
	}
	var second Review
	if err := json.Unmarshal([]byte(f.calls[1].stdin), &second); err != nil {
		t.Fatal(err)
	}
	if len(second.Comments) != 0 || second.Body != "todo en el cuerpo" || second.CommitID != "abc" {
		t.Fatalf("segundo intento = %+v", second)
	}
	// Las revisiones se publican con la cuenta de servicio…
	if !slices.Contains(f.calls[0].env, "GH_TOKEN=bot") {
		t.Fatalf("env = %v", f.calls[0].env)
	}
	// …y la aprobación y el merge también, atados al commit revisado: con
	// cuenta de servicio nada sale a nombre del humano.
	if err := c.Approve(context.Background(), "acme/app", 7, "abc", "ok"); err != nil {
		t.Fatal(err)
	}
	if env := f.calls[2].env; !slices.Contains(env, "GH_TOKEN=bot") {
		t.Fatalf("approve con env %v", env)
	}
	if !strings.Contains(f.calls[2].stdin, `"commit_id":"abc"`) || !strings.Contains(f.calls[2].stdin, `"event":"APPROVE"`) {
		t.Fatalf("approve = %s", f.calls[2].stdin)
	}
}

func TestPostReviewDoesNotRetryUncertainErrors(t *testing.T) {
	// Un error que no es 422 (red, 5xx) no prueba que la revisión no se
	// creó: reintentar podría publicarla dos veces.
	f := &fake{}
	c := New(func(ctx context.Context, stdin []byte, env []string, args ...string) ([]byte, error) {
		f.calls = append(f.calls, call{args: strings.Join(args, " ")})
		return nil, errors.New("HTTP 502: Bad Gateway")
	}, nil)
	r := Review{CommitID: "abc", Event: "REQUEST_CHANGES", Comments: []Comment{{Path: "a.go", Line: 1, Body: "x"}}}
	if err := c.PostReview(context.Background(), "acme/app", 7, r, "cuerpo"); err == nil || errors.Is(err, ErrInlineRejected) {
		t.Fatalf("err = %v", err)
	}
	if len(f.calls) != 1 {
		t.Fatalf("calls = %d, want 1", len(f.calls))
	}
}

func TestParseFiles(t *testing.T) {
	out := "f\tsrc/a.ts\nf\tdocs/mi archivo.md\nf\tsrc/new.sql\np\tdb/migrations/001.sql\n"
	files, _, complete := parseFiles(out, 3)
	want := []string{"src/a.ts", "docs/mi archivo.md", "src/new.sql", "db/migrations/001.sql"}
	if !slices.Equal(files, want) || !complete {
		t.Fatalf("files = %q, complete = %v", files, complete)
	}
	// GitHub dice que cambiaron 5 y solo listó 3: la política no los vio todos.
	if _, _, complete := parseFiles(out, 5); complete {
		t.Fatal("una lista corta debió marcarse incompleta")
	}
	// Con las líneas cambiadas de cada archivo; la ruta de origen de un
	// renombre no es un archivo del PR.
	out = "f\t120\tsrc/a.ts\nf\t7\tdocs/mi archivo.md\nf\t0\tsrc/new.sql\np\tdb/migrations/001.sql\n"
	files, lines, complete := parseFiles(out, 3)
	if !slices.Equal(files, want) || !complete {
		t.Fatalf("files = %q, complete = %v", files, complete)
	}
	if len(lines) != 3 || lines["src/a.ts"] != 120 || lines["docs/mi archivo.md"] != 7 {
		t.Fatalf("lines = %v", lines)
	}
}

// Un gh colgado no deja colgado a sq: se corta al pasar el tope.
func TestCLIGivesUpOnAHungGH(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "gh"), []byte("#!/bin/sh\nexec sleep 30\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	old := Timeout
	Timeout = 200 * time.Millisecond
	defer func() { Timeout = old }()
	start := time.Now()
	_, err := CLI(context.Background(), nil, nil, "pr", "view", "1")
	if err == nil || !strings.Contains(err.Error(), "sin respuesta") {
		t.Fatalf("err = %v", err)
	}
	if took := time.Since(start); took > 10*time.Second {
		t.Fatalf("tardó %s en rendirse", took)
	}
}

// Una revisión más larga que el tope de GitHub se recorta y lo dice, en vez
// de fallar con 422 y no publicar nada.
func TestClampBody(t *testing.T) {
	short := "todo bien"
	if got := ClampBody(short); got != short {
		t.Fatalf("un texto corto no se toca: %q", got)
	}
	long := strings.Repeat("- ⚠️ hallazgo en `src/app.ts:10` falta validar la entrada\n", 3000)
	got := ClampBody(long)
	if n := len([]rune(got)); n > MaxBody {
		t.Fatalf("quedó en %d caracteres, tope %d", n, MaxBody)
	}
	if !strings.Contains(got, "Texto recortado") || !strings.Contains(got, "sq pr show") {
		t.Fatalf("debe decir que se recortó y dónde está el resto: …%s", got[len(got)-200:])
	}
	if strings.Contains(got, "falta validar la entrada\n\n…") == false {
		t.Fatalf("debe cortar en un fin de línea: …%q", got[len(got)-260:])
	}
}
