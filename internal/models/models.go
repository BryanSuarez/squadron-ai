// Package models resuelve un perfil de modelo contra los proveedores que
// T3 Code tiene habilitados en ese momento.
//
// Un perfil es una lista ordenada de candidatos con la forma
// "proveedor/modelo@esfuerzo" (el esfuerzo es opcional). Se usa el primero
// que esté disponible; así, agregar un proveedor nuevo es habilitarlo en T3
// y sumar una línea al perfil.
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
	Skipped   []Skip    `json:"skipped,omitempty"`
}

// ErrNoCandidate indica que ningún candidato del perfil está disponible.
var ErrNoCandidate = errors.New("ningún candidato del perfil está disponible")

// Cada proveedor nombra distinto la opción de esfuerzo de razonamiento.
var effortOptionIDs = []string{"effort", "reasoningEffort"}

// Constraints filtra los candidatos de un perfil.
type Constraints struct {
	// Avoid descarta un proveedor: así un revisor nunca es del mismo
	// proveedor que escribió el código.
	Avoid string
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
	for _, raw := range candidates {
		c, err := ParseCandidate(raw)
		if err != nil {
			return res, err
		}
		if cons.Effort != "" {
			c.Effort = cons.Effort
		}
		target, reason := cat.match(c, cons)
		if reason != "" {
			res.Skipped = append(res.Skipped, Skip{Candidate: raw, Reason: reason})
			continue
		}
		res.Target, res.Candidate = target, c
		return res, nil
	}
	return res, ErrNoCandidate
}

func (cat *Catalog) match(c Candidate, cons Constraints) (Target, string) {
	if c.Provider == cons.Avoid {
		return Target{}, "es el proveedor que hay que evitar"
	}
	for _, tool := range cons.Requires {
		if !slices.Contains(cons.ProviderTools[c.Provider], tool) {
			return Target{}, "el proveedor no tiene " + tool
		}
	}
	i := slices.IndexFunc(cat.Providers, func(p Provider) bool { return p.ID == c.Provider })
	if i < 0 {
		return Target{}, "proveedor no configurado en T3"
	}
	p := cat.Providers[i]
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
