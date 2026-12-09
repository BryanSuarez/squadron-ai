package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	squadron "github.com/BryanSuarez/squadron-ai"
	"github.com/BryanSuarez/squadron-ai/internal/config"
	"github.com/BryanSuarez/squadron-ai/internal/models"
	"github.com/BryanSuarez/squadron-ai/internal/store"
)

// releaseRepo es donde se publican las versiones de sq. Un fork lo cambia al
// compilar (-ldflags "-X .../internal/cli.releaseRepo=owner/repo"), nunca en
// la configuración: de ahí sale el binario que sq update instala y el
// workflow cuya atestación exige.
var releaseRepo = "BryanSuarez/squadron-ai"

// Check es una verificación de sq doctor.
type Check struct {
	Name   string `json:"name"`
	Status string `json:"status"` // ok, warn o error
	Detail string `json:"detail"`
	Fix    string `json:"fix,omitempty"`
}

const (
	checkOK    = "ok"
	checkWarn  = "warn"
	checkError = "error"
)

// doctor revisa la instalación de punta a punta y dice cómo arreglar cada
// problema. Un warn no impide trabajar; un error sí.
func (a app) doctor(ctx context.Context, args []string) error {
	flagSet := flags("doctor")
	cfgPath := flagSet.String("config", "", "ruta de squadron.yaml")
	dbPath := flagSet.String("db", "", "ruta de la base")
	home, _ := os.UserHomeDir()
	claudeDir := flagSet.String("claude-dir", filepath.Join(home, ".claude", "skills"), "skills de Claude")
	codexDir := flagSet.String("codex-dir", filepath.Join(home, ".codex", "skills"), "skills de Codex")
	catalogPath := flagSet.String("catalog", "", "JSON de orchestrator_capabilities de T3 Code: revisa que la squad pueda delegar; - = stdin")
	if err := parse(flagSet, args); err != nil {
		return err
	}
	checks := []Check{
		pathCheck(),
		a.ghCheck(ctx),
		configCheck(*cfgPath),
		dbCheck(ctx, *dbPath),
		reviewCheck(*cfgPath),
		linearCheck(*cfgPath),
		skillsCheck("Claude", *claudeDir),
		skillsCheck("Codex", *codexDir),
		toolCheck("claude", "Claude Code", "instala Claude Code: https://claude.com/claude-code"),
		toolCheck("codex", "Codex", "instala Codex: npm install -g @openai/codex"),
		a.releaseCheck(ctx),
	}
	if *catalogPath != "" {
		checks = append(checks, a.catalogCheck(*cfgPath, *catalogPath))
	}
	ok := true
	for _, c := range checks {
		if c.Status == checkError {
			ok = false
		}
	}
	if err := a.print(map[string]any{"ok": ok, "version": Version, "checks": checks}); err != nil {
		return err
	}
	if !ok {
		return errReported
	}
	return nil
}

func pathCheck() Check {
	c := Check{Name: "path"}
	exe, err := os.Executable()
	if err != nil {
		c.Status, c.Detail = checkWarn, "no pude ubicar el binario de sq: "+err.Error()
		return c
	}
	exe, _ = filepath.EvalSymlinks(exe)
	found, err := exec.LookPath("sq")
	if err != nil {
		c.Status = checkWarn
		c.Detail = "sq no está en el PATH: los agentes no lo van a encontrar"
		c.Fix = fmt.Sprintf(`echo 'export PATH="%s:$PATH"' >> ~/.zshrc y abre otra terminal`, filepath.Dir(exe))
		return c
	}
	if real, _ := filepath.EvalSymlinks(found); real != exe {
		c.Status = checkWarn
		c.Detail = fmt.Sprintf("el sq del PATH (%s) no es este binario (%s)", found, exe)
		c.Fix = "borra el binario viejo o ajusta el orden del PATH"
		return c
	}
	c.Status, c.Detail = checkOK, found
	return c
}

func (a app) ghCheck(ctx context.Context) Check {
	c := Check{Name: "gh"}
	if _, err := a.gh(ctx, nil, nil, "auth", "status"); err != nil {
		c.Status = checkError
		c.Detail = "gh no tiene sesión o no está instalado: " + firstLine(err.Error())
		c.Fix = "instala gh (brew install gh) y corre gh auth login"
		return c
	}
	c.Status, c.Detail = checkOK, "sesión activa"
	return c
}

