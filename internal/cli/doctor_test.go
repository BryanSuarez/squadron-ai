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
		{"v0.4.0-3-gabc123", "v0.4.0", false, true}, // por delante de la versión
		{"v0.4.0-dirty", "v0.5.0", true, true},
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

	noAuth := func(_ context.Context, _ []byte, _ []string, a ...string) ([]byte, error) {
		return nil, errors.New("To get started with GitHub CLI, please run:  gh auth login")
	}
	r = runGH(t, noAuth, args...)
	ok, checks = checksByName(t, r.stdout)
	if r.code != 1 || ok || checks["gh"].Status != checkError || checks["gh"].Fix == "" {
		t.Fatalf("sin sesión de gh doctor debe fallar con cómo arreglarlo: code %d %s", r.code, r.stdout)
	}
}

// fakeRelease publica un tar.gz con un sq falso y su checksums.txt.
type fakeRelease struct {
	tag, binary string
	badSum      bool
}

func (f fakeRelease) run(_ context.Context, _ []byte, _ []string, args ...string) ([]byte, error) {
	joined := strings.Join(args, " ")
	switch {
	case strings.HasPrefix(joined, "release view"):
		return []byte(f.tag + "\n"), nil
	case strings.HasPrefix(joined, "release download"):
		dir := args[len(args)-1]
		asset := fmt.Sprintf("sq_%s_%s.tar.gz", runtime.GOOS, runtime.GOARCH)
		var buf bytes.Buffer
		gz := gzip.NewWriter(&buf)
		tw := tar.NewWriter(gz)
		tw.WriteHeader(&tar.Header{Name: "sq", Mode: 0o755, Size: int64(len(f.binary)), Typeflag: tar.TypeReg})
		tw.Write([]byte(f.binary))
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
	if err := os.WriteFile(target, []byte("viejo"), 0o755); err != nil {
		t.Fatal(err)
	}
	read := func() string {
		data, _ := os.ReadFile(target)
		return string(data)
	}

	withVersion(t, "v0.4.0")
	r := runGH(t, fakeRelease{tag: "v0.4.0", binary: "nuevo"}.run, "update", "-path", target)
	if r.code != 0 || !strings.Contains(r.stdout, `"updated": false`) || read() != "viejo" {
		t.Fatalf("al día no debe tocar nada: %s", r.stdout)
	}

	r = runGH(t, fakeRelease{tag: "v0.5.0", binary: "nuevo", badSum: true}.run, "update", "-path", target)
	if r.code == 0 || !strings.Contains(r.stderr, "checksum") || read() != "viejo" {
		t.Fatalf("con checksum alterado no debe instalar: code %d %s %s", r.code, r.stdout, r.stderr)
	}

	r = runGH(t, fakeRelease{tag: "v0.5.0", binary: "nuevo"}.run, "update", "-check", "-path", target)
	if !strings.Contains(r.stdout, `"latest": "v0.5.0"`) || read() != "viejo" {
		t.Fatalf("-check no debe instalar: %s", r.stdout)
	}

	r = runGH(t, fakeRelease{tag: "v0.5.0", binary: "nuevo"}.run, "update", "-path", target)
	if r.code != 0 || !strings.Contains(r.stdout, `"updated": true`) || read() != "nuevo" {
		t.Fatalf("code %d: %s %s", r.code, r.stdout, r.stderr)
	}

	withVersion(t, "43b0a88")
	r = runGH(t, fakeRelease{tag: "v0.5.0", binary: "otro"}.run, "update", "-path", target)
	if !strings.Contains(r.stdout, "-force") || read() != "nuevo" {
		t.Fatalf("un sq compilado desde el código no se pisa sin -force: %s", r.stdout)
	}
}
