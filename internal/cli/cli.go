// Package cli implementa el comando sq. Todas las salidas son JSON para que
// los agentes de la squad las lean sin interpretar texto.
package cli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	squadron "github.com/BryanSuarez/squadron-ai"
	"github.com/BryanSuarez/squadron-ai/internal/config"
	"github.com/BryanSuarez/squadron-ai/internal/gate"
	"github.com/BryanSuarez/squadron-ai/internal/github"
	"github.com/BryanSuarez/squadron-ai/internal/models"
	"github.com/BryanSuarez/squadron-ai/internal/policy"
	"github.com/BryanSuarez/squadron-ai/internal/store"
	"github.com/BryanSuarez/squadron-ai/internal/task"
)

// Version se completa al compilar con -ldflags "-X ...cli.Version=v0.1.0".
var Version = "dev"

const helpText = `sq — SquadronAI: un escuadrón de agentes de IA especializados.

Uso:
  sq version
  sq doctor                                  revisa la instalación y dice cómo arreglarla
  sq update [-check]                         instala la última versión publicada
  sq backup [-dir D] [-keep 14]              copia consistente de la base (decisiones, veredictos, lecciones)
  sq clean [-older 720h] [-dry-run]          borra encargos y borradores de revisión viejos
  sq config init [-teams TOK,SHA] [-reviewer LOGIN] [-tech-lead -orgs ORG]
                                             crea tu squadron.yaml (solo lo personal y los equipos de tu squad);
                                             -tech-lead enciende la revisión de PRs en esas organizaciones
  sq config validate                         valida tu squadron.yaml sobre los valores por defecto
  sq start -ref AI-611 [-by PROVEEDOR/MODELO]
                                             toma una tarea de Linear: todo lo que un agente necesita, en una llamada
  sq criteria set -task N [-file F|-]        los criterios de aceptación, uno por línea
  sq criteria show -task N                   cada criterio y si otro proveedor lo comprobó
  sq progress -task N -step PASO [-note T]   en qué paso va: actualiza el comentario de avance en Linear
  sq brief -task N -for contrast|review [-note F|-] [-report F]
                                             encargo listo para delegate_task: segundo análisis o revisión del otro proveedor
  sq review add -task N -by PROVEEDOR/MODELO [-pr owner/repo#N -sha COMMIT] [-input F|-]
                                             registra la revisión de otro proveedor; sin ella no se cierra (nivel 3)
  sq repo list                               tus clones, con su rama base y sus verificaciones
  sq repo prepare -task N -repo R1,R2        copia de trabajo y rama de la tarea en cada repo
  sq repo clean [-task N] [-dry-run]         borra las copias de las tareas cerradas (o de una) sin perder trabajo
  sq models resolve -role R [-avoid P]       modelo para un rol (lee el catálogo de T3 por stdin)
  sq policy check -action plan|merge|deploy  ¿hay que consultar al humano?
  sq task add -kind issue|pr-review -ref R -title T [-repo X]
  sq task list [-all]
  sq task show -id N
  sq task classify -id N -type TIPO -note POR_QUE   tipo de entregable (report, code, bug…)
  sq task move -id N -to ESTADO [-note TEXTO]       respeta las compuertas
  sq gate propose -task N -gate G [-file F|-]       understanding | plan | delivery | publish | merge | deploy | budget
  sq gate approve|reject -task N -gate G -quote "palabras del humano"
  sq gate status -task N
  sq gate pending [-older 24h] [-brief]
  sq usage scan [-since 48h]                 lee el consumo de Claude y Codex
  sq usage report [-ref AI-611]
  sq trust                                   confianza y nivel sugerido por tipo
  sq lessons add -role R -text T -quote "palabras del humano"   lo que la squad debe recordar
  sq lessons list [-role R] [-all]
  sq lessons retire -id N
  sq step add -task N -role R -provider P -model M -status ok|rejected|failed [-cost USD] [-duration 3m] [-summary TEXTO]

  sq roles list                              el escuadrón y sus instrucciones
  sq delegate -role R -catalog F [-task N] [-avoid P] [-context F|-]
                                             encargo listo para delegate_task
  sq result check -role R [-input F|-]       valida la respuesta de un agente
  sq skills install [-claude-dir D] [-codex-dir D] [-only NOMBRE] [-force]
  sq templates export [-dir D]               copia las plantillas (PR, workflow, barrido) a una carpeta

Revisión de los PRs del equipo (solo el tech lead: review.enabled: true en su squadron.yaml):
  sq pr sync                                 trae los PRs que piden tu revisión y arma la cola
  sq pr parts -task N [-lines L] [-dry-run]  reparte un PR grande en partes (lo aprueba el humano)
  sq pr show -task N [-refresh]              foto del PR, ronda y próximo paso
  sq pr verdict -assignment A [-input F|-]
                                             registra el veredicto de un encargo de revisión
  sq pr post -task N [-message F] [-dry-run] publica los cambios pedidos (o un comentario)
  sq pr merge -task N [-dry-run]             aprueba y hace squash and merge si las reglas lo permiten
  sq pr metrics [-since 720h]                cuánto te libera la squad
  sq pr shadow [-ref owner/repo#N] [-reviewer LOGIN]   revisa en sombra un PR ya cerrado y compara con el humano

Linear (con tu API key personal):
  sq linear issue -id AI-611 [-comments]     la tarea completa
  sq linear mine [-state S1,S2] [-team AI]   tus tareas asignadas (por defecto, las abiertas)
  sq linear sweep [-state S] [-team AI]      tus tareas que sq aún no tiene (newCount)
  sq linear finish -task N [-file F|-] [-pr owner/repo#N,...] [-to ESTADO] [-dry-run]
                                             comenta el resumen para QA y producto y mueve la tarea a terminada

Opciones comunes: -config squadron.yaml, -db ~/.squadron/squadron.db
`

