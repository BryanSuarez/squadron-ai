// Package models resuelve un perfil de modelo contra los proveedores que
// T3 Code tiene habilitados en ese momento.
//
// Un perfil es una lista ordenada de candidatos con la forma
// "proveedor/modelo@esfuerzo" (el esfuerzo es opcional). Se usa el primero
// que esté disponible; así, agregar un proveedor nuevo es habilitarlo en T3
// y sumar una línea al perfil.
//
// El proveedor de un candidato puede ser un driver de T3 (claudeAgent,
// codex…) o una instancia concreta (claudeHub). Un driver vale para todas
// sus instancias: cada dev las nombra distinto (la cuenta personal, el hub),
// y el mismo squadron.yaml tiene que servirles a todos. El orden lo decide
// Constraints.Prefer. Una instancia concreta fija esa y ninguna otra.
//
// La familia de una instancia es su driver: claudeHub y claudeAgent son la
// misma familia. La revisión cruzada compara familias, no instancias, para
// que un modelo no revise su propio código desde otra cuenta.
package models

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
)

// Candidate es un modelo concreto que un perfil está dispuesto a usar.
type Candidate struct {
	Provider string // providerInstanceId en T3, por ejemplo "codex" o "claudeAgent"
	Model    string
	Effort   string // vacío = el valor por defecto del modelo
}

// ParseCandidate interpreta "proveedor/modelo@esfuerzo".
func ParseCandidate(s string) (Candidate, error) {
	provider, rest, ok := strings.Cut(strings.TrimSpace(s), "/")
	if !ok || provider == "" || rest == "" {
		return Candidate{}, fmt.Errorf("candidato %q: se espera proveedor/modelo[@esfuerzo]", s)
	}
	model, effort, _ := strings.Cut(rest, "@")
	if model == "" {
		return Candidate{}, fmt.Errorf("candidato %q: falta el modelo", s)
	}
	return Candidate{Provider: provider, Model: model, Effort: effort}, nil
}

func (c Candidate) String() string {
	if c.Effort == "" {
		return c.Provider + "/" + c.Model
	}
	return c.Provider + "/" + c.Model + "@" + c.Effort
}

// Catalog es la respuesta de orchestrator_capabilities de T3 Code. Solo se
// declaran los campos que usamos; el resto del JSON se ignora.
type Catalog struct {
	Providers []Provider `json:"providers"`
}

type Provider struct {
	ID              string   `json:"providerInstanceId"`
	DriverKind      string   `json:"driverKind"`
	Models          []Model  `json:"models"`
	CanRunChildTask bool     `json:"canRunChildTask"`
	Constraints     []string `json:"constraints"`
}

type Model struct {
	ID      string        `json:"id"`
	Options []ModelOption `json:"options"`
}

// ModelOption trae valores de distinto tipo (texto o booleano), por eso any.
type ModelOption struct {
	ID     string `json:"id"`
	Values []any  `json:"values"`
}

func ParseCatalog(data []byte) (*Catalog, error) {
	var c Catalog
	if err := json.Unmarshal(data, &c); err != nil {
		return nil, fmt.Errorf("catálogo de T3: %w", err)
	}
	return &c, nil
}

// Target es exactamente lo que delegate_task recibe en `target`.
type Target struct {
	ProviderInstanceID string   `json:"providerInstanceId"`
	Model              string   `json:"model"`
	Options            []Option `json:"options,omitempty"`
}

type Option struct {
	ID    string `json:"id"`
	Value string `json:"value"`
}

// Skip explica por qué se descartó un candidato.
type Skip struct {
	Candidate string `json:"candidate"`
	Reason    string `json:"reason"`
}

type Resolution struct {
	Target    Target    `json:"target"`
	Candidate Candidate `json:"-"`
	// Family es la familia de la instancia elegida (su driver en T3).
	Family  string `json:"family,omitempty"`
	Skipped []Skip `json:"skipped,omitempty"`
}

// ErrNoCandidate indica que ningún candidato del perfil está disponible.
var ErrNoCandidate = errors.New("ningún candidato del perfil está disponible")

// Cada proveedor nombra distinto la opción de esfuerzo de razonamiento.
var effortOptionIDs = []string{"effort", "reasoningEffort"}

