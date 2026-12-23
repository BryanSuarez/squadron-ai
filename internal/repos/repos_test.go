package repos

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func run(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=x", "GIT_AUTHOR_EMAIL=x@x", "GIT_COMMITTER_NAME=x", "GIT_COMMITTER_EMAIL=x@x",
		"GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func write(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

// clone deja en dir/app un clon de acme/app con un origen local.
func clone(t *testing.T, dir string) string {
	t.Helper()
	origin := filepath.Join(t.TempDir(), "origin.git")
	run(t, t.TempDir(), "init", "--quiet", "--bare", "-b", "main", origin)
	app := filepath.Join(dir, "app")
	run(t, dir, "clone", "--quiet", origin, app)
	write(t, filepath.Join(app, "README.md"), "# App\n\n```sh\npnpm install para instalar todo\n```\n\n**Portal de reclutamiento para las empresas.**\n")
	write(t, filepath.Join(app, "package.json"), `{"scripts":{"lint":"x","test":"x","dev":"x"}}`)
	write(t, filepath.Join(app, "pnpm-lock.yaml"), "")
	write(t, filepath.Join(app, "AGENTS.md"), "reglas")
	write(t, filepath.Join(app, ".gitignore"), ".env*\n")
	run(t, app, "checkout", "--quiet", "-B", "main")
	run(t, app, "add", "-A")
	run(t, app, "commit", "--quiet", "-m", "inicio")
	run(t, app, "push", "--quiet", "origin", "main")
	run(t, app, "remote", "set-head", "origin", "main")
	return app
}

func TestDiscoverReadsTheClones(t *testing.T) {
	dir := t.TempDir()
	app := clone(t, dir)
	run(t, app, "remote", "set-url", "origin", "git@github.com:acme/app.git")
	write(t, filepath.Join(dir, "notas", "x.txt"), "no es un repo")
	write(t, filepath.Join(dir, "copia", ".git"), "gitdir: /otro") // un worktree no es un clon

	all := Discover(context.Background(), []string{dir, "/no/existe"}, func(string) bool { return true })
	if len(all) != 1 {
		t.Fatalf("repos = %+v", all)
	}
	r := all[0]
	if r.Repo != "acme/app" || r.Name() != "app" || r.Path != app || r.Base != "main" || r.Guide != "AGENTS.md" ||
		r.About != "Portal de reclutamiento para las empresas." ||
		!strings.HasPrefix(r.Setup, "pnpm install") || strings.Join(r.Checks, ",") != "pnpm run lint,pnpm run test" {
		t.Fatalf("repo = %+v", r)
	}
	if out := Discover(context.Background(), []string{dir}, func(string) bool { return false }); len(out) != 0 {
		t.Fatalf("un repo fuera del alcance no se ofrece: %+v", out)
	}
}

func TestPrepareNeverTouchesTheDevCheckout(t *testing.T) {
	dir, root := t.TempDir(), t.TempDir()
	app := clone(t, dir)
	write(t, filepath.Join(app, ".env"), "CLAVE=dev")
	write(t, filepath.Join(app, ".env.production"), "CLAVE=prod")
	run(t, app, "checkout", "--quiet", "-b", "lo-mio")
	write(t, filepath.Join(app, "a-medias.txt"), "sin guardar")
	repo := Repo{Repo: "acme/app", Path: app, Base: "main"}

	w, err := Prepare(context.Background(), repo, root, "AI-9", "[Front] Avisar el vencimiento")
	if err != nil {
		t.Fatal(err)
	}
	if !w.Created || w.Branch != "feature/ai-9-avisar-el-vencimiento" || w.Worktree != filepath.Join(root, "AI-9", "app") {
		t.Fatalf("w = %+v", w)
	}
	if got := run(t, w.Worktree, "rev-parse", "HEAD"); got != run(t, app, "rev-parse", "origin/main") {
		t.Fatal("la rama sale de la última base")
	}
	if data, err := os.ReadFile(filepath.Join(w.Worktree, ".env")); err != nil || string(data) != "CLAVE=dev" {
		t.Fatalf(".env = %q, %v", data, err)
	}
	if _, err := os.Stat(filepath.Join(w.Worktree, ".env.production")); err == nil {
		t.Fatal("las credenciales de producción no se copian")
	}
	if run(t, app, "branch", "--show-current") != "lo-mio" || !strings.Contains(run(t, app, "status", "--short"), "a-medias.txt") {
		t.Fatal("el checkout del dev cambió")
	}

	// Retomar la tarea devuelve la misma copia, con lo que ya tenía.
	write(t, filepath.Join(w.Worktree, "avance.txt"), "x")
	again, err := Prepare(context.Background(), repo, root, "AI-9", "Otro título")
	if err != nil || again.Created || again.Branch != w.Branch {
		t.Fatalf("again = %+v, err = %v", again, err)
	}
	// Otra tarea en el mismo repo tiene la suya.
	other, err := Prepare(context.Background(), repo, root, "AI-10", "Otra")
	if err != nil || other.Worktree == w.Worktree || !other.Created {
		t.Fatalf("other = %+v, err = %v", other, err)
	}
	// Si alguien borró la carpeta, la rama con el trabajo se recupera.
	if err := os.RemoveAll(other.Worktree); err != nil {
		t.Fatal(err)
	}
	if back, err := Prepare(context.Background(), repo, root, "AI-10", "Otra"); err != nil || back.Branch != other.Branch {
		t.Fatalf("back = %+v, err = %v", back, err)
	}
}

func TestBranch(t *testing.T) {
	for title, want := range map[string]string{
		"[Copilot Agent] [Front] Botón de renovación": "feature/ai-1-boton-de-renovacion",
		"[Spike]": "feature/ai-1",
		"Una descripción larguísima que no cabe entera en el nombre": "feature/ai-1-una-descripcion-larguisima-que-no-cabe",
	} {
		if got := Branch("AI-1", title); got != want {
			t.Errorf("%q: %q, se esperaba %q", title, got, want)
		}
	}
}

func TestUnsavedKeepsTheWork(t *testing.T) {
	dir, root := t.TempDir(), t.TempDir()
	app := clone(t, dir)
	write(t, filepath.Join(app, ".env"), "CLAVE=dev")
	repo := Repo{Repo: "acme/app", Path: app, Base: "main"}
	ctx := context.Background()

	cases := []struct {
		name  string
		setup func(t *testing.T, wt string)
		why   string // "" = se puede borrar
	}{
		{"recién creada, con su .env", func(*testing.T, string) {}, ""},
		{"archivo sin seguimiento", func(t *testing.T, wt string) { write(t, filepath.Join(wt, "nuevo.txt"), "x") }, "sin seguimiento"},
		{"cambio sin guardar", func(t *testing.T, wt string) { write(t, filepath.Join(wt, "AGENTS.md"), "otras reglas") }, "sin guardar"},
		{"commit sin push", func(t *testing.T, wt string) {
			write(t, filepath.Join(wt, "a.txt"), "x")
			run(t, wt, "add", "-A")
			run(t, wt, "commit", "--quiet", "-m", "local")
		}, "push"},
		{"commit con push", func(t *testing.T, wt string) {
			write(t, filepath.Join(wt, "a.txt"), "x")
			run(t, wt, "add", "-A")
			run(t, wt, "commit", "--quiet", "-m", "listo")
			run(t, wt, "push", "--quiet", "origin", "HEAD")
		}, ""},
	}
	for i, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			w, err := Prepare(ctx, repo, root, "AI-"+string(rune('1'+i)), c.name)
			if err != nil {
				t.Fatal(err)
			}
			c.setup(t, w.Worktree)
			why, err := Unsaved(ctx, w.Worktree)
			if err != nil {
				t.Fatal(err)
			}
			if (c.why == "") != (why == "") || !strings.Contains(why, c.why) {
				t.Fatalf("why = %q, se esperaba %q", why, c.why)
			}
			if why != "" {
				return
			}
			if err := Remove(ctx, w.Worktree); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(w.Worktree); err == nil {
				t.Fatal("la copia sigue ahí")
			}
			if run(t, app, "branch", "--list", w.Branch) == "" {
				t.Fatal("la rama no se borra")
			}
		})
	}
	if why, err := Unsaved(ctx, t.TempDir()); err != nil || why == "" {
		t.Fatalf("una carpeta cualquiera no se borra: %q, %v", why, err)
	}
}