var errUsage = errors.New("uso inválido")

// Run ejecuta sq y devuelve el código de salida. Recibe los flujos como
// parámetros para poder probarlo sin tocar la terminal real.
func Run(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	return runWith(ctx, args, stdin, stdout, stderr, github.CLI)
}

// runWith recibe además cómo llamar a gh, para probar sin GitHub.
func runWith(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer, gh github.Runner) int {
	a := app{stdin: stdin, stdout: stdout, gh: gh}
	err := a.dispatch(ctx, args)
	var help commandHelp
	switch {
	case err == nil:
		return 0
	case errors.As(err, &help):
		fmt.Fprint(stdout, help.text())
		return 0
	case errors.Is(err, flag.ErrHelp):
		fmt.Fprint(stdout, helpText)
		return 0
	case errors.Is(err, errUsage):
		// El error y dónde está la ayuda; la ayuda entera (decenas de
		// líneas) tapaba el mensaje.
		fmt.Fprintf(stderr, "sq: %v\n%s\n", err, usageHint(args))
		a.fail(err, true)
		return 2
	case errors.Is(err, errReported):
		return 1 // la salida JSON ya explica el problema
	default:
		fmt.Fprintf(stderr, "sq: %v\n", err)
		a.fail(err, false)
		return 1
	}
}

// fail deja el error también en la salida estándar como JSON: los agentes
// leen stdout, y un fallo que solo va a stderr les llega como salida vacía.
func (a app) fail(err error, usage bool) {
	out := map[string]any{"ok": false, "error": err.Error()}
	if usage {
		out["usage"] = true
	}
	_ = a.print(out)
}

// usageHint dice cómo ver la ayuda del comando que falló.
func usageHint(args []string) string {
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") && args[0] != "help" && groupHelp(args[0]) != "" {
		return "Ayuda: sq help " + args[0]
	}
	return "Ayuda: sq help"
}

type app struct {
	stdin  io.Reader
	stdout io.Writer
	gh     github.Runner
}

