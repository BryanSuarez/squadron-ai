// Package config carga y valida squadron.yaml: perfiles de modelo, roles de
// la squad y la política de cuándo consultar al humano.
package config

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/BryanSuarez/squadron-ai/internal/models"
	"github.com/BryanSuarez/squadron-ai/internal/policy"
	"github.com/BryanSuarez/squadron-ai/internal/usage"
)

type Config struct {
	Version  int                 `yaml:"version"`
	Profiles map[string][]string `yaml:"profiles"`
	// PreferProviders son las instancias de T3 que se prueban primero cuando
	// un candidato nombra un driver (claudeAgent, codex…), por ejemplo
	// [claudeHub, codexHub] para usar el hub antes que la cuenta personal.
	PreferProviders []string `yaml:"prefer_providers"`
	// ProviderTools dice qué herramientas tiene cada instancia de T3, por
	// ejemplo codex: [linear]. Los roles que las requieren solo corren ahí.
	ProviderTools map[string][]string `yaml:"provider_tools"`
	Roles         map[string]Role     `yaml:"roles"`
	// TriageRoles pueden trabajar antes de que el humano apruebe el
	// entendimiento de la tarea: leer, mapear y aclarar, nunca construir.
	TriageRoles []string `yaml:"triage_roles"`
	// TaskTypes define qué roles corresponden a cada tipo de entregable y con
	// cuánta autonomía trabaja la squad en ese tipo.
	TaskTypes map[string]TaskType `yaml:"task_types"`
	Policy    policy.Policy       `yaml:"policy"`
	Review    Review              `yaml:"review"`
	// Pricing: precio de cada modelo en dólares por millón de tokens. Sin
	// precio, el consumo de ese modelo no suma al tope de gasto y sq lo avisa.
	Pricing map[string]usage.Price `yaml:"pricing"`
	Linear  Linear                 `yaml:"linear"`
	Repos   Repos                  `yaml:"repos"`
}

// Repos dice dónde están los clones en los que trabaja la squad.
type Repos struct {
	// Dirs son las carpetas que contienen los clones; ~ es tu HOME.
	Dirs []string `yaml:"dirs"`
	// IgnoredChecks son checks de CI ajenos al repo (una integración a medio
	// quitar): su resultado no frena ni aprueba un PR.
	IgnoredChecks []string `yaml:"ignored_checks"`
}

// Expanded devuelve Dirs con ~ resuelto.
func (r Repos) Expanded() []string {
	home, err := os.UserHomeDir()
	out := make([]string, 0, len(r.Dirs))
	for _, d := range r.Dirs {
		if rest, ok := strings.CutPrefix(d, "~"); ok && err == nil {
			d = filepath.Join(home, rest)
		}
		out = append(out, d)
	}
	return out
}

// Linear configura el acceso directo a Linear (sq linear …).
type Linear struct {
	// APIKeyEnv es la variable de entorno con la API key personal. Si no
	// está definida, sq lee ~/.squadron/linear.key (con permisos 600).
	APIKeyEnv string `yaml:"api_key_env"`
	// SweepStates son los estados que barre sq linear sweep.
	SweepStates []string `yaml:"sweep_states"`
	// Teams son las claves de equipo que se barren; vacío = todos.
	Teams []string `yaml:"teams"`
	// FinishedState es el estado al que sq linear finish mueve una tarea
	// terminada, para que QA o producto la tomen desde ahí.
	FinishedState string `yaml:"finished_state"`
	// Comments: ask (por defecto) pide al humano aprobar cada resumen antes
	// de comentarlo en la tarea; auto lo publica directo.
	Comments string `yaml:"comments"`
	// Progress mantiene en la tarea un comentario con el paso en que va la
	// squad. Solo con comments: auto.
	Progress bool `yaml:"progress"`
}

const (
	CommentsAsk  = "ask"
	CommentsAuto = "auto"
)

// AsksToComment indica si el resumen pasa por el humano antes de publicarse.
func (l Linear) AsksToComment() bool { return l.Comments != CommentsAuto }

