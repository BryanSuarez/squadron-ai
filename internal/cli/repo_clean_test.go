package cli

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/BryanSuarez/squadron-ai/internal/repos"
	"github.com/BryanSuarez/squadron-ai/internal/store"
	"github.com/BryanSuarez/squadron-ai/internal/task"
)

func gitIn(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=x", "GIT_AUTHOR_EMAIL=x@x", "GIT_COMMITTER_NAME=x", "GIT_COMMITTER_EMAIL=x@x",
		"GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

type cleanOut struct {
	Removed []map[string]string `json:"removed"`
	Kept    []map[string]string `json:"kept"`
	DryRun  bool                `json:"dryRun"`
}

func TestRepoCleanOnlyRemovesWhatIsSafe(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	t.Setenv("HOME", home)
	root := filepath.Join(home, ".squadron", "worktrees")

	origin := filepath.Join(t.TempDir(), "origin.git")
	gitIn(t, t.TempDir(), "init", "--quiet", "--bare", "-b", "main", origin)
	app := filepath.Join(t.TempDir(), "app")
	gitIn(t, filepath.Dir(app), "clone", "--quiet", origin, app)
	if err := os.WriteFile(filepath.Join(app, ".gitignore"), []byte(".env*\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(app, ".env"), []byte("CLAVE=dev"), 0o600); err != nil {
		t.Fatal(err)
	}
	gitIn(t, app, "checkout", "--quiet", "-B", "main")
	gitIn(t, app, "add", ".gitignore")
	gitIn(t, app, "commit", "--quiet", "-m", "inicio")
	gitIn(t, app, "push", "--quiet", "origin", "main")
	repo := repos.Repo{Repo: "acme/app", Path: app, Base: "main"}

	db := filepath.Join(t.TempDir(), "sq.db")
	s, err := store.Open(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	trees := map[string]string{}
	for _, c := range []struct {
		ref    string
		closed bool
	}{{"AI-1", true}, {"AI-2", true}, {"AI-3", false}} {
		tk, _, err := s.AddTask(ctx, task.KindIssue, c.ref, c.ref, "")
		if err != nil {
			t.Fatal(err)
		}
		if c.closed {
			if _, err := s.MoveTask(ctx, tk.ID, task.Failed, "prueba"); err != nil {
				t.Fatal(err)
			}
		}
		w, err := repos.Prepare(ctx, repo, root, c.ref, c.ref)
		if err != nil {
			t.Fatal(err)
		}
		trees[c.ref] = w.Worktree
	}
	s.Close()
	// AI-2 tiene trabajo sin guardar; AI-99 no es de esta base.
	if err := os.WriteFile(filepath.Join(trees["AI-2"], "a-medias.txt"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "AI-99", "otro"), 0o700); err != nil {
		t.Fatal(err)
	}

	clean := func(args ...string) cleanOut {
		t.Helper()
		r := run(t, "", append([]string{"repo", "clean", "-db", db}, args...)...)
		if r.code != 0 {
			t.Fatalf("code %d: %s", r.code, r.stderr)
		}
		var out cleanOut
		if err := json.Unmarshal([]byte(r.stdout), &out); err != nil {
			t.Fatalf("%v: %s", err, r.stdout)
		}
		return out
	}
	why := func(out cleanOut, ref string) string {
		for _, k := range out.Kept {
			if k["ref"] == ref {
				return k["why"]
			}
		}
		return ""
	}

	dry := clean("-dry-run")
	if !dry.DryRun || len(dry.Removed) != 1 || dry.Removed[0]["ref"] != "AI-1" || dry.Removed[0]["repo"] != "app" ||
		dry.Removed[0]["worktree"] != trees["AI-1"] || len(dry.Kept) != 2 || why(dry, "AI-2") == "" || why(dry, "AI-99") == "" {
		t.Fatalf("dry = %+v", dry)
	}
	if _, err := os.Stat(trees["AI-1"]); err != nil {
		t.Fatal("-dry-run no borra nada")
	}

	out := clean()
	if out.DryRun || len(out.Removed) != 1 || out.Removed[0]["ref"] != "AI-1" || len(out.Kept) != 2 {
		t.Fatalf("out = %+v", out)
	}
	if _, err := os.Stat(filepath.Join(root, "AI-1")); !os.IsNotExist(err) {
		t.Fatal("la carpeta vacía de la tarea se quita")
	}
	for _, p := range []string{trees["AI-2"], trees["AI-3"], filepath.Join(root, "AI-99", "otro")} {
		if _, err := os.Stat(p); err != nil {
			t.Fatalf("%s se conserva", p)
		}
	}

	// Con -task, la tarea se limpia aunque siga abierta.
	if out := clean("-task", "3"); len(out.Removed) != 1 || out.Removed[0]["ref"] != "AI-3" || len(out.Kept) != 0 {
		t.Fatalf("out = %+v", out)
	}
	// Sin nada que limpiar, las listas son [] y no null.
	if r := run(t, "", "repo", "clean", "-task", "1", "-db", db); r.code != 0 || r.stdout != "{\n  \"removed\": [],\n  \"kept\": [],\n  \"dryRun\": false\n}\n" {
		t.Fatalf("code %d: %q", r.code, r.stdout)
	}
}
