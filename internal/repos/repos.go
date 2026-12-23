// Package repos encuentra los clones de los repositorios en la máquina del
// dev y prepara, para cada tarea, una copia de trabajo (git worktree) propia:
// así varias tareas avanzan a la vez sin tocarse ni tocar su checkout.
package repos

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
)

// Repo es un clon local y lo que un agente necesita para trabajar en él.
type Repo struct {
	Repo  string `json:"repo"` // owner/nombre
	Path  string `json:"path"` // el checkout del dev: solo para leer
	Base  string `json:"base"` // rama desde la que se trabaja y a la que va el PR
	About string `json:"about,omitempty"`
	// Setup instala las dependencias; Checks son las verificaciones del repo.
	Setup  string   `json:"setup,omitempty"`
	Checks []string `json:"checks,omitempty"`
	Guide  string   `json:"guide,omitempty"` // AGENTS.md o CLAUDE.md
}

// Name es el nombre sin el dueño.
func (r Repo) Name() string { return r.Repo[strings.Index(r.Repo, "/")+1:] }

// gitTimeout corta un git colgado (una clave SSH que pide contraseña).
const gitTimeout = 90 * time.Second

func git(ctx context.Context, dir string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, gitTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		return "", fmt.Errorf("git %s en %s: %s", args[0], dir, msg)
	}
	return strings.TrimSpace(string(out)), nil
}

// Discover busca clones de GitHub directamente dentro de dirs. inScope decide
// cuáles interesan (owner/nombre). Dos clones del mismo repo: gana el primero.
func Discover(ctx context.Context, dirs []string, inScope func(string) bool) []Repo {
	var paths []string
	for _, d := range dirs {
		entries, err := os.ReadDir(d)
		if err != nil {
			continue // una carpeta que no existe en esta máquina
		}
		for _, e := range entries {
			p := filepath.Join(d, e.Name())
			// .git es una carpeta en un clon y un archivo en un worktree:
			// una copia de trabajo de otra tarea no es un repo del catálogo.
			if info, err := os.Stat(filepath.Join(p, ".git")); err == nil && info.IsDir() {
				paths = append(paths, p)
			}
		}
	}
	found := make([]*Repo, len(paths))
	var wg sync.WaitGroup
	for i, p := range paths {
		wg.Go(func() {
			if r, ok := read(ctx, p); ok && inScope(r.Repo) {
				found[i] = &r
			}
		})
	}
	wg.Wait()
	out := []Repo{}
	for _, r := range found {
		if r != nil && !slices.ContainsFunc(out, func(x Repo) bool { return strings.EqualFold(x.Repo, r.Repo) }) {
			out = append(out, *r)
		}
	}
	slices.SortFunc(out, func(a, b Repo) int { return strings.Compare(a.Repo, b.Repo) })
	return out
}

var remoteRe = regexp.MustCompile(`github\.com[:/]([\w.-]+/[\w.-]+?)(?:\.git)?/?$`)

func read(ctx context.Context, path string) (Repo, bool) {
	url, err := git(ctx, path, "config", "--get", "remote.origin.url")
	if err != nil {
		return Repo{}, false
	}
	m := remoteRe.FindStringSubmatch(url)
	if m == nil {
		return Repo{}, false
	}
	r := Repo{Repo: m[1], Path: path, Base: base(ctx, path), About: about(path)}
	if r.Base == "" {
		return Repo{}, false // sin rama base no se sabe desde dónde trabajar
	}
	r.Setup, r.Checks = commands(path)
	for _, name := range []string{"AGENTS.md", "CLAUDE.md"} {
		if _, err := os.Stat(filepath.Join(path, name)); err == nil {
			r.Guide = name
			break
		}
	}
	return r, true
}

func base(ctx context.Context, path string) string {
	if head, err := git(ctx, path, "symbolic-ref", "--short", "refs/remotes/origin/HEAD"); err == nil {
		return strings.TrimPrefix(head, "origin/")
	}
	for _, b := range []string{"main", "master"} {
		if _, err := git(ctx, path, "rev-parse", "--verify", "--quiet", "refs/remotes/origin/"+b); err == nil {
			return b
		}
	}
	return ""
}