func (a app) dispatch(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return flag.ErrHelp
	}
	if args[0] == "help" || isHelpFlag(args[0]) {
		return a.help(ctx, args[1:])
	}
	cmd := args[0]
	if len(args) > 1 && !strings.HasPrefix(args[1], "-") {
		cmd += " " + args[1]
		args = args[1:]
	}
	rest := args[1:]
	switch cmd {
	case "version":
		return a.print(map[string]string{"version": Version})
	case "config validate":
		return a.configValidate(rest)
	case "config show":
		return a.configShow(rest)
	case "config init":
		return a.configInit(rest)
	case "doctor":
		return a.doctor(ctx, rest)
	case "update":
		return a.update(ctx, rest)
	case "models resolve":
		return a.modelsResolve(rest)
	case "policy check":
		return a.policyCheck(ctx, rest)
	case "task add":
		return a.taskAdd(ctx, rest)
	case "task list":
		return a.taskList(ctx, rest)
	case "task show":
		return a.taskShow(ctx, rest)
	case "task move":
		return a.taskMove(ctx, rest)
	case "step add":
		return a.stepAdd(ctx, rest)
	case "task classify":
		return a.taskClassify(ctx, rest)
	case "gate propose":
		return a.gatePropose(ctx, rest)
	case "gate approve":
		return a.gateDecide(ctx, rest, true)
	case "gate reject":
		return a.gateDecide(ctx, rest, false)
	case "gate pending":
		return a.gatePending(ctx, rest)
	case "gate status":
		return a.gateStatus(ctx, rest)
	case "usage scan":
		return a.usageScan(ctx, rest)
	case "usage report":
		return a.usageReport(ctx, rest)
	case "trust":
		return a.trust(ctx, rest)
	case "roles list":
		return a.rolesList(rest)
	case "delegate":
		return a.delegate(ctx, rest)
	case "result check":
		return a.resultCheck(ctx, rest)
	case "backup":
		return a.backup(ctx, rest)
	case "clean":
		return a.clean(rest)
	case "lessons add":
		return a.lessonsAdd(ctx, rest)
	case "lessons list":
		return a.lessonsList(ctx, rest)
	case "lessons retire":
		return a.lessonsRetire(ctx, rest)
	case "templates export":
		return a.templatesExport(rest)
	case "skills install":
		return a.skillsInstall(rest)
	case "pr sync":
		return a.prSync(ctx, rest)
	case "pr parts":
		return a.prParts(ctx, rest)
	case "pr show":
		return a.prShow(ctx, rest)
	case "pr verdict":
		return a.prVerdict(ctx, rest)
	case "pr post":
		return a.prPost(ctx, rest)
	case "pr merge":
		return a.prMerge(ctx, rest)
	case "pr shadow":
		return a.prShadow(ctx, rest)
	case "pr metrics":
		return a.prMetrics(ctx, rest)
	case "linear issue":
		return a.linearIssue(ctx, rest)
	case "linear mine":
		return a.linearMine(ctx, rest)
	case "linear sweep":
		return a.linearSweep(ctx, rest)
	case "start":
		return a.start(ctx, rest)
	case "criteria set":
		return a.criteriaSet(ctx, rest)
	case "criteria show":
		return a.criteriaShow(ctx, rest)
	case "progress":
		return a.progress(ctx, rest)
	case "brief":
		return a.brief(ctx, rest)
	case "review add":
		return a.reviewAdd(ctx, rest)
	case "repo list":
		return a.repoList(ctx, rest)
	case "repo prepare":
		return a.repoPrepare(ctx, rest)
	case "repo clean":
		return a.repoClean(ctx, rest)
	case "linear finish":
		return a.linearFinish(ctx, rest)
	}
	// sq task -h, sq pr --help: la ayuda del grupo.
	if g := groupHelp(args[0]); g != "" && (len(rest) == 0 || isHelpFlag(rest[0])) {
		return commandHelp{group: g}
	}
	return fmt.Errorf("%w: comando %q desconocido", errUsage, cmd)
}

func (a app) print(v any) error {
	enc := json.NewEncoder(a.stdout)
	enc.SetIndent("", "  ")
	enc.SetEscapeHTML(false)
	return enc.Encode(v)
}

// flags crea un FlagSet que no imprime nada por su cuenta: los errores los
// reporta Run con el formato de siempre.
func flags(name string) *flag.FlagSet {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	return fs
}

// commandHelp pide mostrar la ayuda de un comando (sus opciones) o de un
// grupo de comandos (sus líneas de la ayuda general).
type commandHelp struct {
	fs    *flag.FlagSet
	group string
}

func (h commandHelp) Error() string { return "ayuda" }

func (h commandHelp) text() string {
	if h.fs == nil {
		return h.group
	}
	var b strings.Builder
	fmt.Fprintf(&b, "sq %s\n", h.fs.Name())
	if g := groupHelp(h.fs.Name()); g != "" {
		b.WriteString("\n" + g)
	}
	b.WriteString("\nOpciones:\n")
	h.fs.SetOutput(&b)
	h.fs.PrintDefaults()
	h.fs.SetOutput(io.Discard)
	return b.String()
}

func isHelpFlag(s string) bool { return s == "-h" || s == "-help" || s == "--help" }

