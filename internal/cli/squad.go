package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	squadron "github.com/BryanSuarez/squadron-ai"
	"github.com/BryanSuarez/squadron-ai/internal/brief"
	"github.com/BryanSuarez/squadron-ai/internal/config"
	"github.com/BryanSuarez/squadron-ai/internal/gate"
	"github.com/BryanSuarez/squadron-ai/internal/github"
	"github.com/BryanSuarez/squadron-ai/internal/models"
	"github.com/BryanSuarez/squadron-ai/internal/result"
	"github.com/BryanSuarez/squadron-ai/internal/review"
	"github.com/BryanSuarez/squadron-ai/internal/store"
	"github.com/BryanSuarez/squadron-ai/internal/task"
)

// errReported indica que el comando ya imprimió su error como JSON.
var errReported = errors.New("reportado")

// readInput lee un archivo, o stdin si la ruta es "-".
func readInput(stdin io.Reader, p string) ([]byte, error) {
	if p == "-" {
		return io.ReadAll(stdin)
	}
	return os.ReadFile(p)
}

func resolveRole(c *config.Config, name string, r config.Role, avoid []string, effort string, catalog []byte) (models.Resolution, error) {
	if r.CrossProvider && len(avoid) == 0 {
		return models.Resolution{}, fmt.Errorf("%w: el rol %q es de revisión cruzada: indica -avoid con el proveedor que escribió el código", errUsage, name)
	}
	cat, err := models.ParseCatalog(catalog)
	if err != nil {
		return models.Resolution{}, err
	}
	_, candidates, _ := c.Role(name)
	res, err := cat.Resolve(candidates, c.Constraints(r, avoid, effort))
	if err != nil {
		reasons := make([]string, len(res.Skipped))
		for i, s := range res.Skipped {
			reasons[i] = s.Candidate + ": " + s.Reason
		}
		return res, fmt.Errorf("rol %q: %w (%s)", name, err, strings.Join(reasons, "; "))
	}
	return res, nil
}

// splitList separa una lista por comas, sin vacíos ni repetidos.
func splitList(s string) []string {
	var out []string
	for _, item := range strings.Split(s, ",") {
		if item = strings.TrimSpace(item); item != "" && !slices.Contains(out, item) {
			out = append(out, item)
		}
	}
	return out
}

// avoidance es a qué familias de proveedor no se le puede encargar un rol.
type avoidance struct {
	Avoid []string
	// Fallback: en un PR, las familias a evitar sin contar los encargos
	// pendientes; se usa si con ellos no queda ningún candidato (un revisor
	// que quedó bloqueado no debe trabar la ronda).
	Fallback []string
	// Hint dice qué hacer si con Avoid no queda ningún candidato.
	Hint string
}