// Constraints filtra los candidatos de un perfil.
type Constraints struct {
	// Avoid descarta familias de proveedor: así un revisor nunca es de la
	// misma familia que escribió el código. Acepta instancias (codexHub) o
	// drivers (codex): los dos descartan todas las instancias de codex.
	Avoid []string
	// Prefer ordena las instancias cuando un candidato nombra un driver: las
	// de esta lista van primero y en este orden; después, la instancia que se
	// llama igual que el driver, y al final las demás.
	Prefer []string
	// Effort reemplaza el esfuerzo de todos los candidatos, por ejemplo para
	// planificar una tarea mediana con "high" en vez de "xhigh".
	Effort string
	// Requires son herramientas que el proveedor debe tener (por ejemplo linear).
	Requires []string
	// ProviderTools dice qué herramientas tiene cada proveedor.
	ProviderTools map[string][]string
}

// Resolve devuelve el primer candidato disponible que cumple las restricciones.
func (cat *Catalog) Resolve(candidates []string, cons Constraints) (Resolution, error) {
	var res Resolution
	avoid := make([]string, 0, len(cons.Avoid))
	for _, a := range cons.Avoid {
		avoid = append(avoid, cat.Family(a))
	}
	for _, raw := range candidates {
		c, err := ParseCandidate(raw)
		if err != nil {
			return res, err
		}
		if cons.Effort != "" {
			c.Effort = cons.Effort
		}
		instances := cat.instances(c.Provider, cons.Prefer)
		if len(instances) == 0 {
			reason := "proveedor no configurado en T3"
			if slices.Contains(avoid, cat.Family(c.Provider)) {
				reason = "es la familia de proveedor que hay que evitar"
			}
			res.Skipped = append(res.Skipped, Skip{Candidate: raw, Reason: reason})
			continue
		}
		for _, p := range instances {
			target, reason := cat.match(p, c, cons, avoid)
			if reason != "" {
				if len(instances) > 1 || p.ID != c.Provider {
					reason = p.ID + ": " + reason
				}
				res.Skipped = append(res.Skipped, Skip{Candidate: raw, Reason: reason})
				continue
			}
			res.Target, res.Candidate, res.Family = target, c, cat.Family(p.ID)
			return res, nil
		}
	}
	return res, ErrNoCandidate
}

// Family devuelve la familia de una instancia de T3: su driver. Un nombre que
// no está en el catálogo es su propia familia, así que un driver (codex) es
// la familia de todas sus instancias aunque ninguna se llame así.
func (cat *Catalog) Family(instance string) string {
	if instance == "" {
		return ""
	}
	for _, p := range cat.Providers {
		if p.ID == instance && p.DriverKind != "" {
			return p.DriverKind
		}
	}
	return instance
}

// instances devuelve las instancias que sirven para el proveedor de un
// candidato, en el orden en que se prueban. Un driver vale para todas sus
// instancias; cualquier otro nombre, solo para la instancia que se llama así.
func (cat *Catalog) instances(name string, prefer []string) []Provider {
	var out []Provider
	for _, p := range cat.Providers {
		if p.ID == name || p.DriverKind == name {
			out = append(out, p)
		}
	}
	rank := func(p Provider) int {
		if i := slices.Index(prefer, p.ID); i >= 0 {
			return i
		}
		if p.ID == name {
			return len(prefer)
		}
		return len(prefer) + 1
	}
	slices.SortStableFunc(out, func(a, b Provider) int { return rank(a) - rank(b) })
	return out
}

func (cat *Catalog) match(p Provider, c Candidate, cons Constraints, avoid []string) (Target, string) {
	if slices.Contains(avoid, cat.Family(p.ID)) {
		return Target{}, "es la familia de proveedor que hay que evitar"
	}
	for _, tool := range cons.Requires {
		if !slices.Contains(cons.ProviderTools[p.ID], tool) {
			return Target{}, "el proveedor no tiene " + tool
		}
	}
	if !p.CanRunChildTask {
		return Target{}, "proveedor deshabilitado en T3: " + strings.Join(p.Constraints, "; ")
	}
	j := slices.IndexFunc(p.Models, func(m Model) bool { return m.ID == c.Model })
	if j < 0 {
		return Target{}, "modelo no disponible en el proveedor"
	}
	target := Target{ProviderInstanceID: p.ID, Model: c.Model}
	if c.Effort == "" {
		return target, ""
	}
	for _, opt := range p.Models[j].Options {
		if !slices.Contains(effortOptionIDs, opt.ID) {
			continue
		}
		if !slices.ContainsFunc(opt.Values, func(v any) bool { return fmt.Sprint(v) == c.Effort }) {
			return Target{}, fmt.Sprintf("el modelo no acepta el esfuerzo %q", c.Effort)
		}
		target.Options = []Option{{ID: opt.ID, Value: c.Effort}}
		return target, ""
	}
	return Target{}, "el modelo no permite elegir el esfuerzo"
}