func configCheck(path string) Check {
	c := Check{Name: "config"}
	l, err := config.LoadLayered(squadron.DefaultConfig, path)
	if err != nil {
		c.Status, c.Detail = checkError, err.Error()
		c.Fix = "corrige el archivo o créalo de nuevo con sq config init"
		return c
	}
	c.Status, c.Detail = checkOK, strings.Join(l.Sources, " + ")
	if len(l.Sources) == 1 {
		c.Fix = "opcional: sq config init para tus prefijos de Linear y precios"
		return c
	}
	user := l.Sources[len(l.Sources)-1]
	data, err := os.ReadFile(user)
	if err != nil {
		return c // LoadLayered acaba de leerlo: si ahora falla, lo dirá el próximo comando
	}
	// Una lista propia reemplaza a la de fábrica: quien escribe
	// sensitive_paths para agregar una ruta deja de proteger las demás.
	if base, err := config.Parse(squadron.DefaultConfig); err == nil {
		var dropped []string
		for _, p := range base.Policy.SensitivePaths {
			if !slices.Contains(l.Policy.SensitivePaths, p) {
				dropped = append(dropped, p)
			}
		}
		if len(dropped) > 0 {
			c.Status = checkWarn
			c.Detail += "; tu policy.sensitive_paths quita rutas sensibles de fábrica: " + shortList(dropped, 6)
			c.Fix = "en " + user + " pasa tus rutas a policy.extra_sensitive_paths (se suman) y borra policy.sensitive_paths, salvo que quieras dejar de proteger esas"
			return c
		}
	}
	repeated, err := config.Redundant(squadron.DefaultConfig, data)
	if err != nil || len(repeated) == 0 {
		return c
	}
	c.Status = checkWarn
	c.Detail += "; repite los valores por defecto en: " + shortList(repeated, 6)
	c.Fix = "borra esas claves de " + user + " y deja solo lo que cambiaste: repetidas congelan los valores de esta versión y no te llegan los cambios de las siguientes"
	return c
}

// shortList une los primeros n nombres y dice cuántos más hay.
// reviewCheck dice si esta instalación revisa PRs. Apagada no es un problema:
// es lo normal en la máquina de un dev.
func reviewCheck(cfgPath string) Check {
	c := Check{Name: "review", Status: checkOK}
	cfg, err := loadConfig(cfgPath)
	switch {
	case err != nil:
		c.Status, c.Detail = checkWarn, "sin configuración válida no se puede revisar"
	case !cfg.Review.Enabled:
		c.Detail = "apagada: esta instalación no revisa PRs; la revisión la detona el tech lead de la squad cuando le piden revisión (review.enabled: true solo en su squadron.yaml)"
	case !cfg.Review.Scoped():
		c.Status = checkWarn
		c.Detail = "encendida en modo " + reviewMode(cfg) + ", sin límite de organizaciones: cualquier PR que te pida revisión, de cualquier repo, entra a la cola"
		c.Fix = "pon review.orgs (o review.repos) en tu squadron.yaml con las organizaciones de tu equipo"
	default:
		scope := append(slices.Clone(cfg.Review.Orgs), cfg.Review.Repos...)
		c.Detail = "encendida en modo " + reviewMode(cfg) + ": revisa los PRs que te piden revisar en " + shortList(scope, 6)
	}
	return c
}

func shortList(names []string, n int) string {
	if len(names) <= n {
		return strings.Join(names, ", ")
	}
	return fmt.Sprintf("%s y %d más", strings.Join(names[:n], ", "), len(names)-n)
}

func dbCheck(ctx context.Context, path string) Check {
	c := Check{Name: "db"}
	if path == "" {
		home, err := config.Home()
		if err != nil {
			c.Status, c.Detail = checkError, err.Error()
			return c
		}
		path = filepath.Join(home, "squadron.db")
	}
	// doctor no crea ni migra la base: solo comprueba que se pueda leer.
	if _, err := os.Lstat(path); errors.Is(err, fs.ErrNotExist) {
		c.Status, c.Detail = checkOK, path+" aún no existe: se crea al primer uso"
		return c
	}
	f, err := os.Open(path)
	if err != nil {
		c.Status, c.Detail = checkError, err.Error()
		c.Fix = "revisa el archivo o el enlace de la base"
		return c
	}
	info, err := f.Stat()
	f.Close()
	if err != nil {
		c.Status, c.Detail = checkError, err.Error()
		return c
	}
	if err := store.Health(ctx, path); err != nil {
		c.Status, c.Detail = checkError, path+": "+err.Error()
		c.Fix = "si es de una versión más nueva, sq update; si está dañada, restaura una copia o muévela a otro nombre para empezar una nueva"
		return c
	}
	c.Status, c.Detail = checkOK, fmt.Sprintf("%s (%d KB)", path, info.Size()/1024)
	return c
}