// crossAvoid decide qué familias de proveedor evita un rol en una tarea.
//
// En una tarea propia, un rol cross_provider con checks evita siempre las
// familias que hicieron los encargos de esos roles (o solo los de reviews),
// además de las que pida el tech lead: no depende de que recuerde quién
// escribió qué.
//
// En la revisión de un PR, si el tech lead no indica -avoid, se evitan las
// familias que ya revisaron ese commit o tienen un encargo pendiente sobre
// él, así el segundo revisor sale de la otra familia. Un -avoid explícito
// manda: la ronda igual exige dos familias para cerrar.
func crossAvoid(ctx context.Context, s *store.Store, roleName string, r config.Role, t *store.Task, pr *github.PR, part, parts int, explicit []string, reviews []int64) (avoidance, error) {
	switch {
	case t == nil:
		return avoidance{Avoid: explicit}, nil
	case pr != nil:
		if len(explicit) > 0 {
			return avoidance{Avoid: explicit}, nil
		}
		verdicts, err := s.Verdicts(ctx, t.ID)
		if err != nil {
			return avoidance{}, err
		}
		// En un PR por partes, cada parte es su propia revisión cruzada:
		// solo se evita a quien ya revisó, o tiene encargada, esta parte.
		pending, err := s.PendingFamilies(ctx, t.ID, pr.HeadSHA, part)
		if err != nil {
			return avoidance{}, err
		}
		var reviewed []string
		for _, v := range review.RoundPlanned(verdicts, pr.HeadSHA, parts).Verdicts {
			if v.Part == part && !slices.Contains(reviewed, v.Side()) {
				reviewed = append(reviewed, v.Side())
			}
		}
		out := slices.Clone(reviewed)
		for _, f := range pending {
			if !slices.Contains(out, f) {
				out = append(out, f)
			}
		}
		slices.Sort(out)
		slices.Sort(reviewed)
		av := avoidance{Avoid: out}
		if len(out) > len(reviewed) {
			// No nil aunque nadie haya dado veredicto: dos encargos colgados
			// (la sesión murió) no pueden trabar la ronda para siempre.
			av.Fallback = append([]string{}, reviewed...)
		}
		return av, nil
	case t.Kind == task.KindIssue && r.CrossProvider && len(r.Checks) > 0:
		all, err := s.Delegations(ctx, t.ID)
		if err != nil {
			return avoidance{}, err
		}
		authors := slices.DeleteFunc(all, func(d store.Delegation) bool { return !slices.Contains(r.Checks, d.Role) })
		if len(reviews) > 0 {
			var picked []store.Delegation
			for _, id := range reviews {
				i := slices.IndexFunc(authors, func(d store.Delegation) bool { return d.ID == id })
				if i < 0 {
					return avoidance{}, fmt.Errorf("%w: el encargo %d no es de %s en %s", errUsage, id, strings.Join(r.Checks, ", "), t.Ref)
				}
				picked = append(picked, authors[i])
			}
			authors = picked
		}
		if len(authors) == 0 && len(explicit) == 0 {
			return avoidance{}, fmt.Errorf("%w: el rol %q revisa el trabajo de %s y ninguno tiene encargos en %s: indica -avoid con el proveedor que lo hizo",
				errUsage, roleName, strings.Join(r.Checks, ", "), t.Ref)
		}
		av := avoidance{Avoid: slices.Clone(explicit)}
		var listed []string
		for _, d := range authors {
			if !slices.Contains(av.Avoid, d.Family) {
				av.Avoid = append(av.Avoid, d.Family)
			}
			listed = append(listed, fmt.Sprintf("#%d %s en %s", d.ID, d.Role, d.Family))
		}
		av.Hint = "los encargos que revisa este rol (" + strings.Join(listed, ", ") + ") no dejan otra familia libre: " +
			"revisa por partes con -reviews <ids de encargo>, cada parte con una familia que no la escribió, o consulta al humano"
		return av, nil
	}
	return avoidance{Avoid: explicit}, nil
}

// parseIDs lee una lista de ids separados por coma.
func parseIDs(s string) ([]int64, error) {
	var out []int64
	for _, item := range splitList(s) {
		id, err := strconv.ParseInt(item, 10, 64)
		if err != nil || id <= 0 {
			return nil, fmt.Errorf("%w: %q no es un id de encargo", errUsage, item)
		}
		out = append(out, id)
	}
	return out, nil
}

func library() (brief.Library, error) {
	home, err := config.Home()
	if err != nil {
		return brief.Library{}, err
	}
	return brief.Library{Files: squadron.Files, Overrides: filepath.Join(home, "roles")}, nil
}

func (a app) rolesList(args []string) error {
	fs := flags("roles list")
	cfgPath := fs.String("config", "", "ruta de squadron.yaml")
	if err := parse(fs, args); err != nil {
		return err
	}
	c, err := loadConfig(*cfgPath)
	if err != nil {
		return err
	}
	lib, err := library()
	if err != nil {
		return err
	}
	type row struct {
		Name          string   `json:"name"`
		Description   string   `json:"description"`
		Profile       string   `json:"profile"`
		Kind          string   `json:"kind"`
		CrossProvider bool     `json:"crossProvider,omitempty"`
		Requires      []string `json:"requires,omitempty"`
		HasPrompt     bool     `json:"hasPrompt"`
	}
	var rows []row
	for _, name := range slices.Sorted(maps.Keys(c.Roles)) {
		r := c.Roles[name]
		_, err := lib.RolePrompt(name)
		rows = append(rows, row{name, r.Description, r.Profile, r.Kind, r.CrossProvider, r.Requires, err == nil})
	}
	return a.print(rows)
}

