package cli

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	squadron "github.com/BryanSuarez/squadron-ai"
)

func runGH(t *testing.T, gh func(context.Context, []byte, []string, ...string) ([]byte, error), args ...string) cmdResult {
	t.Helper()
	var out, errOut bytes.Buffer
	code := runWith(context.Background(), args, strings.NewReader(""), &out, &errOut, gh)
	return cmdResult{code, out.String(), errOut.String()}
}

func TestOlderThan(t *testing.T) {
	cases := []struct {
		current, latest string
		older, known    bool
	}{
		{"v0.4.0", "v0.5.0", true, true},
		{"v0.4.0", "v0.4.0", false, true},
		{"v0.10.0", "v0.9.0", false, true},
		{"v0.4.0-3-gabc123", "v0.5.0", false, false}, // build local: no se pisa
		{"v0.4.0-dirty", "v0.5.0", false, false},
		{"v0.4.0", "v0.5.0-rc.1", false, false},
		{"v0.4.0+src", "v0.5.0", false, false}, // make install en el tag exacto
		{"43b0a88", "v0.4.0", false, false},
		{"dev", "v0.4.0", false, false},
	}
	for _, c := range cases {
		older, known := olderThan(c.current, c.latest)
		if older != c.older || known != c.known {
			t.Errorf("olderThan(%q, %q) = %v, %v; se esperaba %v, %v", c.current, c.latest, older, known, c.older, c.known)
		}
	}
}

func TestConfigInit(t *testing.T) {
	p := filepath.Join(t.TempDir(), "squadron.yaml")
	r := run(t, "", "config", "init", "-path", p)
	if r.code != 0 || !strings.Contains(r.stdout, `"created": true`) {
		t.Fatalf("code %d: %s %s", r.code, r.stdout, r.stderr)
	}
	if r := run(t, "", "config", "init", "-path", p); !strings.Contains(r.stdout, `"created": false`) {
		t.Fatalf("no debe pisar un archivo existente: %s", r.stdout)
	}
	r = run(t, "", "config", "validate", "-config", p)
	if r.code != 0 || !strings.Contains(r.stdout, `"defaults"`) || !strings.Contains(r.stdout, p) {
		t.Fatalf("code %d: %s %s", r.code, r.stdout, r.stderr)
	}
}

func TestSkillState(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "preparar-pr")
	if got := skillState("preparar-pr", dir); got != "missing" {
		t.Fatalf("sin instalar = %s", got)
	}
	if err := installSkill("preparar-pr", dir, false); err != nil {
		t.Fatal(err)
	}
	if got := skillState("preparar-pr", dir); got != "ok" {
		t.Fatalf("recién instalada = %s", got)
	}
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte("vieja"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := skillState("preparar-pr", dir); got != "stale" {
		t.Fatalf("modificada = %s", got)
	}
}

