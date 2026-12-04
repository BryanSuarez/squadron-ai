// Package config carga y valida squadron.yaml: perfiles de modelo, roles de
// la squad y la política de cuándo consultar al humano.
package config

import (
	"bytes"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"

	"go.yaml.in/yaml/v3"

	"github.com/BryanSuarez/squadron-ai/internal/models"
	"github.com/BryanSuarez/squadron-ai/internal/policy"
)

type Config struct {
	Version  int                 `yaml:"version"`
	Profiles map[string][]string `yaml:"profiles"`
	// ProviderTools dice qué herramientas tiene cada proveedor, por ejemplo
	// codex: [linear]. Los roles que las requieren solo corren ahí.
	ProviderTools map[string][]string `yaml:"provider_tools"`
	Roles         map[string]Role     `yaml:"roles"`
	// TriageRoles pueden trabajar antes de que el humano apruebe el
	// entendimiento de la tarea: leer, mapear y aclarar, nunca construir.
	TriageRoles []string `yaml:"triage_roles"`
	// TaskTypes define qué roles corresponden a cada tipo de entregable y con
	// cuánta autonomía trabaja la squad en ese tipo.
	TaskTypes map[string]TaskType `yaml:"task_types"`
	Policy    policy.Policy       `yaml:"policy"`
}

// TaskType es un tipo de entregable (informe, código, bug…).
type TaskType struct {
	Description string   `yaml:"description"`
	Roles       []string `yaml:"roles"`
	// Autonomy: 0 copiloto, 1 supervisado, 2 autónomo. Se sube con historial.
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
		if tt.Autonomy < 0 || tt.Autonomy > 2 {
			errs = append(errs, fmt.Errorf("task_types.%s: autonomy %d fuera de 0..2", name, tt.Autonomy))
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
	return errors.Join(errs...)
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
func (c *Config) Constraints(r Role, avoid, effort string) models.Constraints {
	return models.Constraints{Avoid: avoid, Effort: effort, Requires: r.Requires, ProviderTools: c.ProviderTools}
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

// Find busca squadron.yaml en la carpeta actual y luego en ~/.squadron.
func Find() (string, error) {
	candidates := []string{"squadron.yaml"}
	if home, err := Home(); err == nil {
		candidates = append(candidates, filepath.Join(home, "squadron.yaml"))
	}
	for _, p := range candidates {
		if _, err := os.Stat(p); err == nil {
			return p, nil
		}
	}
	return "", fmt.Errorf("no encontré squadron.yaml en %v; copia squadron.example.yaml", candidates)
}
