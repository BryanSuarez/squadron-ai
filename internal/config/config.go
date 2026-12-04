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
	Roles    map[string]Role     `yaml:"roles"`
	Policy   policy.Policy       `yaml:"policy"`
}

// Role es un especialista de la squad.
type Role struct {
	Description string `yaml:"description"`
	Profile     string `yaml:"profile"`
	// Kind es el rol que recibe delegate_task de T3.
	Kind string `yaml:"kind"`
	// CrossProvider: corre en un proveedor distinto al que escribió el código.
	CrossProvider bool `yaml:"cross_provider"`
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
	}
	if err := c.Policy.Validate(); err != nil {
		errs = append(errs, err)
	}
	return errors.Join(errs...)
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
