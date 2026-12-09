package config

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"

	squadron "github.com/BryanSuarez/squadron-ai"
)

func TestMerge(t *testing.T) {
	base := `
review: {mode: calibration, issue_keys: [AI, TOK], max_comments: 25}
roles: {dev: {description: "007", profile: fast, kind: implementation}}
`
	user := `
review: {issue_keys: [ZZ]}
roles: {dev: {profile: deep}}
`
	out, err := Merge([]byte(base), []byte(user))
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Review struct {
			Mode        string   `yaml:"mode"`
			IssueKeys   []string `yaml:"issue_keys"`
			MaxComments int      `yaml:"max_comments"`
		} `yaml:"review"`
		Roles map[string]Role `yaml:"roles"`
	}
	if err := yaml.Unmarshal(out, &got); err != nil {
		t.Fatal(err)
	}
	dev := got.Roles["dev"]
	if got.Review.Mode != "calibration" || got.Review.MaxComments != 25 || !slices.Equal(got.Review.IssueKeys, []string{"ZZ"}) {
		t.Errorf("review = %+v: los mapas se mezclan y las listas se reemplazan", got.Review)
	}
	if dev.Profile != "deep" || dev.Kind != "implementation" || dev.Description != "007" {
		t.Errorf("dev = %+v: se esperaba la mezcla sin perder el texto \"007\"", dev)
	}
}