// groupHelp devuelve las líneas de la ayuda general que hablan de un comando
// o de un grupo ("task", "pr merge"), con sus líneas de continuación.
func groupHelp(prefix string) string {
	var b strings.Builder
	in := false
	for line := range strings.SplitSeq(helpText, "\n") {
		switch {
		case strings.HasPrefix(line, "  sq "+prefix+" ") || strings.HasPrefix(line, "  sq "+prefix+"|") || line == "  sq "+prefix:
			in = true
		case strings.HasPrefix(line, "  sq ") || strings.TrimSpace(line) == "" || !strings.HasPrefix(line, "   "):
			in = false
		}
		if in {
			b.WriteString(line + "\n")
		}
	}
	return b.String()
}

// help atiende "sq help [comando]": sin argumentos la ayuda general; con un
// comando, sus opciones; con un grupo, sus comandos.
func (a app) help(ctx context.Context, rest []string) error {
	if len(rest) == 0 {
		return flag.ErrHelp
	}
	if strings.HasPrefix(rest[0], "-") {
		return flag.ErrHelp
	}
	topic := rest[:min(len(rest), 2)]
	err := a.dispatch(ctx, append(slices.Clone(topic), "-h"))
	var h commandHelp
	if errors.As(err, &h) {
		return err
	}
	return fmt.Errorf("%w: no hay ayuda para %q: corre sq help para ver los comandos", errUsage, strings.Join(topic, " "))
}

func parse(fs *flag.FlagSet, args []string) error {
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return commandHelp{fs: fs}
		}
		return fmt.Errorf("%w: %s: %v", errUsage, fs.Name(), err)
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("%w: %s: argumentos sobrantes %v", errUsage, fs.Name(), fs.Args())
	}
	return nil
}

func required(fs *flag.FlagSet, names ...string) error {
	set := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { set[f.Name] = true })
	var missing []string
	for _, n := range names {
		if !set[n] {
			missing = append(missing, "-"+n)
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("%w: %s: faltan %s", errUsage, fs.Name(), strings.Join(missing, ", "))
	}
	return nil
}

// loadConfig aplica el squadron.yaml del usuario (o el de path) sobre los
// valores por defecto que trae sq.
func loadConfig(path string) (*config.Config, error) {
	l, err := config.LoadLayered(squadron.DefaultConfig, path)
	if err != nil {
		return nil, err
	}
	return l.Config, nil
}

func openStore(ctx context.Context, path string) (*store.Store, error) {
	if path == "" {
		home, err := config.Home()
		if err != nil {
			return nil, err
		}
		path = filepath.Join(home, "squadron.db")
	}
	return store.Open(ctx, path)
}

// configShow muestra los valores vigentes que las skills necesitan leer (a
// quién pedir revisión, el tope de tamaño de un PR…) sin que tengan que
// interpretar el YAML ni adivinar un valor de fábrica. Nunca muestra secretos:
// de la cuenta de servicio solo dice si hay una configurada.
func (a app) configShow(args []string) error {
	fs := flags("config show")
	cfgPath := fs.String("config", "", "ruta de squadron.yaml")
	if err := parse(fs, args); err != nil {
		return err
	}
	l, err := config.LoadLayered(squadron.DefaultConfig, *cfgPath)
	if err != nil {
		return err
	}
	list := func(v []string) []string {
		if v == nil {
			return []string{}
		}
		return v
	}
	types := map[string]any{}
	for name, tt := range l.TaskTypes {
		types[name] = map[string]any{"roles": tt.Roles, "autonomy": tt.Autonomy}
	}
	return a.print(map[string]any{
		"sources": l.Sources,
		"review": map[string]any{
			"enabled": l.Review.Enabled, "mode": reviewMode(l.Config), "techLead": l.Review.TechLead,
			"orgs": list(l.Review.Orgs), "repos": list(l.Review.Repos), "issueKeys": list(l.Review.IssueKeys),
			"partLines": l.Review.PartSize(), "serviceAccount": l.Review.BotTokenEnv != "",
		},
		"policy": map[string]any{
			"maxChangedLines": l.Policy.MaxChangedLines, "maxReviewRounds": l.Policy.MaxReviewRounds,
			"taskBudgetTokens": l.Policy.TaskBudgetTokens, "taskBudgetUsd": l.Policy.TaskBudgetUSD,
			"planApprovalSizes": list(l.Policy.PlanApprovalSizes),
		},
		"linear": map[string]any{"teams": list(l.Linear.Teams), "sweepStates": list(l.Linear.SweepStates),
			"finishedState": l.Linear.FinishedState, "comments": commentsMode(l.Linear), "progress": l.Linear.Progress},
		"repos":     map[string]any{"dirs": list(l.Repos.Dirs), "ignoredChecks": list(l.Repos.IgnoredChecks)},
		"taskTypes": types,
	})
}