// skillsCheck compara las skills instaladas con las que trae este binario.
func skillsCheck(provider, dir string) Check {
	c := Check{Name: "skills " + strings.ToLower(provider)}
	entries, err := fs.ReadDir(squadron.Files, "skills")
	if err != nil {
		c.Status, c.Detail = checkError, err.Error()
		return c
	}
	var missing, stale []string
	for _, e := range entries {
		switch skillState(e.Name(), filepath.Join(dir, e.Name())) {
		case "missing":
			missing = append(missing, e.Name())
		case "stale":
			stale = append(stale, e.Name())
		}
	}
	switch {
	case len(missing) > 0:
		c.Status, c.Detail = checkWarn, fmt.Sprintf("faltan en %s: %s", dir, strings.Join(missing, ", "))
	case len(stale) > 0:
		c.Status, c.Detail = checkWarn, fmt.Sprintf("desactualizadas en %s: %s", dir, strings.Join(stale, ", "))
	default:
		c.Status, c.Detail = checkOK, fmt.Sprintf("%d al día en %s", len(entries), dir)
		return c
	}
	c.Fix = "sq skills install y reinicia " + provider
	return c
}

func skillState(name, dir string) string {
	root := path.Join("skills", name)
	state := "ok"
	err := fs.WalkDir(squadron.Files, root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		want, err := fs.ReadFile(squadron.Files, p)
		if err != nil {
			return err
		}
		got, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(strings.TrimPrefix(p, root))))
		if err != nil {
			state = "missing"
			return fs.SkipAll
		}
		if !bytes.Equal(got, want) {
			state = "stale"
		}
		return nil
	})
	if err != nil {
		return "missing"
	}
	return state
}

func toolCheck(bin, name, fix string) Check {
	c := Check{Name: bin}
	p, err := exec.LookPath(bin)
	if err != nil {
		c.Status, c.Detail, c.Fix = checkWarn, name+" no está en el PATH", fix
		return c
	}
	c.Status, c.Detail = checkOK, p
	return c
}

func (a app) releaseCheck(ctx context.Context) Check {
	c := Check{Name: "update"}
	latest, err := a.latestRelease(ctx)
	if err != nil {
		c.Status, c.Detail = checkWarn, "no pude consultar la última versión: "+firstLine(err.Error())
		return c
	}
	switch older, known := olderThan(Version, latest); {
	case !known:
		c.Status, c.Detail = checkOK, fmt.Sprintf("compilado desde el código (%s); la última publicada es %s", Version, latest)
	case older:
		c.Status, c.Detail, c.Fix = checkWarn, fmt.Sprintf("tienes %s y ya salió %s", Version, latest), "sq update"
	default:
		c.Status, c.Detail = checkOK, "al día ("+Version+")"
	}
	return c
}

func (a app) latestRelease(ctx context.Context) (string, error) {
	out, err := a.gh(ctx, nil, nil, "release", "view", "-R", releaseRepo, "--json", "tagName", "-q", ".tagName")
	if err != nil {
		if strings.Contains(err.Error(), "release not found") {
			return "", fmt.Errorf("aún no hay versiones publicadas en %s", releaseRepo)
		}
		return "", fmt.Errorf("consultar la última versión de %s: %w", releaseRepo, err)
	}
	tag := strings.TrimSpace(string(out))
	if !release.MatchString(tag) {
		return "", fmt.Errorf("la última versión de %s (%q) no es del canal estable vX.Y.Z", releaseRepo, tag)
	}
	return tag, nil
}

// release es el formato de una versión publicada en el canal estable.
var release = regexp.MustCompile(`^v(\d+)\.(\d+)\.(\d+)$`)