// managers en orden: si hay dos archivos de bloqueo, vale el primero.
var managers = []struct{ lock, name, setup string }{
	{"pnpm-lock.yaml", "pnpm", "pnpm install --frozen-lockfile --prefer-offline"},
	{"bun.lock", "bun", "bun install --frozen-lockfile"},
	{"bun.lockb", "bun", "bun install --frozen-lockfile"},
	{"yarn.lock", "yarn", "yarn install --frozen-lockfile --prefer-offline"},
	{"package-lock.json", "npm", "npm ci --prefer-offline"},
}

// commands deduce cómo se instala y se verifica el repo. Es un punto de
// partida: la guía del repo (AGENTS.md) manda.
func commands(path string) (setup string, checks []string) {
	exists := func(name string) bool { _, err := os.Stat(filepath.Join(path, name)); return err == nil }
	if exists("go.mod") {
		return "", []string{"go vet ./...", "go test ./..."}
	}
	data, err := os.ReadFile(filepath.Join(path, "package.json"))
	if err != nil {
		return "", nil
	}
	var pkg struct{ Scripts map[string]string }
	if json.Unmarshal(data, &pkg) != nil {
		return "", nil
	}
	runner := "npm"
	for _, m := range managers {
		if exists(m.lock) {
			runner, setup = m.name, m.setup
			break
		}
	}
	for _, s := range []string{"lint", "typecheck", "types:check", "test"} {
		if pkg.Scripts[s] != "" {
			checks = append(checks, runner+" run "+s)
		}
	}
	return setup, checks
}

// about es la primera frase del README: ayuda a elegir el repo de una tarea.
func about(path string) string {
	f, err := os.Open(filepath.Join(path, "README.md"))
	if err != nil {
		return ""
	}
	defer f.Close()
	code := false
	sc := bufio.NewScanner(f)
	for n := 0; n < 60 && sc.Scan(); n++ {
		line := strings.TrimSpace(sc.Text())
		if strings.HasPrefix(line, "```") {
			code = !code
			continue
		}
		line = strings.Trim(line, "*_ ")
		if code || len(line) < 25 || !unicode.IsLetter([]rune(line)[0]) {
			continue
		}
		if r := []rune(line); len(r) > 160 {
			line = string(r[:160]) + "…"
		}
		return line
	}
	return ""
}

// Worktree es la copia de trabajo de una tarea en un repo.
type Worktree struct {
	Repo
	Worktree string   `json:"worktree"`
	Branch   string   `json:"branch"`
	Created  bool     `json:"created"` // false = ya existía: la tarea se retoma
	Env      []string `json:"env,omitempty"`
	// EnvSkipped son los que no se copiaron porque apuntan a producción.
	EnvSkipped []string `json:"envSkipped,omitempty"`
}

var slugRe = regexp.MustCompile(`[^a-z0-9]+`)

var plain = strings.NewReplacer("á", "a", "é", "e", "í", "i", "ó", "o", "ú", "u", "ü", "u", "ñ", "n", "ã", "a", "õ", "o", "ç", "c")

var tagRe = regexp.MustCompile(`\[[^\]]*\]`)

// Branch nombra la rama de una tarea: feature/ai-123-que-hace.
func Branch(ref, title string) string {
	slug := slugRe.ReplaceAllString(plain.Replace(strings.ToLower(tagRe.ReplaceAllString(title, " "))), "-")
	if len(slug) > 45 {
		slug = slug[:45]
		if i := strings.LastIndex(slug, "-"); i > 0 {
			slug = slug[:i] // sin cortar una palabra
		}
	}
	return strings.TrimRight("feature/"+strings.ToLower(ref)+"-"+strings.Trim(slug, "-"), "-")
}

// envFiles son los que se copian al worktree: git no los versiona y sin ellos
// la app no levanta. Ni .env.production ni parecidos.
var envFiles = []string{".env", ".env.local"}

var prodRe = regexp.MustCompile(`(?i)(?:^|[^a-z])prod(?:uction)?(?:[^a-z]|$)`)