// Review configura la revisión de los PRs del equipo.
type Review struct {
	// Enabled enciende la revisión de PRs en esta instalación. La revisión la
	// detona solo el tech lead de la squad, cuando le piden revisión: en la
	// instalación de un dev queda apagada y `sq pr` no revisa nada, aunque un
	// compañero le pida revisión.
	Enabled bool `yaml:"enabled"`
	// Orgs y Repos limitan qué PRs revisa la squad: organizaciones o usuarios
	// dueños (Orgs) y repos completos owner/nombre (Repos). Un PR de fuera no
	// entra a la cola aunque pidan revisión. Los dos vacíos = sin límite, y
	// sq doctor lo avisa: cualquiera que te pida revisión en cualquier repo
	// pondría a la squad a leer su PR.
	Orgs  []string `yaml:"orgs"`
	Repos []string `yaml:"repos"`
	// Mode: calibration (por defecto) pide al humano aprobar cada revisión
	// antes de publicarla en GitHub; publish la publica directo.
	Mode string `yaml:"mode"`
	// IssueKeys son los prefijos de equipo de Linear (AI, TOK…) para
	// encontrar la tarea en la rama, el título o la descripción del PR.
	// Vacío = cualquier referencia con forma ABC-123.
	IssueKeys []string `yaml:"issue_keys"`
	// AllowNoChecks permite mergear sin humano en repos sin checks de CI. Por
	// defecto no: sin CI nadie verificó que el PR compile y pase las pruebas.
	AllowNoChecks bool `yaml:"allow_no_checks"`
	// BotTokenEnv es la variable de entorno con el token de una cuenta de
	// servicio: con ella se publican las revisiones, se aprueba y se mergea.
	// Vacío = la cuenta de gh del humano, y entonces el merge siempre pide su
	// autorización.
	BotTokenEnv string `yaml:"bot_token_env"`
	// MaxComments es el tope de comentarios por línea en una revisión.
	MaxComments int `yaml:"max_comments"`
	// TechLead es el usuario de GitHub del tech lead de la squad: a quién le
	// piden revisión los devs al abrir un PR.
	TechLead string `yaml:"tech_lead"`
	// PartLines es cuántas líneas cambiadas lleva, como mucho, cada parte
	// cuando un PR grande se revisa por partes (sq pr parts).
	PartLines int `yaml:"part_lines"`
}

const (
	ReviewCalibration = "calibration"
	ReviewPublish     = "publish"
)

// Calibrating indica si cada revisión pasa por el humano antes de publicarse.
// OwnerRe reconoce una organización o un usuario de GitHub.
var OwnerRe = regexp.MustCompile(`^[A-Za-z0-9](?:[A-Za-z0-9-]{0,38})$`)

var repoNameRe = regexp.MustCompile(`^[A-Za-z0-9._-]{1,100}$`)

func (r Review) Calibrating() bool { return r.Mode != ReviewPublish }

// Scoped indica si la revisión está limitada a organizaciones o repos.
func (r Review) Scoped() bool { return len(r.Orgs) > 0 || len(r.Repos) > 0 }

// InScope indica si la squad revisa los PRs de un repo (owner/nombre).
// GitHub no distingue mayúsculas en dueños ni en repos.
func (r Review) InScope(repo string) bool {
	if !r.Scoped() {
		return true
	}
	owner, _, _ := strings.Cut(repo, "/")
	return slices.ContainsFunc(r.Orgs, func(o string) bool { return strings.EqualFold(o, owner) }) ||
		slices.ContainsFunc(r.Repos, func(x string) bool { return strings.EqualFold(x, repo) })
}

// PartSize devuelve el tope de líneas de cada parte de un PR grande.
func (r Review) PartSize() int {
	if r.PartLines > 0 {
		return r.PartLines
	}
	return 1500
}

// CommentLimit devuelve el tope de comentarios por línea.
func (r Review) CommentLimit() int {
	if r.MaxComments > 0 {
		return r.MaxComments
	}
	return 25
}

var issueKey = regexp.MustCompile(`^[A-Z][A-Z0-9]{0,9}$`)

// TaskType es un tipo de entregable (informe, código, bug…).
type TaskType struct {
	Description string   `yaml:"description"`
	Roles       []string `yaml:"roles"`
	// Autonomy: 0 copiloto, 1 supervisado, 2 autónomo, 3 continuo. Se sube
	// con historial, salvo que el humano decida otra cosa.
	Autonomy int `yaml:"autonomy"`
}

// Role es un especialista de la squad.
type Role struct {
	Description string `yaml:"description"`
	Profile     string `yaml:"profile"`
	// Kind es el rol que recibe delegate_task de T3.
	Kind string `yaml:"kind"`
	// CrossProvider: corre en un proveedor distinto al que escribió el código.
	CrossProvider bool `yaml:"cross_provider"`
	// Checks son los roles cuyo trabajo revisa un rol cross_provider. En una
	// tarea propia, sq evita solo las familias que hicieron esos encargos.
	Checks []string `yaml:"checks"`
	// Requires son herramientas que el proveedor debe tener.
	Requires []string `yaml:"requires"`
}