func (a app) configValidate(args []string) error {
	fs := flags("config validate")
	cfgPath := fs.String("config", "", "ruta de squadron.yaml")
	if err := parse(fs, args); err != nil {
		return err
	}
	l, err := config.LoadLayered(squadron.DefaultConfig, *cfgPath)
	if err != nil {
		return err
	}
	return a.print(map[string]any{"valid": true, "roles": len(l.Roles), "profiles": len(l.Profiles), "sources": l.Sources})
}

func (a app) configInit(args []string) error {
	fs := flags("config init")
	dest := fs.String("path", "", "dónde crear squadron.yaml; vacío = ~/.squadron/squadron.yaml")
	teams := fs.String("teams", "", "claves de equipo de Linear de tu squad, separadas por coma (TOK,SHA)")
	techLead := fs.Bool("tech-lead", false, "eres el tech lead de la squad: enciende la revisión de los PRs en los que te piden revisión")
	orgs := fs.String("orgs", "", "con -tech-lead: organizaciones de GitHub cuyos PRs revisa la squad, separadas por coma")
	reviewer := fs.String("reviewer", "", "usuario de GitHub del tech lead, a quien le pides revisión al abrir un PR")
	if err := parse(fs, args); err != nil {
		return err
	}
	content, err := config.UserFile(squadron.DefaultConfig, splitList(*teams), *techLead, splitList(*orgs), *reviewer)
	if err != nil {
		return fmt.Errorf("%w: %v", errUsage, err)
	}
	if *dest == "" {
		home, err := config.Home()
		if err != nil {
			return err
		}
		*dest = filepath.Join(home, "squadron.yaml")
	}
	if err := os.MkdirAll(filepath.Dir(*dest), 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(*dest, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if errors.Is(err, os.ErrExist) {
		return a.print(map[string]any{"created": false, "path": *dest, "reason": "ya existe: no se toca"})
	}
	if err != nil {
		return err
	}
	if _, err := f.WriteString(content); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return a.print(map[string]any{"created": true, "path": *dest})
}

func (a app) modelsResolve(args []string) error {
	fs := flags("models resolve")
	cfgPath := fs.String("config", "", "ruta de squadron.yaml")
	role := fs.String("role", "", "rol de la squad")
	avoid := fs.String("avoid", "", "proveedores a evitar (los que escribieron), separados por coma: instancia o driver; se evita toda su familia")
	catalogPath := fs.String("catalog", "-", "JSON de orchestrator_capabilities; - = stdin")
	if err := parse(fs, args); err != nil {
		return err
	}
	if err := required(fs, "role"); err != nil {
		return err
	}
	c, err := loadConfig(*cfgPath)
	if err != nil {
		return err
	}
	r, _, err := c.Role(*role)
	if err != nil {
		return err
	}
	data, err := readInput(a.stdin, *catalogPath)
	if err != nil {
		return err
	}
	res, err := resolveRole(c, *role, r, splitList(*avoid), "", data)
	if err != nil {
		return err
	}
	return a.print(struct {
		Role    string        `json:"role"`
		Kind    string        `json:"kind"`
		Target  models.Target `json:"target"`
		Family  string        `json:"family,omitempty"`
		Skipped []models.Skip `json:"skipped,omitempty"`
	}{*role, r.Kind, res.Target, res.Family, res.Skipped})
}

func (a app) policyCheck(ctx context.Context, args []string) error {
	fs := flags("policy check")
	cfgPath := fs.String("config", "", "ruta de squadron.yaml")
	dbPath := fs.String("db", "", "ruta de la base")
	action := fs.String("action", "", "plan, merge o deploy")
	size := fs.String("size", "", "tamaño de la tarea: S, M, L o XL")
	env := fs.String("env", "", "entorno del despliegue")
	files := fs.String("files", "", "archivos del PR separados por coma")
	lines := fs.Int("lines", 0, "líneas cambiadas")
	issue := fs.String("issue", "", "tarea de Linear enlazada")
	taskID := fs.Int64("task", 0, "tarea: suma su gasto acumulado")
	round := fs.Int("round", 0, "ronda de revisión")
	disagree := fs.Bool("disagree", false, "los revisores no coinciden")
	irreversible := fs.Bool("irreversible", false, "el cambio no se puede revertir")
	if err := parse(fs, args); err != nil {
		return err
	}
	if err := required(fs, "action"); err != nil {
		return err
	}
	act := policy.Action(*action)
	if act != policy.ActionPlan && act != policy.ActionMerge && act != policy.ActionDeploy {
		return fmt.Errorf("%w: -action %q: se espera plan, merge o deploy", errUsage, *action)
	}
	c, err := loadConfig(*cfgPath)
	if err != nil {
		return err
	}
	change := policy.Change{
		Action: act, Size: *size, Environment: *env, ChangedLines: *lines, LinkedIssue: *issue,
		ReviewRound: *round, Disagreement: *disagree, Irreversible: *irreversible,
	}
	if *files != "" {
		change.Files = strings.Split(*files, ",")
	}
	if *taskID != 0 {
		s, err := openStore(ctx, *dbPath)
		if err != nil {
			return err
		}
		defer s.Close()
		t, err := s.Task(ctx, *taskID)
		if err != nil {
			return err
		}
		spent, err := spend(ctx, c, s, t)
		if err != nil {
			return err
		}
		change.CostUSD, change.Tokens, change.BudgetGrants = spent.CostUSD, spent.Tokens, spent.Grants
	}
	return a.print(c.Policy.Evaluate(change))
}

func (a app) taskAdd(ctx context.Context, args []string) error {
	fs := flags("task add")
	dbPath := fs.String("db", "", "ruta de la base")
	kind := fs.String("kind", "", "issue o pr-review")
	ref := fs.String("ref", "", "AI-123 u owner/repo#45")
	title := fs.String("title", "", "título")
	repo := fs.String("repo", "", "repositorio")
	if err := parse(fs, args); err != nil {
		return err
	}
	if err := required(fs, "kind", "ref", "title"); err != nil {
		return err
	}
	k, err := task.ParseKind(*kind)
	if err != nil {
		return fmt.Errorf("%w: %v", errUsage, err)
	}
	s, err := openStore(ctx, *dbPath)
	if err != nil {
		return err
	}
	defer s.Close()
	t, created, err := s.AddTask(ctx, k, *ref, *title, *repo)
	if err != nil {
		return err
	}
	return a.print(map[string]any{"created": created, "task": t})
}

func (a app) taskList(ctx context.Context, args []string) error {
	fs := flags("task list")
	dbPath := fs.String("db", "", "ruta de la base")
	all := fs.Bool("all", false, "incluir tareas cerradas")
	if err := parse(fs, args); err != nil {
		return err
	}
	s, err := openStore(ctx, *dbPath)
	if err != nil {
		return err
	}
	defer s.Close()
	tasks, err := s.ListTasks(ctx, *all)
	if err != nil {
		return err
	}
	if tasks == nil {
		tasks = []store.Task{} // [] en vez de null
	}
	return a.print(tasks)
}

func (a app) taskShow(ctx context.Context, args []string) error {
	fs := flags("task show")
	cfgPath := fs.String("config", "", "ruta de squadron.yaml (para valorizar el consumo)")
	dbPath := fs.String("db", "", "ruta de la base")
	id := fs.Int64("id", 0, "id de la tarea")
	if err := parse(fs, args); err != nil {
		return err
	}
	if err := required(fs, "id"); err != nil {
		return err
	}
	c, err := optionalConfig(*cfgPath)
	if err != nil {
		return err
	}
	s, err := openStore(ctx, *dbPath)
	if err != nil {
		return err
	}
	defer s.Close()
	t, err := s.Task(ctx, *id)
	if err != nil {
		return err
	}
	events, err := s.Events(ctx, *id)
	if err != nil {
		return err
	}
	spent, err := spend(ctx, c, s, t)
	if err != nil {
		return err
	}
	gates, err := s.Gates(ctx, *id)
	if err != nil {
		return err
	}
	tokens, err := s.Usage(ctx, t.Ref)
	if err != nil {
		return err
	}
	delegations, err := s.Delegations(ctx, *id)
	if err != nil {
		return err
	}
	allPending, err := pendingForHuman(ctx, s, 0, false)
	if err != nil {
		return err
	}
	// Listas vacías como [] y no null: los agentes leen el JSON tal cual.
	pending := []waiting{}
	for _, p := range allPending {
		if p.Task == t.ID {
			pending = append(pending, p)
		}
	}
	if delegations == nil {
		delegations = []store.Delegation{}
	}
	over := c.Policy.OverBudget(spent.Tokens, spent.CostUSD, spent.Grants)
	if over == nil {
		over = []string{}
	}
	if spent.Unpriced == nil {
		spent.Unpriced = []string{}
	}
	// delegations y waitingOnHuman son lo que hace falta para retomar una
	// tarea en un hilo nuevo: a quién se le encargó qué y qué espera respuesta.
	return a.print(map[string]any{"task": t, "events": events, "gates": gates, "delegations": delegations,
		"waitingOnHuman": pending, "usage": tokens, "costUsd": spent.CostUSD,
		"unpricedModels": spent.Unpriced, "tokens": spent.Tokens, "budgetGrants": spent.Grants,
		"overBudget": over})
}

// optionalConfig carga la configuración si existe. Los comandos que solo
// leen la base funcionan sin ella (sin precios, el costo es solo el declarado).
func optionalConfig(path string) (*config.Config, error) {
	return loadConfig(path)
}

func (a app) taskMove(ctx context.Context, args []string) error {
	fs := flags("task move")
	cfgPath := fs.String("config", "", "ruta de squadron.yaml")
	dbPath := fs.String("db", "", "ruta de la base")
	id := fs.Int64("id", 0, "id de la tarea")
	to := fs.String("to", "", "estado destino")
	note := fs.String("note", "", "motivo")
	if err := parse(fs, args); err != nil {
		return err
	}
	if err := required(fs, "id", "to"); err != nil {
		return err
	}
	st, err := task.ParseState(*to)
	if err != nil {
		return fmt.Errorf("%w: %v", errUsage, err)
	}
	c, err := loadConfig(*cfgPath)
	if err != nil {
		return err
	}
	s, err := openStore(ctx, *dbPath)
	if err != nil {
		return err
	}
	defer s.Close()
	current, err := s.Task(ctx, *id)
	if err != nil {
		return err
	}
	gates, err := s.GateStatus(ctx, *id)
	if err != nil {
		return err
	}
	if err := gate.CheckMove(c, current.Kind, current.Type, st, gates); err != nil {
		return fmt.Errorf("tarea %s: %w", current.Ref, err)
	}
	if err := closedInLinear(ctx, c, current, st, gates); err != nil {
		return err
	}
	t, err := s.MoveTask(ctx, *id, st, *note)
	if err != nil {
		return err
	}
	return a.print(t)
}

func (a app) stepAdd(ctx context.Context, args []string) error {
	fs := flags("step add")
	dbPath := fs.String("db", "", "ruta de la base")
	var st store.Step
	fs.Int64Var(&st.TaskID, "task", 0, "id de la tarea")
	fs.StringVar(&st.Role, "role", "", "rol que hizo el trabajo")
	fs.StringVar(&st.Provider, "provider", "", "proveedor")
	fs.StringVar(&st.Model, "model", "", "modelo")
	fs.StringVar(&st.Status, "status", "", "ok, rejected o failed")
	fs.Float64Var(&st.CostUSD, "cost", 0, "costo en dólares")
	fs.DurationVar(&st.Duration, "duration", 0, "duración, por ejemplo 3m20s")
	fs.StringVar(&st.Summary, "summary", "", "resumen del resultado")
	if err := parse(fs, args); err != nil {
		return err
	}
	if err := required(fs, "task", "role", "provider", "model", "status"); err != nil {
		return err
	}
	// Un costo negativo o no numérico bajaría el gasto de la tarea y con él
	// el tope de presupuesto.
	if math.IsNaN(st.CostUSD) || math.IsInf(st.CostUSD, 0) || st.CostUSD < 0 {
		return fmt.Errorf("%w: -cost debe ser un número de dólares mayor o igual a 0", errUsage)
	}
	if st.Duration < 0 {
		return fmt.Errorf("%w: -duration no puede ser negativa", errUsage)
	}
	s, err := openStore(ctx, *dbPath)
	if err != nil {
		return err
	}
	defer s.Close()
	id, err := s.RecordStep(ctx, st)
	if err != nil {
		return err
	}
	return a.print(map[string]any{"stepId": id, "recordedAt": time.Now().UTC()})
}