// olderThan dice si la versión current es anterior a latest. known = false
// si current no es una versión publicada: un hash, dev o un build local
// (v0.4.0-3-gabc, v0.4.0-dirty). Esos no se comparan ni se pisan sin -force,
// porque pueden traer cambios que el release no tiene.
func olderThan(current, latest string) (older, known bool) {
	c, l := release.FindStringSubmatch(current), release.FindStringSubmatch(latest)
	if c == nil || l == nil {
		return false, false
	}
	for i := 1; i <= 3; i++ {
		ci, _ := strconv.Atoi(c[i])
		li, _ := strconv.Atoi(l[i])
		if ci != li {
			return ci < li, true
		}
	}
	return false, true
}

func firstLine(s string) string {
	s, _, _ = strings.Cut(strings.TrimSpace(s), "\n")
	return s
}

// catalogCheck revisa, con el catálogo de T3 Code a la vista, que la squad
// pueda trabajar: que haya dos familias de proveedor (la revisión cruzada no
// cierra con una sola) y que cada rol tenga un modelo donde correr. Sin esto,
// el primer aviso llega a mitad de una tarea, cuando sq delegate se niega.
func (a app) catalogCheck(cfgPath, catalogPath string) Check {
	c := Check{Name: "catalog"}
	cfg, err := loadConfig(cfgPath)
	if err != nil {
		c.Status, c.Detail = checkWarn, "no se revisó: la configuración no carga"
		return c
	}
	data, err := readInput(a.stdin, catalogPath)
	if err != nil {
		c.Status, c.Detail = checkError, err.Error()
		return c
	}
	cat, err := models.ParseCatalog(data)
	if err != nil {
		c.Status, c.Detail = checkError, err.Error()
		c.Fix = "guarda en un archivo la respuesta completa de orchestrator_capabilities de T3 Code"
		return c
	}
	var families, instances []string
	for _, p := range cat.Providers {
		if !p.CanRunChildTask {
			continue
		}
		instances = append(instances, p.ID)
		if f := cat.Family(p.ID); !slices.Contains(families, f) {
			families = append(families, f)
		}
	}
	slices.Sort(families)
	if len(families) == 0 {
		c.Status, c.Detail = checkError, "ningún proveedor del catálogo puede correr agentes"
		c.Fix = "conecta Claude Code y Codex en T3 Code"
		return c
	}
	var unresolved, single []string
	firstWhy := ""
	for _, name := range slices.Sorted(maps.Keys(cfg.Roles)) {
		r, candidates, _ := cfg.Role(name)
		res, err := cat.Resolve(candidates, cfg.Constraints(r, nil, ""))
		if err != nil {
			if firstWhy == "" && len(res.Skipped) > 0 {
				firstWhy = fmt.Sprintf(" (p. ej. %s: %s)", name, res.Skipped[0].Reason)
			}
			unresolved = append(unresolved, name)
			continue
		}
		// Un rol de revisión cruzada necesita poder salir de otra familia.
		if r.CrossProvider {
			if _, err := cat.Resolve(candidates, cfg.Constraints(r, []string{res.Family}, "")); err != nil {
				single = append(single, fmt.Sprintf("%s (solo %s)", name, res.Family))
			}
		}
	}
	detail := fmt.Sprintf("%d familias de proveedor (%s); %d de %d roles tienen modelo",
		len(families), strings.Join(families, ", "), len(cfg.Roles)-len(unresolved), len(cfg.Roles))
	var problems []string
	if len(unresolved) > 0 {
		problems = append(problems, "sin dónde correr: "+shortList(unresolved, 6)+firstWhy)
	}
	if len(single) > 0 {
		problems = append(problems, "no pueden revisar a su propia familia: "+shortList(single, 6))
	}
	switch {
	case len(families) < 2:
		c.Status = checkError
		c.Detail = detail + "; la revisión cruzada exige dos familias"
		c.Fix = "conecta el otro proveedor (Claude Code o Codex) en T3 Code"
	case len(problems) > 0:
		c.Status = checkWarn
		c.Detail = detail + "; " + strings.Join(problems, "; ")
		c.Fix = "ajusta profiles (modelos que sí tienes) o provider_tools (qué instancia tiene cada herramienta) en ~/.squadron/squadron.yaml; instancias de tu T3: " + strings.Join(instances, ", ")
	default:
		c.Status, c.Detail = checkOK, detail
	}
	return c
}