// pointsToProduction dice si un .env nombra producción en alguna variable. Un
// dev suele cambiar su .env para depurar contra producción y olvidarlo así; un
// agente que trabaja solo no debe recibir nunca esas credenciales. Ante la
// duda, no se copia: es preferible un agente sin .env que uno con ese.
func pointsToProduction(data []byte) bool {
	for line := range strings.SplitSeq(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line != "" && !strings.HasPrefix(line, "#") && prodRe.MatchString(strings.ReplaceAll(line, "_", " ")) {
			return true
		}
	}
	return false
}

// belongs dice si el worktree dir salió de este clon.
func belongs(ctx context.Context, dir, clone string) bool {
	common := func(p string) string {
		out, err := git(ctx, p, "rev-parse", "--path-format=absolute", "--git-common-dir")
		if err != nil {
			return ""
		}
		return out
	}
	c := common(dir)
	return c != "" && c == common(clone)
}

// Prepare deja listo el worktree de la tarea en root/<ref>/<repo>, con su
// rama desde la última versión de la base. Si ya existe, lo devuelve tal cual.
func Prepare(ctx context.Context, r Repo, root, ref, title string) (Worktree, error) {
	w := Worktree{Repo: r, Worktree: filepath.Join(root, ref, r.Name())}
	exists := func() bool { _, err := os.Stat(filepath.Join(w.Worktree, ".git")); return err == nil }
	if exists() && !belongs(ctx, w.Worktree, r.Path) {
		// Otro dueño tiene un repo con el mismo nombre en esta tarea.
		w.Worktree = filepath.Join(root, ref, strings.ReplaceAll(r.Repo, "/", "-"))
	}
	if exists() {
		if !belongs(ctx, w.Worktree, r.Path) {
			return Worktree{}, fmt.Errorf("%s es la copia de trabajo de otro repo: muévela o bórrala", w.Worktree)
		}
		var err error
		w.Branch, err = git(ctx, w.Worktree, "branch", "--show-current")
		if err == nil && Protected(r, w.Branch) {
			err = fmt.Errorf("%s está en %s: la squad nunca trabaja en la rama principal; vuelve a la rama de la tarea", w.Worktree, w.Branch)
		}
		return w, err
	}
	w.Branch, w.Created = Branch(ref, title), true
	if _, err := git(ctx, r.Path, "fetch", "--quiet", "origin", r.Base); err != nil {
		return Worktree{}, err
	}
	if err := os.MkdirAll(filepath.Dir(w.Worktree), 0o700); err != nil {
		return Worktree{}, err
	}
	args := []string{"worktree", "add", "--quiet", "--no-track", "-b", w.Branch, w.Worktree, "origin/" + r.Base}
	if _, err := git(ctx, r.Path, "rev-parse", "--verify", "--quiet", "refs/heads/"+w.Branch); err == nil {
		args = []string{"worktree", "add", "--quiet", w.Worktree, w.Branch} // se borró la carpeta, no la rama
	}
	if _, err := git(ctx, r.Path, "worktree", "prune"); err != nil {
		return Worktree{}, err
	}
	if _, err := git(ctx, r.Path, args...); err != nil {
		return Worktree{}, err
	}
	for _, name := range envFiles {
		copied, skipped, err := copyEnv(filepath.Join(r.Path, name), filepath.Join(w.Worktree, name))
		switch {
		case err != nil:
			return Worktree{}, err
		case copied:
			w.Env = append(w.Env, name)
		case skipped:
			w.EnvSkipped = append(w.EnvSkipped, name)
		}
	}
	return w, nil
}

// Protected dice si una rama es de todos: la base del repo, main o master. La
// squad solo escribe en la rama de su tarea.
func Protected(r Repo, branch string) bool {
	return branch == r.Base || branch == "main" || branch == "master"
}