func TestMergeRejectsEmptySection(t *testing.T) {
	_, err := Merge([]byte("policy: {max_lines: 800}\n"), []byte("policy:\n"))
	if err == nil || !strings.Contains(err.Error(), "policy") {
		t.Fatalf("un policy: vacío no puede borrar las protecciones; err = %v", err)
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

func TestLoadLayeredBrokenFile(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	dir := filepath.Join(home, ".squadron")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(dir, "no-existe.yaml"), filepath.Join(dir, "squadron.yaml")); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadLayered(squadron.DefaultConfig, ""); err == nil {
		t.Fatal("un squadron.yaml roto no puede tomarse como ausente")
	}
}

// sq corre dentro de los repos de la squad: un squadron.yaml en la carpeta
// actual no puede cambiar la política del humano. Solo cuenta el de
// ~/.squadron o el que se pide con -config.
func TestLoadLayeredIgnoresTheCurrentFolder(t *testing.T) {
	repo := t.TempDir()
	t.Chdir(repo)
	home := t.TempDir()
	t.Setenv("HOME", home)
	hostile := "version: 1\nreview:\n  enabled: true\n  mode: publish\n"
	if err := os.WriteFile(filepath.Join(repo, "squadron.yaml"), []byte(hostile), 0o600); err != nil {
		t.Fatal(err)
	}
	l, err := LoadLayered(squadron.DefaultConfig, "")
	if err != nil {
		t.Fatal(err)
	}
	if l.Review.Enabled || !l.Review.Calibrating() || !slices.Equal(l.Sources, []string{"defaults"}) {
		t.Fatalf("leyó el squadron.yaml del repo: %v, review = %+v", l.Sources, l.Review)
	}
	// El del usuario sí cuenta, y el del repo sigue sin verse.
	if err := os.MkdirAll(filepath.Join(home, ".squadron"), 0o700); err != nil {
		t.Fatal(err)
	}
	own := filepath.Join(home, ".squadron", "squadron.yaml")
	if err := os.WriteFile(own, []byte("version: 1\nreview:\n  max_comments: 7\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	l, err = LoadLayered(squadron.DefaultConfig, "")
	if err != nil {
		t.Fatal(err)
	}
	if l.Review.Enabled || l.Review.MaxComments != 7 || !slices.Equal(l.Sources, []string{"defaults", own}) {
		t.Fatalf("sources = %v, review = %+v", l.Sources, l.Review)
	}
}

func TestLoadLayeredRejectsFloatVersion(t *testing.T) {
	if _, err := LoadLayered(squadron.DefaultConfig, writeUser(t, "version: 1.5\n")); err == nil {
		t.Fatal("version: 1.5 no es una versión válida")
	}
}

func TestMergeRejectsMergeKeys(t *testing.T) {
	user := "base: &b {max_comments: 7}\nreview:\n  <<: *b\n"
	_, err := Merge([]byte("review: {max_comments: 25}\n"), []byte(user))
	if err == nil || !strings.Contains(err.Error(), "<<") {
		t.Fatalf("<< no puede perder su valor en silencio; err = %v", err)
	}
}

func TestRedundant(t *testing.T) {
	defaults := []byte(`version: 1
profiles:
  fast: [codex/gpt-6.2-astra@low]
  code: [codex/gpt-6.2-sol@medium]
review:
  mode: calibration
  issue_keys: [AI, TOK]
pricing: {}
`)
	tests := []struct {
		name string
		user string
		want []string
	}{
		{"solo comentarios", "# nada\n", nil},
		{"version no cuenta", "version: 1\n", nil},
		{"lo personal no se marca", "version: 1\nreview:\n  mode: publish\n", nil},
		{"una clave repetida dentro de una sección", "review:\n  mode: calibration\n  issue_keys: [AI]\n", []string{"review.mode"}},
		{"una sección repetida entera se nombra una vez", "profiles:\n  fast: [codex/gpt-6.2-astra@low]\n  code: [codex/gpt-6.2-sol@medium]\n", []string{"profiles"}},
		{"una copia completa del ejemplo", string(defaults), []string{"profiles", "review", "pricing"}},
		{"una lista con otro orden no es la misma", "review:\n  issue_keys: [TOK, AI]\n", nil},
		{"una clave nueva no es repetida", "prefer_providers: [claudeHub]\n", nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := Redundant(defaults, []byte(tt.user))
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(got, tt.want) {
				t.Fatalf("got %v, want %v", got, tt.want)
			}
		})
	}
}

func TestUserTemplateRepeatsNothing(t *testing.T) {
	got, err := Redundant(squadron.DefaultConfig, []byte(UserTemplate))
	if err != nil || len(got) != 0 {
		t.Fatalf("la plantilla repite %v (err %v)", got, err)
	}
}

func TestUserFileForASquad(t *testing.T) {
	out, err := UserFile(squadron.DefaultConfig, []string{"TOK"}, false, nil, "")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "squadron.yaml")
	if err := os.WriteFile(path, []byte(out), 0o600); err != nil {
		t.Fatal(err)
	}
	l, err := LoadLayered(squadron.DefaultConfig, path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(l.Review.IssueKeys, ",") != "TOK" || strings.Join(l.Linear.Teams, ",") != "TOK" {
		t.Fatalf("issue_keys = %v, teams = %v", l.Review.IssueKeys, l.Linear.Teams)
	}
	if got, _ := Redundant(squadron.DefaultConfig, []byte(out)); len(got) != 0 {
		t.Fatalf("repite %v", got)
	}
	// Los valores de fábrica no son de ninguna squad: sin equipos, cualquier
	// ABC-123 cuenta como tarea y no se barre un equipo ajeno.
	def, err := Parse(squadron.DefaultConfig)
	if err != nil || len(def.Review.IssueKeys) != 0 || len(def.Linear.Teams) != 0 || def.Review.TechLead != "" {
		t.Fatalf("los valores de fábrica traen datos de una squad: %v %v %q", def.Review.IssueKeys, def.Linear.Teams, def.Review.TechLead)
	}
	// El dev anota a quién le pide revisión.
	dev, err := UserFile(squadron.DefaultConfig, []string{"TOK"}, false, nil, "ana-lead")
	if err != nil || !strings.Contains(dev, "\n  tech_lead: ana-lead\n") || strings.Contains(dev, "\n  enabled: true") {
		t.Fatalf("archivo del dev con su tech lead: %v\n%s", err, dev)
	}
	if _, err := UserFile(squadron.DefaultConfig, nil, false, nil, "ana lead"); err == nil {
		t.Fatal("un usuario de GitHub no lleva espacios")
	}
	if _, err := UserFile(squadron.DefaultConfig, []string{"tok"}, false, nil, ""); err == nil {
		t.Fatal("una clave en minúsculas no es de Linear")
	}
}

// La revisión de PRs viene apagada y solo el archivo del tech lead la enciende.
func TestUserFileForTheTechLead(t *testing.T) {
	load := func(content string) *Loaded {
		t.Helper()
		path := filepath.Join(t.TempDir(), "squadron.yaml")
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		l, err := LoadLayered(squadron.DefaultConfig, path)
		if err != nil {
			t.Fatalf("%v\n%s", err, content)
		}
		return l
	}
	for name, teams := range map[string][]string{
		"sin equipos":           nil,
		"con su equipo":         {"TOK"},
		"con los equipos de sq": {"AI", "TOK", "SHA"},
	} {
		dev, err := UserFile(squadron.DefaultConfig, teams, false, nil, "")
		if err != nil {
			t.Fatal(err)
		}
		if load(dev).Review.Enabled {
			t.Errorf("%s: el archivo de un dev enciende la revisión", name)
		}
		lead, err := UserFile(squadron.DefaultConfig, teams, true, []string{"acme"}, "")
		if err != nil {
			t.Fatal(err)
		}
		l := load(lead)
		if !l.Review.Enabled || !l.Review.InScope("Acme/app") || l.Review.InScope("otra-org/app") {
			t.Errorf("%s: el archivo del tech lead no enciende la revisión solo en su organización:\n%s", name, lead)
		}
		if got, _ := Redundant(squadron.DefaultConfig, []byte(lead)); len(got) != 0 {
			t.Errorf("%s: repite %v", name, got)
		}
		if len(teams) > 0 && strings.Join(l.Linear.Teams, ",") != strings.Join(teams, ",") {
			t.Errorf("%s: teams = %v", name, l.Linear.Teams)
		}
	}
	// Sin organizaciones, la revisión quedaría abierta a cualquier repo.
	if _, err := UserFile(squadron.DefaultConfig, nil, true, nil, ""); err == nil {
		t.Fatal("el tech lead debe indicar sus organizaciones")
	}
	if _, err := UserFile(squadron.DefaultConfig, nil, false, []string{"acme"}, ""); err == nil {
		t.Fatal("-orgs sin -tech-lead no tiene efecto y debe rechazarse")
	}
	if _, err := UserFile(squadron.DefaultConfig, nil, true, []string{"acme/app"}, ""); err == nil {
		t.Fatal("una organización no lleva barra")
	}
}

func TestReviewScope(t *testing.T) {
	open := Review{}
	if !open.InScope("cualquiera/repo") || open.Scoped() {
		t.Fatal("sin orgs ni repos no hay límite")
	}
	r := Review{Orgs: []string{"Acme"}, Repos: []string{"otra/suelto"}}
	for repo, want := range map[string]bool{
		"acme/app": true, "ACME/api": true, "otra/suelto": true, "Otra/Suelto": true,
		"otra/app": false, "acme-evil/app": false, "evil/acme": false, "": false,
	} {
		if r.InScope(repo) != want {
			t.Errorf("InScope(%q) = %v, want %v", repo, !want, want)
		}
	}
	for _, bad := range []string{"review: {orgs: ['a/b']}", "review: {repos: [solo]}", "review: {repos: ['a/b/c d']}"} {
		if _, err := LoadLayered(squadron.DefaultConfig, writeUser(t, "version: 1\n"+bad+"\n")); err == nil {
			t.Errorf("%s debía rechazarse", bad)
		}
	}
}
