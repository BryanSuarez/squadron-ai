package config

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"reflect"
	"regexp"
	"slices"
	"strings"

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
		if err != nil && !errors.Is(err, ErrNoConfig) {
			return nil, err
		}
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
	// yaml convierte 1.5 en 1 sin avisar: la versión tiene que ser un entero.
	var v struct {
		Version yaml.Node `yaml:"version"`
	}
	if err := yaml.Unmarshal(data, &v); err != nil {
		return err
	}
	if v.Version.Kind != 0 && v.Version.Tag != "!!int" {
		return fmt.Errorf("version %q: se espera un entero", v.Version.Value)
	}
	return nil
}

// Merge combina dos documentos YAML: los mapas se mezclan clave por clave y
// todo lo demás (listas, números, textos) lo reemplaza override. Trabaja
// sobre los nodos para que cada valor conserve cómo se escribió ("007" sigue
// siendo texto). Una clave vacía (nula) que borraría una sección por defecto
// es un error: así un "policy:" suelto no apaga las protecciones.
func Merge(base, override []byte) ([]byte, error) {
	var b, o yaml.Node
	if err := yaml.Unmarshal(base, &b); err != nil {
		return nil, fmt.Errorf("base: %w", err)
	}
	if err := yaml.Unmarshal(override, &o); err != nil {
		return nil, err
	}
	if len(o.Content) == 0 { // archivo vacío o solo comentarios
		return base, nil
	}
	if len(b.Content) == 0 || b.Content[0].Kind != yaml.MappingNode || o.Content[0].Kind != yaml.MappingNode {
		return nil, errors.New("se espera un mapa de claves en la raíz")
	}
	if err := mergeNodes(b.Content[0], o.Content[0], ""); err != nil {
		return nil, err
	}
	return yaml.Marshal(&b)
}

func mergeNodes(base, override *yaml.Node, prefix string) error {
	for i := 0; i+1 < len(override.Content); i += 2 {
		key, val := override.Content[i], override.Content[i+1]
		name := prefix + key.Value
		if key.Tag == "!!merge" {
			return fmt.Errorf("%s: no se admiten claves de mezcla (<<) sobre los valores por defecto: escribe cada clave", strings.TrimSuffix(prefix, ".")+"<<")
		}
		j := mapIndex(base, key.Value)
		switch {
		case j < 0:
			base.Content = append(base.Content, key, val)
		case val.Tag == "!!null" && base.Content[j+1].Tag != "!!null":
			return fmt.Errorf("%s está vacío y borraría los valores por defecto: escribe el valor explícito o borra la clave", name)
		case base.Content[j+1].Kind == yaml.MappingNode && val.Kind == yaml.MappingNode:
			if err := mergeNodes(base.Content[j+1], val, name+"."); err != nil {
				return err
			}
		default:
			base.Content[j+1] = val
		}
	}
	return nil
}

// Redundant devuelve las claves del archivo del usuario que repiten el valor
// por defecto. Repetirlas no cambia nada hoy, pero congela ese valor: cuando
// una versión nueva de sq cambia una lista (perfiles, rutas sensibles,
// roles de un tipo de tarea), al dev no le llega. Una sección que se repite
// entera se nombra una vez (roles), no clave por clave. version no cuenta:
// el archivo la necesita.
func Redundant(defaults, user []byte) ([]string, error) {
	var b, u yaml.Node
	if err := yaml.Unmarshal(defaults, &b); err != nil {
		return nil, fmt.Errorf("valores por defecto: %w", err)
	}
	if err := yaml.Unmarshal(user, &u); err != nil {
		return nil, err
	}
	if len(u.Content) == 0 || len(b.Content) == 0 ||
		b.Content[0].Kind != yaml.MappingNode || u.Content[0].Kind != yaml.MappingNode {
		return nil, nil
	}
	var out []string
	redundantNodes(b.Content[0], u.Content[0], "", &out)
	return out, nil
}

// redundantNodes junta en out las claves de user que repiten las de base y
// dice si todas lo hacen.
func redundantNodes(base, user *yaml.Node, prefix string, out *[]string) bool {
	all := true
	for i := 0; i+1 < len(user.Content); i += 2 {
		key, val := user.Content[i], user.Content[i+1]
		name := prefix + key.Value
		j := mapIndex(base, key.Value)
		if name == "version" {
			continue
		}
		if j < 0 {
			all = false
			continue
		}
		def := base.Content[j+1]
		if def.Kind == yaml.MappingNode && val.Kind == yaml.MappingNode && len(val.Content) > 0 {
			var inner []string
			if redundantNodes(def, val, name+".", &inner) {
				*out = append(*out, name)
			} else {
				*out = append(*out, inner...)
				all = false
			}
			continue
		}
		if sameValue(def, val) {
			*out = append(*out, name)
		} else {
			all = false
		}
	}
	return all
}

