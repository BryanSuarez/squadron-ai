// Package policy decide cuándo la squad debe detenerse y consultar al humano.
//
// La regla es: todo lo reversible y verificable lo decide la squad; lo
// crítico (producción, cambios irreversibles, rutas sensibles, dinero,
// desacuerdos) se escala con los motivos explícitos.
package policy

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// Policy es la sección `policy` de squadron.yaml.
type Policy struct {
	// Rutas que nunca se mergean sin humano: migraciones, infra, secretos.
	SensitivePaths []string `yaml:"sensitive_paths"`
	// Rutas sensibles propias de la squad, que se suman a SensitivePaths. En
	// el archivo del usuario una lista reemplaza a la de fábrica: escribir
	// sensitive_paths para agregar una ruta quitaría las demás.
	ExtraSensitivePaths []string `yaml:"extra_sensitive_paths"`
	// Un PR más grande que esto se revisa con humano.
	MaxChangedLines int `yaml:"max_changed_lines"`
	// Tope de gasto en modelos por tarea, en dólares. Solo cuenta los
	// modelos con precio en pricing.
	TaskBudgetUSD float64 `yaml:"task_budget_usd"`
	// Tope de tokens nuevos por tarea, sumando todos sus agentes: entrada sin
	// caché (incluye la escritura de caché) más salida. La lectura de caché
	// no cuenta: cuesta una fracción. Funciona sin precios.
	TaskBudgetTokens int64 `yaml:"task_budget_tokens"`
	// Rondas de revisión antes de escalar.
	MaxReviewRounds int `yaml:"max_review_rounds"`
	// Tamaños de tarea cuyo plan aprueba el humano (S, M, L, XL).
	PlanApprovalSizes []string `yaml:"plan_approval_sizes"`
	// Entornos cuyo despliegue aprueba el humano.
	ProtectedEnvironments []string `yaml:"protected_environments"`
}

type Action string

const (
	ActionPlan   Action = "plan"
	ActionMerge  Action = "merge"
	ActionDeploy Action = "deploy"
)

// Change describe lo que la squad está por hacer.
type Change struct {
	Action       Action
	Size         string   // plan: S, M, L o XL
	Environment  string   // deploy
	Files        []string // merge
	ChangedLines int      // merge
	LinkedIssue  string   // merge: tarea de Linear enlazada
	CostUSD      float64  // gasto acumulado de la tarea
	Tokens       int64    // tokens nuevos acumulados de la tarea
	BudgetGrants int      // ampliaciones de presupuesto que aprobó el humano
	ReviewRound  int
	Disagreement bool // los revisores no coinciden
	Irreversible bool // borrados, migraciones destructivas
}

type Decision struct {
	Escalate bool     `json:"escalate"`
	Reasons  []string `json:"reasons,omitempty"`
}

var sizes = []string{"S", "M", "L", "XL"}

func (p Policy) Validate() error {
	var errs []error
	for _, pattern := range p.SensitivePaths {
		if _, err := compileGlob(pattern); err != nil {
			errs = append(errs, fmt.Errorf("policy.sensitive_paths %q: %w", pattern, err))
		}
	}
	for _, pattern := range p.ExtraSensitivePaths {
		if _, err := compileGlob(pattern); err != nil {
			errs = append(errs, fmt.Errorf("policy.extra_sensitive_paths %q: %w", pattern, err))
		}
	}
	for _, s := range p.PlanApprovalSizes {
		if !slices.Contains(sizes, strings.ToUpper(s)) {
			errs = append(errs, fmt.Errorf("policy.plan_approval_sizes: %q no es S, M, L ni XL", s))
		}
	}
	if p.MaxChangedLines < 0 || p.TaskBudgetUSD < 0 || p.TaskBudgetTokens < 0 || p.MaxReviewRounds < 0 {
		errs = append(errs, errors.New("policy: los límites no pueden ser negativos"))
	}
	return errors.Join(errs...)
}

// Evaluate junta todos los motivos para escalar, no solo el primero: el
// humano decide mejor viendo el cuadro completo.
func (p Policy) Evaluate(c Change) Decision {
	var reasons []string
	add := func(format string, args ...any) { reasons = append(reasons, fmt.Sprintf(format, args...)) }

	switch c.Action {
	case ActionPlan:
		if slices.ContainsFunc(p.PlanApprovalSizes, func(s string) bool { return strings.EqualFold(s, c.Size) }) {
			add("plan de una tarea de tamaño %s", strings.ToUpper(c.Size))
		}
	case ActionDeploy:
		if slices.ContainsFunc(p.ProtectedEnvironments, func(e string) bool { return strings.EqualFold(e, c.Environment) }) {
			add("despliegue a %s", c.Environment)
		}
	case ActionMerge:
		if c.LinkedIssue == "" {
			add("el PR no está enlazado a una tarea de Linear")
		}
		if p.MaxChangedLines > 0 && c.ChangedLines > p.MaxChangedLines {
			add("el PR cambia %d líneas (tope %d)", c.ChangedLines, p.MaxChangedLines)
		}
		if hits := p.sensitiveFiles(c.Files); len(hits) > 0 {
			add("toca rutas sensibles: %s", strings.Join(hits, ", "))
		}
	}
	if c.Irreversible {
		add("el cambio no se puede revertir")
	}
	reasons = append(reasons, p.OverBudget(c.Tokens, c.CostUSD, c.BudgetGrants)...)
	if p.MaxReviewRounds > 0 && c.ReviewRound > p.MaxReviewRounds {
		add("van %d rondas de revisión (tope %d)", c.ReviewRound, p.MaxReviewRounds)
	}
	if c.Disagreement {
		add("los revisores no se ponen de acuerdo")
	}
	return Decision{Escalate: len(reasons) > 0, Reasons: reasons}
}

// OverBudget dice por qué una tarea pasó su presupuesto; vacío si no lo
// pasó. Cada ampliación que aprobó el humano (compuerta budget) suma otro
// tope completo.
func (p Policy) OverBudget(tokens int64, usd float64, grants int) []string {
	n := int64(max(grants, 0)) + 1
	var out []string
	if limit := p.TaskBudgetTokens * n; limit > 0 && tokens > limit {
		out = append(out, fmt.Sprintf("la tarea gastó %d tokens (tope %d)", tokens, limit))
	}
	if limit := p.TaskBudgetUSD * float64(n); limit > 0 && usd > limit {
		out = append(out, fmt.Sprintf("la tarea gastó US$%.2f (tope US$%.2f)", usd, limit))
	}
	return out
}

func (p Policy) sensitiveFiles(files []string) []string {
	all := slices.Concat(p.SensitivePaths, p.ExtraSensitivePaths)
	patterns := make([]*regexp.Regexp, 0, len(all))
	for _, s := range all {
		if re, err := compileGlob(s); err == nil { // Validate ya reportó los inválidos
			patterns = append(patterns, re)
		}
	}
	var hits []string
	for _, f := range files {
		if slices.ContainsFunc(patterns, func(re *regexp.Regexp) bool { return re.MatchString(f) }) {
			hits = append(hits, f)
		}
	}
	return hits
}