func doctorEnv(t *testing.T) []string {
	t.Helper()
	dir := t.TempDir()
	cfg := filepath.Join(dir, "squadron.yaml")
	if err := os.WriteFile(cfg, []byte("version: 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	claude, codex := filepath.Join(dir, "claude"), filepath.Join(dir, "codex")
	if r := run(t, "", "skills", "install", "-claude-dir", claude, "-codex-dir", codex); r.code != 0 {
		t.Fatalf("skills install: %s", r.stderr)
	}
	return []string{"doctor", "-config", cfg, "-db", filepath.Join(dir, "sq.db"), "-claude-dir", claude, "-codex-dir", codex}
}

func checksByName(t *testing.T, out string) (bool, map[string]Check) {
	t.Helper()
	var res struct {
		OK     bool    `json:"ok"`
		Checks []Check `json:"checks"`
	}
	if err := json.Unmarshal([]byte(out), &res); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	m := map[string]Check{}
	for _, c := range res.Checks {
		m[c.Name] = c
	}
	return res.OK, m
}

func TestDoctor(t *testing.T) {
	args := doctorEnv(t)
	gh := func(_ context.Context, _ []byte, _ []string, a ...string) ([]byte, error) {
		if strings.Join(a, " ") == "auth status" {
			return nil, nil
		}
		return []byte("v0.4.0\n"), nil
	}
	r := runGH(t, gh, args...)
	ok, checks := checksByName(t, r.stdout)
	if r.code != 0 || !ok {
		t.Fatalf("code %d: %s", r.code, r.stdout)
	}
	for _, name := range []string{"gh", "config", "db", "skills claude", "skills codex"} {
		if checks[name].Status != checkOK {
			t.Errorf("%s = %+v", name, checks[name])
		}
	}

	// La instalación de un dev no revisa PRs, y eso no es un problema.
	if c := checks["review"]; c.Status != checkOK || !strings.Contains(c.Detail, "apagada") {
		t.Errorf("review de un dev = %+v", c)
	}
	// Encendida sin límite de organizaciones: avisa, porque cualquier PR entra.
	if err := os.WriteFile(args[2], []byte("version: 1\nreview:\n  enabled: true\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, checks = checksByName(t, runGH(t, gh, args...).stdout)
	if c := checks["review"]; c.Status != checkWarn || !strings.Contains(c.Fix, "review.orgs") {
		t.Errorf("review sin límite = %+v", c)
	}
	if err := os.WriteFile(args[2], []byte("version: 1\nreview:\n  enabled: true\n  orgs: [acme]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, checks = checksByName(t, runGH(t, gh, args...).stdout)
	if c := checks["review"]; c.Status != checkOK || !strings.Contains(c.Detail, "encendida en modo calibration") || !strings.Contains(c.Detail, "acme") {
		t.Errorf("review del tech lead = %+v", c)
	}

	noAuth := func(_ context.Context, _ []byte, _ []string, a ...string) ([]byte, error) {
		return nil, errors.New("To get started with GitHub CLI, please run:  gh auth login")
	}
	r = runGH(t, noAuth, args...)
	ok, checks = checksByName(t, r.stdout)
	if r.code != 1 || ok || checks["gh"].Status != checkError || checks["gh"].Fix == "" {
		t.Fatalf("sin sesión de gh doctor debe fallar con cómo arreglarlo: code %d %s", r.code, r.stdout)
	}
}

// fakeRelease publica un tar.gz con sus checksums.txt y responde la
// verificación de la atestación.
type fakeRelease struct {
	tag       string
	entries   []tarEntry
	badSum    bool
	badAttest bool
}

type tarEntry struct {
	name, body string
	typ        byte
}

func binary(body string) []tarEntry { return []tarEntry{{"sq", body, tar.TypeReg}} }

func (f fakeRelease) run(_ context.Context, _ []byte, _ []string, args ...string) ([]byte, error) {
	joined := strings.Join(args, " ")
	switch {
	case strings.HasPrefix(joined, "release view"):
		return []byte(f.tag + "\n"), nil
	case strings.HasPrefix(joined, "attestation verify"):
		if f.badAttest {
			return nil, errors.New("no attestations found")
		}
		if !strings.Contains(joined, "--signer-workflow "+releaseRepo+"/.github/workflows/release.yml") {
			return nil, fmt.Errorf("falta fijar el workflow firmante: %s", joined)
		}
		return nil, nil
	case strings.HasPrefix(joined, "release download"):
		dir := args[len(args)-1]
		asset := fmt.Sprintf("sq_%s_%s.tar.gz", runtime.GOOS, runtime.GOARCH)
		var buf bytes.Buffer
		gz := gzip.NewWriter(&buf)
		tw := tar.NewWriter(gz)
		for _, e := range f.entries {
			tw.WriteHeader(&tar.Header{Name: e.name, Mode: 0o755, Size: int64(len(e.body)), Typeflag: e.typ})
			tw.Write([]byte(e.body))
		}
		tw.Close()
		gz.Close()
		if err := os.WriteFile(filepath.Join(dir, asset), buf.Bytes(), 0o644); err != nil {
			return nil, err
		}
		sum := sha256.Sum256(buf.Bytes())
		hexSum := hex.EncodeToString(sum[:])
		if f.badSum {
			hexSum = strings.Repeat("0", 64)
		}
		return nil, os.WriteFile(filepath.Join(dir, "checksums.txt"), []byte(hexSum+"  "+asset+"\n"), 0o644)
	}
	return nil, fmt.Errorf("gh inesperado: %s", joined)
}

func withVersion(t *testing.T, v string) {
	t.Helper()
	old := Version
	Version = v
	t.Cleanup(func() { Version = old })
}

func TestUpdate(t *testing.T) {
	target := filepath.Join(t.TempDir(), "sq")
	if err := os.WriteFile(target, []byte("viejo"), 0o700); err != nil {
		t.Fatal(err)
	}
	read := func() string {
		data, _ := os.ReadFile(target)
		return string(data)
	}
	update := func(f fakeRelease, extra ...string) cmdResult {
		return runGH(t, f.run, append([]string{"update", "-path", target}, extra...)...)
	}

	withVersion(t, "v0.4.0")
	r := update(fakeRelease{tag: "v0.4.0", entries: binary("nuevo")})
	if r.code != 0 || !strings.Contains(r.stdout, `"updated": false`) || read() != "viejo" {
		t.Fatalf("al día no debe tocar nada: %s", r.stdout)
	}

	rejected := map[string]fakeRelease{
		"checksum alterado":         {tag: "v0.5.0", entries: binary("nuevo"), badSum: true},
		"sin atestación":            {tag: "v0.5.0", entries: binary("nuevo"), badAttest: true},
		"binario vacío":             {tag: "v0.5.0", entries: binary("")},
		"otro nombre":               {tag: "v0.5.0", entries: []tarEntry{{"bin/sq", "nuevo", tar.TypeReg}}},
		"más de un archivo":         {tag: "v0.5.0", entries: append(binary("nuevo"), tarEntry{"extra", "x", tar.TypeReg})},
		"enlace en vez de archivo":  {tag: "v0.5.0", entries: []tarEntry{{"sq", "", tar.TypeSymlink}}},
		"versión fuera del estable": {tag: "v0.5.0-rc.1", entries: binary("nuevo")},
	}
	for name, f := range rejected {
		r := update(f)
		if r.code == 0 || read() != "viejo" {
			t.Errorf("%s: no debe instalar; code %d %s %s", name, r.code, r.stdout, r.stderr)
		}
	}
	if leftovers, _ := filepath.Glob(filepath.Join(filepath.Dir(target), ".sq-new-*")); len(leftovers) > 0 {
		t.Errorf("quedaron temporales: %v", leftovers)
	}

	r = update(fakeRelease{tag: "v0.5.0", entries: binary("nuevo")}, "-check")
	if !strings.Contains(r.stdout, `"latest": "v0.5.0"`) || read() != "viejo" {
		t.Fatalf("-check no debe instalar: %s", r.stdout)
	}

	r = update(fakeRelease{tag: "v0.5.0", entries: binary("nuevo")})
	if r.code != 0 || !strings.Contains(r.stdout, `"updated": true`) || read() != "nuevo" {
		t.Fatalf("code %d: %s %s", r.code, r.stdout, r.stderr)
	}
	if info, _ := os.Stat(target); info.Mode().Perm() != 0o700 {
		t.Errorf("permisos = %v: se deben conservar los del binario anterior", info.Mode().Perm())
	}

	for _, local := range []string{"43b0a88", "v0.5.0-2-gabc1234"} {
		withVersion(t, local)
		r = update(fakeRelease{tag: "v0.6.0", entries: binary("otro")})
		if !strings.Contains(r.stdout, "-force") || read() != "nuevo" {
			t.Fatalf("%s: un build local no se pisa sin -force: %s", local, r.stdout)
		}
	}
}

func TestUpdateRejectsBrokenLink(t *testing.T) {
	dir := t.TempDir()
	link := filepath.Join(dir, "sq")
	if err := os.Symlink(filepath.Join(dir, "no-existe"), link); err != nil {
		t.Fatal(err)
	}
	withVersion(t, "v0.4.0")
	r := runGH(t, fakeRelease{tag: "v0.5.0", entries: binary("nuevo")}.run, "update", "-path", link)
	if r.code == 0 {
		t.Fatalf("un enlace roto no se reemplaza: %s", r.stdout)
	}
}

func TestDoctorDB(t *testing.T) {
	dir := t.TempDir()
	missing := filepath.Join(dir, "nueva", "sq.db")
	if c := dbCheck(context.Background(), missing); c.Status != checkOK {
		t.Fatalf("base ausente = %+v", c)
	}
	if _, err := os.Stat(filepath.Dir(missing)); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("doctor no debe crear la base ni su carpeta")
	}
	broken := filepath.Join(dir, "rota.db")
	if err := os.Symlink(filepath.Join(dir, "no-existe"), broken); err != nil {
		t.Fatal(err)
	}
	if c := dbCheck(context.Background(), broken); c.Status != checkError {
		t.Fatalf("un enlace roto a la base es un error, no una base nueva: %+v", c)
	}
	// Un archivo que no es una base de SQLite no pasa por bueno.
	garbage := filepath.Join(dir, "basura.db")
	if err := os.WriteFile(garbage, []byte("esto no es una base de datos de sqlite, solo texto de relleno"), 0o600); err != nil {
		t.Fatal(err)
	}
	if c := dbCheck(context.Background(), garbage); c.Status != checkError || c.Fix == "" {
		t.Fatalf("un archivo dañado no es una base sana: %+v", c)
	}
	// Una base real y sana sí.
	good := filepath.Join(dir, "buena.db")
	if r := run(t, "", "task", "add", "-db", good, "-kind", "issue", "-ref", "AI-1", "-title", "t"); r.code != 0 {
		t.Fatal(r.stderr)
	}
	if c := dbCheck(context.Background(), good); c.Status != checkOK {
		t.Fatalf("base sana = %+v", c)
	}
}

func TestUpdateToNewPath(t *testing.T) {
	target := filepath.Join(t.TempDir(), "sq")
	withVersion(t, "v0.4.0")
	r := runGH(t, fakeRelease{tag: "v0.5.0", entries: binary("nuevo")}.run, "update", "-path", target)
	data, _ := os.ReadFile(target)
	if r.code != 0 || string(data) != "nuevo" {
		t.Fatalf("debe crear el destino ausente: code %d %s %s", r.code, r.stdout, r.stderr)
	}
}

// Un squadron.yaml que copia el ejemplo funciona, pero congela los valores de
// esta versión: doctor lo avisa sin fallar.
// Escribir policy.sensitive_paths para agregar una ruta reemplaza la lista de
// fábrica: doctor avisa qué rutas quedaron sin proteger y cómo sumarlas.
func TestDoctorWarnsAboutDroppedSensitivePaths(t *testing.T) {
	args := doctorEnv(t)
	cfg := args[2]
	gh := func(_ context.Context, _ []byte, _ []string, a ...string) ([]byte, error) {
		if strings.Join(a, " ") == "auth status" {
			return nil, nil
		}
		return []byte("v0.4.0\n"), nil
	}
	if err := os.WriteFile(cfg, []byte("version: 1\npolicy:\n  sensitive_paths: [Dockerfile]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, checks := checksByName(t, runGH(t, gh, args...).stdout)
	c := checks["config"]
	if c.Status != checkWarn || !strings.Contains(c.Detail, "migrations") || !strings.Contains(c.Fix, "extra_sensitive_paths") {
		t.Fatalf("config = %+v", c)
	}
	if err := os.WriteFile(cfg, []byte("version: 1\npolicy:\n  extra_sensitive_paths: [Dockerfile]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, checks = checksByName(t, runGH(t, gh, args...).stdout)
	if c := checks["config"]; c.Status != checkOK {
		t.Fatalf("sumar rutas no es un problema: %+v", c)
	}
}

func TestDoctorWarnsAboutRepeatedDefaults(t *testing.T) {
	args := doctorEnv(t)
	cfg := args[2]
	if err := os.WriteFile(cfg, squadron.DefaultConfig, 0o600); err != nil {
		t.Fatal(err)
	}
	gh := func(_ context.Context, _ []byte, _ []string, a ...string) ([]byte, error) {
		if strings.Join(a, " ") == "auth status" {
			return nil, nil
		}
		return []byte("v0.4.0\n"), nil
	}
	r := runGH(t, gh, args...)
	ok, checks := checksByName(t, r.stdout)
	c := checks["config"]
	if r.code != 0 || !ok || c.Status != checkWarn || !strings.Contains(c.Detail, "profiles") || !strings.Contains(c.Fix, cfg) {
		t.Fatalf("code %d, config = %+v", r.code, c)
	}
}

// Con el catálogo de T3 a la vista, doctor dice si la squad puede delegar:
// dos familias y un modelo para cada rol.
func TestDoctorCatalog(t *testing.T) {
	check := func(catalog string) Check {
		t.Helper()
		path := filepath.Join(t.TempDir(), "catalog.json")
		if err := os.WriteFile(path, []byte(catalog), 0o600); err != nil {
			t.Fatal(err)
		}
		return app{}.catalogCheck(exampleConfig, path)
	}
	model := func(id string) string {
		return `{"id":"` + id + `","options":[{"id":"effort","values":["low","medium","high","xhigh","max"]},{"id":"reasoningEffort","values":["low","medium","high","xhigh","max"]}]}`
	}
	provider := func(id, driver string, models ...string) string {
		return `{"providerInstanceId":"` + id + `","driverKind":"` + driver + `","canRunChildTask":true,"constraints":[],"models":[` + strings.Join(models, ",") + `]}`
	}
	claude := provider("claudeAgent", "claudeAgent", model("claude-opus-5-5"), model("claude-sonnet-5-5"), model("claude-haiku-5-5"))
	codex := provider("codex", "codex", model("gpt-6.2-sol"), model("gpt-6.2-astra"))

	if c := check(`{"providers":[` + claude + `]}`); c.Status != checkError || !strings.Contains(c.Detail, "dos familias") {
		t.Fatalf("una sola familia no alcanza para la revisión cruzada: %+v", c)
	}
	// La cuenta personal y la del hub de un mismo proveedor son una familia.
	if c := check(`{"providers":[` + claude + `,` + provider("claudeHub", "claudeAgent", model("claude-opus-5-5")) + `]}`); c.Status != checkError {
		t.Fatalf("dos instancias de la misma familia no son dos familias: %+v", c)
	}
	if c := check(`{"providers":[` + claude + `,` + codex + `]}`); c.Status == checkError || !strings.Contains(c.Detail, "2 familias") {
		t.Fatalf("con las dos familias no es un error: %+v", c)
	}
	if c := check(`no es json`); c.Status != checkError || c.Fix == "" {
		t.Fatalf("un catálogo ilegible es un error con arreglo: %+v", c)
	}
	// Un rol sin modelo disponible se avisa con su motivo.
	c := check(`{"providers":[` + provider("claudeAgent", "claudeAgent", model("claude-haiku-5-5")) + `,` + codex + `]}`)
	if c.Status != checkWarn || !strings.Contains(c.Detail, "sin dónde correr") || !strings.Contains(c.Fix, "claudeAgent, codex") {
		t.Fatalf("roles sin modelo = %+v", c)
	}
}