func sameValue(a, b *yaml.Node) bool {
	var x, y any
	if a.Decode(&x) != nil || b.Decode(&y) != nil {
		return false
	}
	return reflect.DeepEqual(x, y)
}

func mapIndex(m *yaml.Node, key string) int {
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			return i
		}
	}
	return -1
}

// UserTemplate es el archivo inicial de un dev: solo lo personal. El resto
// viene de los valores por defecto de sq.
const UserTemplate = `# Tu configuración de SquadronAI. Escribe solo lo que quieras cambiar: lo
# demás viene de los valores por defecto de sq (squadron.example.yaml en el
# repo), y una versión nueva de sq trae sus cambios sin tocar este archivo.
version: 1

# Revisión de PRs: viene apagada. Solo el tech lead de la squad la enciende
# (enabled: true), porque es a quien el equipo le pide revisión. calibration
# pide tu aprobación antes de publicar cada revisión; publish la publica directo.
# review:
#   enabled: true
#   orgs: [tu-org]
#   mode: calibration
#   issue_keys: [AI, TOK]

# Linear directo (sq linear): tu API key va en ~/.squadron/linear.key con
# permisos 600, nunca en este archivo.
# linear:
#   sweep_states: [In Progress]
#   teams: [AI]

# Precios en dólares por millón de tokens, para que también cuente el tope en
# dólares; el tope en tokens funciona sin precios.
# pricing:
#   claude-opus-5-5: {input: 0, cached: 0, output: 0}
`

var teamKeyRe = regexp.MustCompile(`^[A-Z][A-Z0-9]{0,9}$`)

// UserFile arma el archivo inicial de un dev de una squad: con sus claves de
// equipo de Linear, que sirven para encontrar la tarea de cada PR
// (review.issue_keys) y para barrer sus tickets (linear.teams). techLead
// enciende la revisión de PRs, que viene apagada: solo la corre el tech lead
// de la squad, y solo en las organizaciones de GitHub que indique (orgs). Sin
// equipos y sin techLead es UserTemplate.
func UserFile(defaults []byte, teams []string, techLead bool, orgs []string, reviewer string) (string, error) {
	if reviewer != "" && !OwnerRe.MatchString(reviewer) {
		return "", fmt.Errorf("%q no es un usuario de GitHub", reviewer)
	}
	if techLead && len(orgs) == 0 {
		return "", errors.New("el tech lead indica las organizaciones de GitHub de su equipo (-orgs): sin ellas, cualquier PR que le pida revisión entraría a la cola")
	}
	if !techLead && len(orgs) > 0 {
		return "", errors.New("-orgs limita la revisión de PRs, que solo enciende el tech lead (-tech-lead)")
	}
	for _, o := range orgs {
		if !OwnerRe.MatchString(o) {
			return "", fmt.Errorf("%q no es una organización ni un usuario de GitHub", o)
		}
	}
	for _, t := range teams {
		if !teamKeyRe.MatchString(t) {
			return "", fmt.Errorf("%q no es una clave de equipo de Linear: van en mayúsculas, como AI o TOK", t)
		}
	}
	list := "[" + strings.Join(teams, ", ") + "]"
	keys := "  issue_keys: " + list + "\n"
	build := func(withKeys bool) string {
		out := UserTemplate
		review := ""
		if techLead {
			review += "  # Eres el tech lead: tu instalación revisa los PRs en los que te piden revisión,\n  # solo en estas organizaciones.\n  enabled: true\n  orgs: [" + strings.Join(orgs, ", ") + "]\n"
		}
		if reviewer != "" {
			review += "  # A quién le pides revisión al abrir un PR.\n  tech_lead: " + reviewer + "\n"
		}
		if len(teams) > 0 {
			out += "\n# Tu squad: las claves de equipo de Linear.\n"
			if withKeys {
				review += keys
			}
		} else if review != "" {
			out += "\n"
		}
		if review != "" {
			out += "review:\n" + review
		}
		if len(teams) > 0 {
			out += "linear:\n  teams: " + list + "\n"
		}
		return out
	}
	out := build(true)
	if len(teams) == 0 {
		return out, nil
	}
	// Lo que coincide con los valores por defecto no se escribe: congelaría
	// esos valores en el archivo del dev.
	repeated, err := Redundant(defaults, []byte(out))
	if err != nil {
		return "", err
	}
	if slices.Contains(repeated, "review") || slices.Contains(repeated, "review.issue_keys") {
		out = build(false)
	}
	return out, nil
}