// delegate arma todo lo que delegate_task necesita: el agente correcto, su
// aislamiento y el encargo completo. Antes valida las compuertas: un rol que
// construye no arranca si el humano no aprobó el entendimiento (y el plan,
// si escribe código).
func (a app) delegate(ctx context.Context, args []string) error {
	fs := flags("delegate")
	cfgPath := fs.String("config", "", "ruta de squadron.yaml")
	dbPath := fs.String("db", "", "ruta de la base")
	role := fs.String("role", "", "rol de la squad")
	taskID := fs.Int64("task", 0, "tarea de sq")
	avoid := fs.String("avoid", "", "proveedores a evitar, separados por coma: instancia o driver; se evita toda su familia")
	effort := fs.String("effort", "", "esfuerzo de razonamiento en lugar del del perfil")
	part := fs.Int("part", 0, "parte a revisar de un PR repartido con sq pr parts")
	catalogPath := fs.String("catalog", "", "JSON de orchestrator_capabilities; - = stdin")
	contextPath := fs.String("context", "", "contexto para el agente; - = stdin")
	briefDir := fs.String("brief-dir", "", "carpeta de los encargos (por defecto ~/.squadron/briefs)")
	inline := fs.Bool("inline", false, "incluir el encargo completo en vez de un archivo")
	reviewsFlag := fs.String("reviews", "", "ids de los encargos que revisa este rol, separados por coma (por defecto, todos los de sus checks)")
	if err := parse(fs, args); err != nil {
		return err
	}
	if err := required(fs, "role", "catalog"); err != nil {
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
	triage := slices.Contains(c.TriageRoles, *role)
	if !triage && *taskID == 0 {
		return fmt.Errorf("%w: el rol %q necesita -task para validar las compuertas", errUsage, *role)
	}

	in := brief.Input{RoleName: *role, Role: r}
	budgetWarning := ""
	title := "sq · " + *role
	var s *store.Store
	if *taskID != 0 {
		var err error
		if s, err = openStore(ctx, *dbPath); err != nil {
			return err
		}
		defer s.Close()
		t, err := s.Task(ctx, *taskID)
		if err != nil {
			return err
		}
		st, err := s.GateStatus(ctx, *taskID)
		if err != nil {
			return err
		}
		if err := gate.CheckDelegation(c, t.Kind, t.Type, *role, r, st); err != nil {
			return fmt.Errorf("tarea %s: %w", t.Ref, err)
		}
		if budgetWarning, err = checkBudget(ctx, c, s, t); err != nil {
			return fmt.Errorf("tarea %s: %w", t.Ref, err)
		}
		in.Task = &t
		title += " · " + t.Ref
	}

	// Revisar un PR del equipo: sq fija el revisor y el commit en un
	// encargo; el veredicto solo se acepta contra ese encargo.
	var pr *github.PR
	var plan []review.Part
	isShadow := false
	if in.Task != nil && in.Task.Kind == task.KindPRReview && r.Kind == "review" {
		// El encargo fija el commit que se revisa: se lee de GitHub ahora y
		// no de la foto del último sync, o los dos revisores gastarían sobre
		// un commit que el autor ya reemplazó.
		var sp store.StoredPR
		var err error
		if _, isShadow, err = s.Shadow(ctx, in.Task.ID); err != nil {
			return err
		}
		if isShadow {
			// Una sombra revisa un PR ya cerrado, tal como quedó guardado.
			if sp, err = s.PullRequest(ctx, in.Task.ID); err != nil {
				return err
			}
		} else {
			gh, _ := a.ghClient(c)
			if sp, err = refresh(ctx, c, s, gh, *in.Task); err != nil {
				return err
			}
			if sp.PR.State != "OPEN" {
				return fmt.Errorf("%s ya no está abierto en GitHub", in.Task.Ref)
			}
		}
		rin, err := prInput(ctx, c, s, *in.Task, sp)
		if err != nil {
			return err
		}
		// Con el CI corriendo o en rojo, en borrador o con conflictos, la
		// revisión se perdería: el autor va a empujar otro commit.
		if as := review.Assess(rin); !isShadow && (as.Next == review.NextWaitCI || as.Next == review.NextWaitAuthor) {
			return fmt.Errorf("%s no está listo para revisar (%s): %s", in.Task.Ref, as.Next, strings.Join(as.Why, "; "))
		}
		pr = &sp.PR
		if plan, err = s.Plan(ctx, in.Task.ID, pr.HeadSHA); err != nil {
			return err
		}
		switch {
		case len(plan) == 0 && *part != 0:
			return fmt.Errorf("%w: %s se revisa entero; para repartirlo en partes corre antes sq pr parts -task %d", errUsage, in.Task.Ref, in.Task.ID)
		case len(plan) > 0 && (*part < 1 || *part > len(plan)):
			return fmt.Errorf("%w: %s se revisa en %d partes: indica -part entre 1 y %d (faltan: %s)",
				errUsage, in.Task.Ref, len(plan), len(plan), strings.Join(rin.Round.Missing, ", "))
		}
	} else if *part != 0 {
		return fmt.Errorf("%w: -part solo aplica al revisar un PR del equipo", errUsage)
	}
	reviews, err := parseIDs(*reviewsFlag)
	if err != nil {
		return err
	}
	av, err := crossAvoid(ctx, s, *role, r, in.Task, pr, *part, len(plan), splitList(*avoid), reviews)
	if err != nil {
		return err
	}

	if *catalogPath == "-" && *contextPath == "-" {
		return fmt.Errorf("%w: -catalog y -context no pueden leer los dos de stdin: guarda uno en un archivo", errUsage)
	}
	catalog, err := readInput(a.stdin, *catalogPath)
	if err != nil {
		return err
	}
	avoided, note := av.Avoid, ""
	res, err := resolveRole(c, *role, r, avoided, *effort, catalog)
	if errors.Is(err, models.ErrNoCandidate) && av.Fallback != nil {
		if res, err = resolveRole(c, *role, r, av.Fallback, *effort, catalog); err == nil {
			avoided = av.Fallback
			note = "con los encargos pendientes no quedaba otra familia: se ignoraron los que no tienen veredicto"
		}
	}
	if errors.Is(err, models.ErrNoCandidate) && av.Hint != "" {
		err = fmt.Errorf("%w; %s", err, av.Hint)
	}
	if err != nil {
		return err
	}
	if *contextPath != "" {
		data, err := readInput(a.stdin, *contextPath)
		if err != nil {
			return err
		}
		in.Context = string(data)
	}
	// Las correcciones que el humano pidió recordar viajan en cada encargo
	// del rol: así una revisión rechazada no se repite en el PR siguiente.
	// Un rol de triage se delega sin tarea y sin base abierta: se abre aquí.
	if s == nil {
		var err error
		if s, err = openStore(ctx, *dbPath); err != nil {
			return err
		}
		defer s.Close()
	}
	lessons, err := s.Lessons(ctx, *role, false)
	if err != nil {
		return err
	}
	if n := len(lessons); n > 0 {
		lessons = lessons[max(0, n-maxLessonsInBrief):]
		var b strings.Builder
		b.WriteString("## Lecciones del tech lead humano\n\nCorrecciones que pidió recordar en trabajos anteriores. Tenlas en cuenta:\n\n")
		for _, l := range lessons {
			fmt.Fprintf(&b, "- %s\n", strings.ReplaceAll(l.Text, "\n", " "))
		}
		in.Context = b.String() + "\n" + in.Context
	}
	var assignment *store.Assignment
	if pr != nil {
		asg, err := s.AddAssignment(ctx, store.Assignment{TaskID: in.Task.ID,
			Provider: res.Target.ProviderInstanceID, Family: res.Family, Model: res.Target.Model, HeadSHA: pr.HeadSHA,
			Part: *part, Parts: len(plan)})
		if err != nil {
			return err
		}
		assignment = &asg
		var files []string
		if *part > 0 {
			files = plan[*part-1].Files
		}
		in.Context = reviewBrief(asg, *pr, files) + "\n" + in.Context
		if isShadow {
			in.Context = shadowNote + "\n" + in.Context
		}
	}
	lib, err := library()
	if err != nil {
		return err
	}
	text, err := lib.Compose(in)
	if err != nil {
		return err
	}

	// Por defecto el encargo va en un archivo y el agente recibe solo un
	// puntero: el tech lead no repite miles de tokens en cada delegación.
	briefPath := ""
	if !*inline {
		if briefPath, err = writeBrief(*briefDir, in, text); err != nil {
			return err
		}
		text = pointer(in, briefPath)
	}
	var delegationID int64
	if in.Task != nil {
		d, err := s.AddDelegation(ctx, store.Delegation{TaskID: in.Task.ID, Role: *role,
			Provider: res.Target.ProviderInstanceID, Family: res.Family, Model: res.Target.Model})
		if err != nil {
			return err
		}
		delegationID = d.ID
	}

	// La marca de la tarea: con ella sq reconoce este hilo en los registros
	// y le cobra a la tarea lo que gasta el tech lead, no solo los agentes.
	thread := ""
	if in.Task != nil {
		thread = in.Task.Thread
	}
	type delegateTask struct {
		Title     string        `json:"title"`
		Role      string        `json:"role"`
		Isolation string        `json:"isolation"`
		Target    models.Target `json:"target"`
		Task      string        `json:"task"`
	}
	return a.print(struct {
		SquadRole    string            `json:"squadRole"`
		DelegationID int64             `json:"delegationId,omitempty"`
		Family       string            `json:"family,omitempty"`
		Avoided      []string          `json:"avoided,omitempty"`
		Note         string            `json:"note,omitempty"`
		Warning      string            `json:"warning,omitempty"`
		BriefPath    string            `json:"briefPath,omitempty"`
		Thread       string            `json:"thread,omitempty"`
		Assignment   *store.Assignment `json:"assignment,omitempty"`
		Delegate     delegateTask      `json:"delegate"`
		Skipped      []models.Skip     `json:"skipped,omitempty"`
	}{
		SquadRole:    *role,
		DelegationID: delegationID,
		Family:       res.Family,
		Avoided:      avoided,
		Note:         note,
		Warning:      budgetWarning,
		BriefPath:    briefPath,
		Thread:       thread,
		Assignment:   assignment,
		Delegate:     delegateTask{title, r.Kind, brief.Isolation(r.Kind), res.Target, text},
		Skipped:      res.Skipped,
	})
}

func writeBrief(dir string, in brief.Input, text string) (string, error) {
	if dir == "" {
		home, err := config.Home()
		if err != nil {
			return "", err
		}
		dir = filepath.Join(home, "briefs")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	ref := "sin-tarea"
	if in.Task != nil {
		ref = in.Task.Ref
	}
	name := fmt.Sprintf("%s-%s-%s.md", sanitize(ref), in.RoleName, time.Now().Format("20060102-150405.000"))
	p := filepath.Join(dir, name)
	return p, os.WriteFile(p, []byte(text), 0o600)
}

func sanitize(s string) string {
	return strings.Map(func(r rune) rune {
		if r == '/' || r == '#' || r == ' ' {
			return '-'
		}
		return r
	}, s)
}

// pointer es el mensaje corto que recibe el agente. Repite el rol y la
// referencia para que sq usage pueda atribuirle su consumo.
func pointer(in brief.Input, path string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# Rol: %s · SquadronAI\n\n", in.RoleName)
	if in.Task != nil {
		fmt.Fprintf(&b, "- Referencia: %s\n\n", in.Task.Ref)
	}
	fmt.Fprintf(&b, "Tu encargo completo está en `%s`. Léelo entero antes de empezar, síguelo al pie de la letra y termina con el bloque ```json que pide.\n", path)
	return b.String()
}

func (a app) resultCheck(ctx context.Context, args []string) error {
	fs := flags("result check")
	cfgPath := fs.String("config", "", "ruta de squadron.yaml")
	dbPath := fs.String("db", "", "ruta de la base")
	role := fs.String("role", "", "rol que respondió")
	taskID := fs.Int64("task", 0, "tarea: valida que el plan solo use roles permitidos para su tipo")
	input := fs.String("input", "-", "respuesta del agente; - = stdin")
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
	text, err := readInput(a.stdin, *input)
	if err != nil {
		return err
	}
	roleExists := func(name string) bool { _, ok := c.Roles[name]; return ok }
	res, err := result.Parse(string(text), r.Kind, roleExists)
	if err != nil {
		if perr := a.print(map[string]any{"valid": false, "errors": strings.Split(err.Error(), "\n")}); perr != nil {
			return perr
		}
		return errReported
	}
	// Un plan con roles que el tipo de tarea no permite se descubre aquí y
	// no en la tercera oleada, cuando sq delegate se niegue.
	if res.Plan != nil && *taskID != 0 {
		st, err := openStore(ctx, *dbPath)
		if err != nil {
			return err
		}
		t, err := st.Task(ctx, *taskID)
		st.Close()
		if err != nil {
			return err
		}
		if tt, ok := c.TaskTypes[t.Type]; ok {
			var bad []string
			for _, sub := range res.Plan.Subtasks {
				if !slices.Contains(tt.Roles, sub.Role) && !slices.Contains(c.TriageRoles, sub.Role) {
					bad = append(bad, fmt.Sprintf("plan.subtasks %s: el rol %q no trabaja en tareas de tipo %q (roles permitidos: %s)",
						sub.ID, sub.Role, t.Type, strings.Join(tt.Roles, ", ")))
				}
			}
			if len(bad) > 0 {
				if perr := a.print(map[string]any{"valid": false, "errors": bad}); perr != nil {
					return perr
				}
				return errReported
			}
		}
	}
	out := map[string]any{"valid": true, "result": res}
	if res.Plan != nil {
		out["waves"], _ = res.Plan.Waves(roleExists) // ya validado
	}
	if r.Kind == "review" {
		out["blockers"] = res.HasBlockers()
	}
	return a.print(out)
}

// skillsInstall copia las skills a Claude y Codex. Solo sobrescribe carpetas
// que instaló sq (las marca con .squadron), salvo con -force.
func (a app) skillsInstall(args []string) error {
	flagSet := flags("skills install")
	home, _ := os.UserHomeDir()
	claudeDir := flagSet.String("claude-dir", filepath.Join(home, ".claude", "skills"), "skills de Claude; vacío = omitir")
	codexDir := flagSet.String("codex-dir", filepath.Join(home, ".codex", "skills"), "skills de Codex; vacío = omitir")
	force := flagSet.Bool("force", false, "sobrescribir aunque la carpeta no sea de sq")
	only := flagSet.String("only", "", "instalar solo esta skill (p. ej. preparar-pr en el repo de un dev)")
	if err := parse(flagSet, args); err != nil {
		return err
	}
	names, err := fs.ReadDir(squadron.Files, "skills")
	if err != nil {
		return err
	}
	if *only != "" {
		names = slices.DeleteFunc(names, func(e fs.DirEntry) bool { return e.Name() != *only })
		if len(names) == 0 {
			return fmt.Errorf("%w: la skill %q no existe", errUsage, *only)
		}
	}
	var installed []string
	for _, dest := range []string{*claudeDir, *codexDir} {
		if dest == "" {
			continue
		}
		for _, entry := range names {
			dir := filepath.Join(dest, entry.Name())
			if err := installSkill(entry.Name(), dir, *force); err != nil {
				return err
			}
			installed = append(installed, dir)
		}
	}
	return a.print(map[string]any{"installed": installed})
}

const marker = ".squadron"

func installSkill(name, dir string, force bool) error {
	if _, err := os.Stat(dir); err == nil && !force {
		if _, err := os.Stat(filepath.Join(dir, marker)); err != nil {
			return fmt.Errorf("%s ya existe y no la instaló sq; usa -force para reemplazarla", dir)
		}
	}
	root := path.Join("skills", name)
	err := fs.WalkDir(squadron.Files, root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		target := filepath.Join(dir, filepath.FromSlash(strings.TrimPrefix(p, root)))
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		data, err := fs.ReadFile(squadron.Files, p)
		if err != nil {
			return err
		}
		return os.WriteFile(target, data, 0o644)
	})
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, marker), []byte("instalada por sq skills install\n"), 0o644)
}

