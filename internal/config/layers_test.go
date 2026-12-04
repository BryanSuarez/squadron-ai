package config

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	squadron "github.com/BryanSuarez/squadron-ai"
)

func TestMerge(t *testing.T) {
	base := `
review: {mode: calibration, issue_keys: [AI, TOK], max_comments: 25}
roles: {dev: {profile: fast, kind: implementation}}
`
	user := `
review: {issue_keys: [ZZ]}
roles: {dev: {profile: deep}}
`
	out, err := Merge([]byte(base), []byte(user))
	if err != nil {
		t.Fatal(err)
	}
	got := string(out)
	for _, want := range []string{"mode: calibration", "max_comments: 25", "- ZZ", "profile: deep", "kind: implementation"} {
		if !strings.Contains(got, want) {
			t.Errorf("falta %q en:\n%s", want, got)
		}
	}
	if strings.Contains(got, "TOK") {
		t.Errorf("las listas se reemplazan, no se suman:\n%s", got)
	}
}

func writeUser(t *testing.T, content string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "squadron.yaml")
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestLoadLayered(t *testing.T) {
	l, err := LoadLayered(squadron.DefaultConfig, writeUser(t, UserTemplate))
	if err != nil {
		t.Fatalf("la plantilla del usuario debe ser válida: %v", err)
	}
	if len(l.Roles) == 0 || !l.Review.Calibrating() || len(l.Sources) != 2 {
		t.Fatalf("la plantilla vacía debe heredar todo: %+v", l.Sources)
	}

	l, err = LoadLayered(squadron.DefaultConfig, writeUser(t, `
version: 1
review: {mode: publish, issue_keys: [ZZ]}
pricing: {claude-opus-5-5: {input: 5, cached: 0.5, output: 25}}
`))
	if err != nil {
		t.Fatal(err)
	}
	if l.Review.Calibrating() || !slices.Equal(l.Review.IssueKeys, []string{"ZZ"}) || l.Review.CommentLimit() != 25 {
		t.Fatalf("review = %+v", l.Review)
	}
	if _, ok := l.Pricing["claude-opus-5-5"]; !ok || len(l.Roles) == 0 {
		t.Fatalf("pricing = %v, roles = %d", l.Pricing, len(l.Roles))
	}
}

func TestLoadLayeredRejects(t *testing.T) {
	for name, content := range map[string]string{
		"campo desconocido": "version: 1\nreveiw: {mode: publish}\n",
		"valor inválido":    "version: 1\nreview: {mode: a-veces}\n",
	} {
		t.Run(name, func(t *testing.T) {
			p := writeUser(t, content)
			_, err := LoadLayered(squadron.DefaultConfig, p)
			if err == nil || !strings.Contains(err.Error(), p) {
				t.Fatalf("se esperaba un error que nombre el archivo; err = %v", err)
			}
		})
	}
}

func TestLoadLayeredWithoutUserFile(t *testing.T) {
	t.Chdir(t.TempDir())
	t.Setenv("HOME", t.TempDir())
	l, err := LoadLayered(squadron.DefaultConfig, "")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(l.Sources, []string{"defaults"}) || len(l.Roles) == 0 {
		t.Fatalf("sin archivo deben bastar los valores por defecto: %v", l.Sources)
	}
}