var kinds = []string{"implementation", "research", "review", "design", "test", "general"}

// Load lee el archivo en path.
func Load(path string) (*Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	c, err := Parse(data)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return c, nil
}

// Parse rechaza campos desconocidos para que un error de tipeo no se
// convierta en una regla que nadie aplica.
func Parse(data []byte) (*Config, error) {
	var c Config
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(&c); err != nil {
		return nil, err
	}
	if err := c.Validate(); err != nil {
		return nil, err
	}
	return &c, nil
}

func (c *Config) Validate() error {
	var errs []error
	if c.Version != 1 {
		errs = append(errs, fmt.Errorf("version %d no soportada (se espera 1)", c.Version))
	}
	for _, name := range slices.Sorted(maps.Keys(c.Profiles)) {
		if len(c.Profiles[name]) == 0 {
			errs = append(errs, fmt.Errorf("perfil %q sin candidatos", name))
		}
		for _, raw := range c.Profiles[name] {
			if _, err := models.ParseCandidate(raw); err != nil {
				errs = append(errs, fmt.Errorf("perfil %q: %w", name, err))
			}
		}
	}
	for i, p := range c.PreferProviders {
		switch {
		case p == "":
			errs = append(errs, errors.New("prefer_providers: hay una instancia vacía"))
		case slices.Contains(c.PreferProviders[:i], p):
			errs = append(errs, fmt.Errorf("prefer_providers: %q está repetida", p))
		}
	}
	if len(c.Roles) == 0 {
		errs = append(errs, errors.New("no hay roles definidos"))
	}
	for _, name := range slices.Sorted(maps.Keys(c.Roles)) {
		r := c.Roles[name]
		if _, ok := c.Profiles[r.Profile]; !ok {
			errs = append(errs, fmt.Errorf("rol %q: el perfil %q no existe", name, r.Profile))
		}
		if !slices.Contains(kinds, r.Kind) {
			errs = append(errs, fmt.Errorf("rol %q: kind %q no es uno de %v", name, r.Kind, kinds))
		}
		for _, tool := range r.Requires {
			if !c.offers(tool) {
				errs = append(errs, fmt.Errorf("rol %q: ningún proveedor de provider_tools tiene %q", name, tool))
			}
		}
		if len(r.Checks) > 0 && !r.CrossProvider {
			errs = append(errs, fmt.Errorf("rol %q: checks solo sirve con cross_provider: true", name))
		}
		for _, checked := range r.Checks {
			if _, ok := c.Roles[checked]; !ok {
				errs = append(errs, fmt.Errorf("rol %q: checks nombra el rol %q, que no existe", name, checked))
			}
		}
	}
	for _, name := range c.TriageRoles {
		if _, ok := c.Roles[name]; !ok {
			errs = append(errs, fmt.Errorf("triage_roles: el rol %q no existe", name))
		}
	}
	if len(c.TaskTypes) == 0 {
		errs = append(errs, errors.New("no hay task_types definidos"))
	}
	for _, name := range slices.Sorted(maps.Keys(c.TaskTypes)) {
		tt := c.TaskTypes[name]
		if tt.Autonomy < 0 || tt.Autonomy > 3 {
			errs = append(errs, fmt.Errorf("task_types.%s: autonomy %d fuera de 0..3", name, tt.Autonomy))
		}
		if len(tt.Roles) == 0 {
			errs = append(errs, fmt.Errorf("task_types.%s: sin roles", name))
		}
		for _, r := range tt.Roles {
			if _, ok := c.Roles[r]; !ok {
				errs = append(errs, fmt.Errorf("task_types.%s: el rol %q no existe", name, r))
			}
		}
	}
	if err := c.Policy.Validate(); err != nil {
		errs = append(errs, err)
	}
	if m := c.Review.Mode; m != "" && m != ReviewCalibration && m != ReviewPublish {
		errs = append(errs, fmt.Errorf("review.mode %q: se espera %q o %q", m, ReviewCalibration, ReviewPublish))
	}
	for _, k := range c.Review.IssueKeys {
		if !issueKey.MatchString(k) {
			errs = append(errs, fmt.Errorf("review.issue_keys: %q no es un prefijo de Linear (AI, TOK…)", k))
		}
	}
	if c.Review.TechLead != "" && !OwnerRe.MatchString(c.Review.TechLead) {
		errs = append(errs, fmt.Errorf("review.tech_lead %q no es un usuario de GitHub", c.Review.TechLead))
	}
	if c.Review.PartLines < 0 {
		errs = append(errs, errors.New("review.part_lines no puede ser negativo"))
	}
	if c.Review.MaxComments < 0 {
		errs = append(errs, errors.New("review.max_comments no puede ser negativo"))
	}
	for _, o := range c.Review.Orgs {
		if !OwnerRe.MatchString(o) {
			errs = append(errs, fmt.Errorf("review.orgs: %q no es una organización ni un usuario de GitHub", o))
		}
	}
	if !slices.Contains([]string{"", CommentsAsk, CommentsAuto}, c.Linear.Comments) {
		errs = append(errs, fmt.Errorf("linear.comments %q: se espera %q o %q", c.Linear.Comments, CommentsAsk, CommentsAuto))
	}
	for _, r := range c.Review.Repos {
		owner, name, ok := strings.Cut(r, "/")
		if !ok || !OwnerRe.MatchString(owner) || !repoNameRe.MatchString(name) {
			errs = append(errs, fmt.Errorf("review.repos: %q no tiene la forma owner/nombre", r))
		}
	}
	for _, name := range slices.Sorted(maps.Keys(c.Pricing)) {
		if err := c.Pricing[name].Validate(); err != nil {
			errs = append(errs, fmt.Errorf("pricing.%s: %w", name, err))
		}
	}
	return errors.Join(errs...)
}