// templatesExport copia a una carpeta las plantillas que viajan en el
// binario: la plantilla de PR y el workflow de primera revisión para los
// repos del equipo, y el script del barrido. Quien instaló sq como binario no
// tiene el repo clonado para copiarlas de ahí.
func (a app) templatesExport(args []string) error {
	flagSet := flags("templates export")
	dir := flagSet.String("dir", "", "carpeta de destino; vacío = ~/.squadron/templates")
	if err := parse(flagSet, args); err != nil {
		return err
	}
	if *dir == "" {
		home, err := config.Home()
		if err != nil {
			return err
		}
		*dir = filepath.Join(home, "templates")
	}
	written := []string{}
	err := fs.WalkDir(squadron.Files, "templates", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := fs.ReadFile(squadron.Files, p)
		if err != nil {
			return err
		}
		dest := filepath.Join(*dir, filepath.FromSlash(strings.TrimPrefix(p, "templates/")))
		if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
			return err
		}
		mode := os.FileMode(0o644)
		if bytes.HasPrefix(data, []byte("#!")) {
			mode = 0o755 // los scripts quedan ejecutables
		}
		if err := os.WriteFile(dest, data, mode); err != nil {
			return err
		}
		written = append(written, dest)
		return nil
	})
	if err != nil {
		return err
	}
	return a.print(map[string]any{"dir": *dir, "written": written})
}