// copyEnv copia un .env de desarrollo si el destino todavía no existe. skipped
// indica que no se copió porque apunta a producción.
func copyEnv(from, to string) (copied, skipped bool, err error) {
	info, err := os.Stat(from)
	if errors.Is(err, fs.ErrNotExist) || (err == nil && !info.Mode().IsRegular()) {
		return false, false, nil
	}
	if err != nil {
		return false, false, err
	}
	data, err := os.ReadFile(from)
	if err != nil {
		return false, false, err
	}
	if pointsToProduction(data) {
		return false, true, nil
	}
	f, err := os.OpenFile(to, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if errors.Is(err, fs.ErrExist) {
		return false, false, nil // el repo lo versiona
	}
	if err != nil {
		return false, false, err
	}
	_, err = f.Write(data)
	return err == nil, false, errors.Join(err, f.Close())
}

// Unsaved dice qué se perdería al borrar el worktree dir, o "" si nada: los
// cambios sin guardar, los archivos sin seguimiento (los ignorados, como los
// .env que copió Prepare, no cuentan) y un último commit que no está en
// ninguna rama remota de origin.
func Unsaved(ctx context.Context, dir string) (string, error) {
	if info, err := os.Stat(filepath.Join(dir, ".git")); err != nil || info.IsDir() {
		return "no es una copia de trabajo de sq (git worktree)", nil
	}
	status, err := git(ctx, dir, "status", "--porcelain")
	if err != nil {
		return "", err
	}
	if status != "" {
		return "tiene cambios sin guardar o archivos sin seguimiento", nil
	}
	head, err := git(ctx, dir, "rev-parse", "--verify", "--quiet", "HEAD")
	if err != nil {
		return "", err
	}
	remote, err := git(ctx, dir, "for-each-ref", "--contains", head, "--format=%(refname)", "refs/remotes/origin/")
	if err != nil {
		return "", err
	}
	if remote == "" {
		return "su último commit no está en ninguna rama de origin: haz push antes de borrarla", nil
	}
	return "", nil
}

// Remove borra el worktree dir con git worktree remove, sin tocar su rama.
func Remove(ctx context.Context, dir string) error {
	common, err := git(ctx, dir, "rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil {
		return err
	}
	// Desde el repo principal: un worktree no se quita a sí mismo.
	_, err = git(ctx, common, "worktree", "remove", dir)
	return err
}

// Change es lo que una copia de trabajo cambia respecto de su rama base.
type Change struct {
	Repo
	Worktree string `json:"worktree"`
	Branch   string `json:"branch"`
	SHA      string `json:"sha"`
	Dirty    bool   `json:"dirty"` // tiene cambios sin commit
	Stat     string `json:"stat"`
	Diff     string `json:"diff"` // sin los archivos de bloqueo
}

// noLocks deja fuera del diff lo que nadie lee línea por línea.
var noLocks = []string{".", ":(exclude,glob)**/*.lock", ":(exclude,glob)**/*.lockb", ":(exclude,glob)**/package-lock.json",
	":(exclude,glob)**/pnpm-lock.yaml", ":(exclude,glob)**/go.sum"}

// Changes lee las copias de trabajo que Prepare dejó en dir. Las que no
// cambiaron nada no cuentan.
func Changes(ctx context.Context, dir string) ([]Change, error) {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []Change
	for _, e := range entries {
		p := filepath.Join(dir, e.Name())
		if info, err := os.Stat(filepath.Join(p, ".git")); err != nil || info.IsDir() {
			continue
		}
		r, ok := read(ctx, p)
		if !ok {
			continue
		}
		c := Change{Repo: r, Worktree: p}
		from := "origin/" + r.Base + "...HEAD"
		var status string
		for _, step := range []struct {
			to   *string
			args []string
		}{
			{&c.SHA, []string{"rev-parse", "HEAD"}},
			{&c.Branch, []string{"branch", "--show-current"}},
			{&status, []string{"status", "--porcelain"}},
			{&c.Stat, []string{"diff", "--stat=160", from}},
			{&c.Diff, append([]string{"diff", from, "--"}, noLocks...)},
		} {
			if *step.to, err = git(ctx, p, step.args...); err != nil {
				return nil, err
			}
		}
		if c.Dirty = status != ""; c.Stat != "" || c.Dirty {
			out = append(out, c)
		}
	}
	return out, nil
}
