package config

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"

	"go.yaml.in/yaml/v3"
)

// Loaded es la configuración efectiva y de dónde salió.
type Loaded struct {
	*Config
	// Sources: "defaults" y, si existe, la ruta del archivo del usuario.
	Sources []string
}

// LoadLayered aplica el archivo del usuario sobre los valores por defecto
// que trae sq. path vacío busca squadron.yaml como Find; si no hay ninguno,
// basta con los valores por defecto. Así una versión nueva de sq trae sus
// secciones nuevas sin que cada dev tenga que copiarlas a su archivo.
func LoadLayered(defaults []byte, path string) (*Loaded, error) {
	if path == "" {
		found, err := Find()
		if err != nil {
			c, err := Parse(defaults)
			if err != nil {
				return nil, fmt.Errorf("valores por defecto de sq: %w", err)
			}
			return &Loaded{Config: c, Sources: []string{"defaults"}}, nil
		}
		path = found
	}
	user, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	// Los campos desconocidos se buscan en el archivo del usuario y no en
	// la mezcla, para que el error apunte a la línea que escribió.
	if err := strictFields(user); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	merged, err := Merge(defaults, user)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	c, err := Parse(merged)
	if err != nil {
		return nil, fmt.Errorf("%s sobre los valores por defecto: %w", path, err)
	}
	return &Loaded{Config: c, Sources: []string{"defaults", path}}, nil
}

func strictFields(data []byte) error {
	var c Config
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(&c); err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	return nil
}

// Merge combina dos documentos YAML: los mapas se mezclan clave por clave y
// todo lo demás (listas, números, textos) lo reemplaza override.
func Merge(base, override []byte) ([]byte, error) {
	var b, o map[string]any
	if err := yaml.Unmarshal(base, &b); err != nil {
		return nil, fmt.Errorf("base: %w", err)
	}
	if err := yaml.Unmarshal(override, &o); err != nil {
		return nil, err
	}
	return yaml.Marshal(mergeMaps(b, o))
}

func mergeMaps(base, override map[string]any) map[string]any {
	out := make(map[string]any, len(base)+len(override))
	for k, v := range base {
		out[k] = v
	}
	for k, v := range override {
		bm, okB := out[k].(map[string]any)
		om, okO := v.(map[string]any)
		if okB && okO {
			out[k] = mergeMaps(bm, om)
			continue
		}
		out[k] = v
	}
	return out
}

// UserTemplate es el archivo inicial de un dev: solo lo personal. El resto
// viene de los valores por defecto de sq.
const UserTemplate = `# Tu configuración de SquadronAI. Escribe solo lo que quieras cambiar: lo
# demás viene de los valores por defecto de sq (squadron.example.yaml en el
# repo), y una versión nueva de sq trae sus cambios sin tocar este archivo.
version: 1

# Revisión de PRs: calibration pide tu aprobación antes de publicar cada
# revisión; publish la publica directo.
# review:
#   mode: calibration
#   issue_keys: [AI, TOK, SHA]

# Precios en dólares por millón de tokens, para que el tope de gasto sea real.
# pricing:
#   claude-opus-5-5: {input: 0, cached: 0, output: 0}
`