// Un .env que nombra producción no llega al agente, aunque se llame .env.
func TestPrepareLeavesProductionEnvBehind(t *testing.T) {
	for _, c := range []struct {
		env  string
		copy bool
	}{
		{"DB_HOST=localhost\n# antes: db.prod.example.com\n", true},
		{"PRODUCT_NAME=x\nREPRODUCE=1\n", true},
		{"DB_HOST=db.prod.example.com\n", false},
		{"NODE_ENV=production\n", false},
		{"COLA=arn:aws:sqs:us-east-1:1:mi-cola-prod\n", false},
		{"PROD_DB_HOST=10.0.0.1\n", false},
	} {
		dir, root := t.TempDir(), t.TempDir()
		app := clone(t, dir)
		write(t, filepath.Join(app, ".env"), c.env)
		w, err := Prepare(context.Background(), Repo{Repo: "acme/app", Path: app, Base: "main"}, root, "AI-9", "X")
		if err != nil {
			t.Fatal(err)
		}
		_, err = os.Stat(filepath.Join(w.Worktree, ".env"))
		if copied := err == nil; copied != c.copy || (len(w.Env) == 1) != c.copy || (len(w.EnvSkipped) == 1) == c.copy {
			t.Errorf("%q: copiado = %v, w = %+v", c.env, copied, w)
		}
	}
}

// Dos dueños pueden tener un repo con el mismo nombre: cada uno su copia.
func TestPrepareDoesNotMixReposWithTheSameName(t *testing.T) {
	root := t.TempDir()
	first := Repo{Repo: "acme/app", Path: clone(t, t.TempDir()), Base: "main"}
	second := Repo{Repo: "otro/app", Path: clone(t, t.TempDir()), Base: "main"}
	a, err := Prepare(context.Background(), first, root, "AI-9", "X")
	if err != nil {
		t.Fatal(err)
	}
	for _, created := range []bool{true, false} { // la segunda vez la retoma
		b, err := Prepare(context.Background(), second, root, "AI-9", "X")
		if err != nil || b.Created != created || b.Worktree == a.Worktree || !belongs(context.Background(), b.Worktree, second.Path) {
			t.Fatalf("b = %+v, err = %v", b, err)
		}
	}
	if again, err := Prepare(context.Background(), first, root, "AI-9", "X"); err != nil || again.Created || again.Worktree != a.Worktree {
		t.Fatalf("again = %+v, err = %v", again, err)
	}
}
