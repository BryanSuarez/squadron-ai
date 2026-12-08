package linear

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const testKey = "lin_api_prueba_no_es_real"

// fakeLinear responde como la API de Linear y guarda las peticiones.
type fakeLinear struct {
	t        *testing.T
	requests []map[string]any
	reply    func(query string, vars map[string]any) (int, string)
}

func (f *fakeLinear) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if got := r.Header.Get("Authorization"); got != testKey {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	var body struct {
		Query     string
		Variables map[string]any
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		f.t.Fatal(err)
	}
	f.requests = append(f.requests, body.Variables)
	code, out := f.reply(body.Query, body.Variables)
	w.WriteHeader(code)
	w.Write([]byte(out))
}

func client(t *testing.T, reply func(string, map[string]any) (int, string)) (*Client, *fakeLinear) {
	t.Helper()
	f := &fakeLinear{t: t, reply: reply}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	c := New(testKey)
	c.Endpoint = srv.URL
	return c, f
}

func TestIssueWithComments(t *testing.T) {
	c, f := client(t, func(q string, vars map[string]any) (int, string) {
		if !strings.Contains(q, "comments(") {
			t.Errorf("la consulta no pide comentarios: %s", q)
		}
		return 200, `{"data":{"issue":{"identifier":"AI-611","title":"[Spike] Retención","description":"Medir la retención.",
"url":"https://linear.app/x/issue/AI-611","priority":2,"estimate":3,"branchName":"ai-611-spike",
"createdAt":"2026-12-01T10:00:00Z","updatedAt":"2026-12-03T10:00:00Z",
"state":{"name":"In Progress","type":"started"},"team":{"key":"AI"},"assignee":{"name":"Dev"},"project":null,
"labels":{"nodes":[{"name":"spike"}]},
"comments":{"nodes":[{"body":"segundo","createdAt":"2026-12-02T10:00:00Z","user":null},
{"body":"primero","createdAt":"2026-12-01T11:00:00Z","user":{"name":"PM"}}]}}}}`
	})
	is, err := c.Issue(context.Background(), "AI-611", true)
	if err != nil {
		t.Fatal(err)
	}
	if is.Identifier != "AI-611" || is.State != "In Progress" || is.StateType != "started" || is.Team != "AI" ||
		is.Assignee != "Dev" || is.Project != "" || *is.Estimate != 3 || strings.Join(is.Labels, ",") != "spike" {
		t.Fatalf("issue = %+v", is)
	}
	if len(is.Comments) != 2 || is.Comments[0].Body != "primero" || is.Comments[1].Author != "(integración)" {
		t.Fatalf("los comentarios van del más viejo al más nuevo: %+v", is.Comments)
	}
	if f.requests[0]["id"] != "AI-611" {
		t.Fatalf("variables = %v", f.requests[0])
	}
}

func TestIssueNotFound(t *testing.T) {
	c, _ := client(t, func(string, map[string]any) (int, string) { return 200, `{"data":{"issue":null}}` })
	if _, err := c.Issue(context.Background(), "AI-1", false); err == nil || !strings.Contains(err.Error(), "no existe") {
		t.Fatalf("err = %v", err)
	}
}

func TestMinePaginatesAndFilters(t *testing.T) {
	page := 0
	c, f := client(t, func(_ string, vars map[string]any) (int, string) {
		page++
		if page == 1 {
			return 200, `{"data":{"viewer":{"assignedIssues":{"nodes":[
{"identifier":"AI-1","title":"a","updatedAt":"2026-12-01T00:00:00Z","state":{"name":"In Progress"},"team":{"key":"AI"},"labels":{"nodes":[]}}],
"pageInfo":{"hasNextPage":true,"endCursor":"c1"}}}}}`
		}
		return 200, `{"data":{"viewer":{"assignedIssues":{"nodes":[
{"identifier":"AI-2","title":"b","updatedAt":"2026-12-05T00:00:00Z","state":{"name":"In Progress"},"team":{"key":"AI"},"labels":{"nodes":[]}}],
"pageInfo":{"hasNextPage":false,"endCursor":"c2"}}}}}`
	})
	got, err := c.Mine(context.Background(), Filter{States: []string{"In Progress"}, Teams: []string{"AI"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].Identifier != "AI-2" {
		t.Fatalf("las dos páginas, la más reciente primero: %+v", got)
	}
	filter, _ := json.Marshal(f.requests[0]["filter"])
	if string(filter) != `{"state":{"name":{"in":["In Progress"]}},"team":{"key":{"in":["AI"]}}}` {
		t.Fatalf("filtro = %s", filter)
	}
	if f.requests[0]["after"] != nil || f.requests[1]["after"] != "c1" {
		t.Fatalf("cursor = %v, %v", f.requests[0]["after"], f.requests[1]["after"])
	}
}

func TestErrorsNeverShowTheKey(t *testing.T) {
	tests := []struct {
		name  string
		key   string
		code  int
		reply string
		want  string
	}{
		{"key rechazada", "otra-key", 0, "", "rechazó la API key"},
		{"límite de peticiones", testKey, 400, `{"errors":[{"message":"rate","extensions":{"code":"RATELIMITED"}}]}`, "limitó"},
		{"error de GraphQL", testKey, 200, `{"errors":[{"message":"Cannot query field"}]}`, "Cannot query field"},
		{"respuesta rota", testKey, 200, `<html>`, "inválida"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, _ := client(t, func(string, map[string]any) (int, string) { return tt.code, tt.reply })
			c.Key = tt.key
			_, err := c.Issue(context.Background(), "AI-1", false)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("err = %v, want %q", err, tt.want)
			}
			if strings.Contains(err.Error(), tt.key) {
				t.Fatalf("el error muestra la key: %v", err)
			}
		})
	}
}

func TestLoadKey(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "linear.key")

	t.Setenv("SQ_TEST_LINEAR", "")
	if _, _, err := LoadKey("SQ_TEST_LINEAR", path); !errors.Is(err, ErrNoKey) {
		t.Fatalf("sin key: %v", err)
	}
	if err := os.WriteFile(path, []byte(testKey+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := LoadKey("SQ_TEST_LINEAR", path); err == nil || !strings.Contains(err.Error(), "chmod 600") {
		t.Fatalf("un archivo legible por otros se rechaza: %v", err)
	}
	if err := os.Chmod(path, 0o600); err != nil {
		t.Fatal(err)
	}
	key, source, err := LoadKey("SQ_TEST_LINEAR", path)
	if err != nil || key != testKey || source != "archivo "+path {
		t.Fatalf("archivo: %q %q %v", key, source, err)
	}
	t.Setenv("SQ_TEST_LINEAR", "desde-env")
	if key, source, _ := LoadKey("SQ_TEST_LINEAR", path); key != "desde-env" || source != "variable SQ_TEST_LINEAR" {
		t.Fatalf("la variable manda: %q %q", key, source)
	}
}