// Cost calcula el costo de un consumo; ok = false si el modelo no tiene precio.
func (c *Config) Cost(model string, input, cached, output int64) (cost float64, ok bool) {
	p, ok := c.Pricing[model]
	if !ok {
		return 0, false
	}
	return p.Cost(input, cached, output), true
}

func (c *Config) offers(tool string) bool {
	for _, tools := range c.ProviderTools {
		if slices.Contains(tools, tool) {
			return true
		}
	}
	return false
}

// Constraints arma las restricciones de modelo de un rol.
func (c *Config) Constraints(r Role, avoid []string, effort string) models.Constraints {
	return models.Constraints{Avoid: avoid, Prefer: c.PreferProviders, Effort: effort, Requires: r.Requires, ProviderTools: c.ProviderTools}
}

// TaskType devuelve un tipo de tarea por nombre.
func (c *Config) TaskType(name string) (TaskType, error) {
	tt, ok := c.TaskTypes[name]
	if !ok {
		return TaskType{}, fmt.Errorf("el tipo de tarea %q no existe; tipos: %v", name, slices.Sorted(maps.Keys(c.TaskTypes)))
	}
	return tt, nil
}

// Role devuelve el rol y la lista de candidatos de su perfil.
func (c *Config) Role(name string) (Role, []string, error) {
	r, ok := c.Roles[name]
	if !ok {
		return Role{}, nil, fmt.Errorf("el rol %q no existe; roles: %v", name, slices.Sorted(maps.Keys(c.Roles)))
	}
	return r, c.Profiles[r.Profile], nil
}

// Home es la carpeta de SquadronAI del usuario (~/.squadron).
func Home() (string, error) {
	dir, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, ".squadron"), nil
}

// ErrNoConfig indica que no hay squadron.yaml del usuario.
var ErrNoConfig = errors.New("sin archivo de configuración")

// Find busca el squadron.yaml del usuario en ~/.squadron. No mira la carpeta
// actual: sq corre dentro de los repos en los que trabaja la squad, y un
// squadron.yaml ahí podría encender la revisión, subir la autonomía o vaciar
// las rutas sensibles sin que el humano lo sepa. Otro archivo solo se usa si
// se pide con -config.
func Find() (string, error) {
	home, err := Home()
	if err != nil {
		return "", err
	}
	p := filepath.Join(home, "squadron.yaml")
	// Lstat y no Stat: un enlace roto o un archivo sin permisos se reporta
	// al leerlo, no se confunde con que no exista.
	_, err = os.Lstat(p)
	if err == nil {
		return p, nil
	}
	if !errors.Is(err, fs.ErrNotExist) {
		return "", err
	}
	return "", fmt.Errorf("no encontré %s: %w", p, ErrNoConfig)
}
