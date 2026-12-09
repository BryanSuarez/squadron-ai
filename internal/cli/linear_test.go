package cli

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

// fakeLinearAPI responde a sq linear con dos tareas asignadas.
func fakeLinearAPI(t *testing.T, key string) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != key {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		var body struct{ Query string }
		json.NewDecoder(r.Body).Decode(&body)
		issue := func(id, state string) string {
			return `{"identifier":"` + id + `","title":"Tarea ` + id + `","url":"https://linear.app/x/issue/` + id + `",
"updatedAt":"2026-12-0` + id[len(id)-1:] + `T00:00:00Z","state":{"name":"` + state + `","type":"started"},"team":{"key":"AI"},"labels":{"nodes":[]}}`
		}
		if strings.Contains(body.Query, "assignedIssues") {
			w.Write([]byte(`{"data":{"viewer":{"assignedIssues":{"nodes":[` + issue("AI-611", "In Progress") + `,` +
				issue("AI-702", "In Progress") + `],"pageInfo":{"hasNextPage":false}}}}}`))
			return
		}
		w.Write([]byte(`{"data":{"issue":` + issue("AI-702", "In Progress") + `}}`))
	}))
	t.Cleanup(srv.Close)
	old := linearEndpoint
	linearEndpoint = srv.URL
	t.Cleanup(func() { linearEndpoint = old })
}

func TestLinearSweepFindsNewWork(t *testing.T) {
	const key = "lin_api_prueba_cli"
	fakeLinearAPI(t, key)
	db := filepath.Join(t.TempDir(), "sq.db")

	t.Setenv("LINEAR_API_KEY", "")
	r := run(t, "", "linear", "sweep", "-config", exampleConfig, "-db", db)
	if r.code == 0 || !strings.Contains(r.stderr, "Personal API keys") {
		t.Fatalf("sin key explica cómo crearla; code %d: %s", r.code, r.stderr)
	}

	t.Setenv("LINEAR_API_KEY", key)
	if r := run(t, "", "task", "add", "-db", db, "-kind", "issue", "-ref", "AI-611", "-title", "Spike"); r.code != 0 {
		t.Fatal(r.stderr)
	}
	r = run(t, "", "linear", "sweep", "-config", exampleConfig, "-db", db)
	if r.code != 0 {
		t.Fatalf("code %d: %s", r.code, r.stderr)
	}
	var out struct {
		States   []string
		NewCount int
		New      []struct{ Identifier string }
		Known    []struct {
			Identifier string
			TaskID     int64
		}
	}
	if err := json.Unmarshal([]byte(r.stdout), &out); err != nil {
		t.Fatal(err)
	}
	if out.NewCount != 1 || out.New[0].Identifier != "AI-702" || out.Known[0].Identifier != "AI-611" ||
		strings.Join(out.States, ",") != "In Progress" {
		t.Fatalf("sweep = %+v", out)
	}

	r = run(t, "", "linear", "issue", "-id", "AI-702", "-config", exampleConfig)
	if r.code != 0 || !strings.Contains(r.stdout, `"identifier": "AI-702"`) {
		t.Fatalf("issue: code %d: %s %s", r.code, r.stdout, r.stderr)
	}
	for _, out := range []string{r.stdout, r.stderr} {
		if strings.Contains(out, key) {
			t.Fatal("sq nunca muestra la key")
		}
	}

	t.Setenv("LINEAR_API_KEY", "otra")
	if r := run(t, "", "linear", "mine", "-config", exampleConfig); r.code == 0 || !strings.Contains(r.stderr, "rechazó la API key") || strings.Contains(r.stderr, "otra") {
		t.Fatalf("key inválida: code %d: %s", r.code, r.stderr)
	}
}
