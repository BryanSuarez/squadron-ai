// Package brief arma el encargo que el tech lead le pasa a un agente: quién
// es, cómo trabaja, la tarea, el contexto y el contrato de su respuesta.
//
// El agente delegado no ve la conversación del tech lead; el encargo es todo
// lo que sabe. Por eso se arma siempre igual y con todo lo necesario.
package brief

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/BryanSuarez/squadron-ai/internal/config"
	"github.com/BryanSuarez/squadron-ai/internal/store"
)

type Input struct {
	RoleName string
	Role     config.Role
	Task     *store.Task // opcional
	Context  string      // lo que el tech lead sabe y el agente necesita
}

// Library lee instrucciones de rol y contratos. Overrides, si existe, tiene
// prioridad: permite ajustar un rol sin recompilar.
type Library struct {
	Files     fs.FS  // roles/, contracts/
	Overrides string // ~/.squadron/roles
}

// RolePrompt devuelve las instrucciones del rol.
func (l Library) RolePrompt(role string) (string, error) {
	if l.Overrides != "" {
		data, err := os.ReadFile(filepath.Join(l.Overrides, role+".md"))
		if err == nil {
			return string(data), nil
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return "", err
		}
	}
	data, err := fs.ReadFile(l.Files, "roles/"+role+".md")
	if errors.Is(err, fs.ErrNotExist) {
		return "", fmt.Errorf("el rol %q no tiene instrucciones (roles/%s.md)", role, role)
	}
	return string(data), err
}

// Compose arma el encargo completo.
func (l Library) Compose(in Input) (string, error) {
	prompt, err := l.RolePrompt(in.RoleName)
	if err != nil {
		return "", err
	}
	common, err := fs.ReadFile(l.Files, "contracts/common.md")
	if err != nil {
		return "", err
	}
	contract, err := fs.ReadFile(l.Files, "contracts/"+in.Role.Kind+".md")
	if err != nil {
		return "", fmt.Errorf("contrato de %q: %w", in.Role.Kind, err)
	}

	var b strings.Builder
	fmt.Fprintf(&b, "# Rol: %s · SquadronAI\n\n%s\n\n", in.RoleName, in.Role.Description)
	b.WriteString(strings.TrimSpace(prompt))
	b.WriteString("\n\n## Tarea\n\n")
	if t := in.Task; t != nil {
		fmt.Fprintf(&b, "- Referencia: %s\n- Título: %s\n", t.Ref, t.Title)
		if t.Repo != "" {
			fmt.Fprintf(&b, "- Repositorio: %s\n", t.Repo)
		}
		b.WriteString("\n")
	}
	if ctx := strings.TrimSpace(in.Context); ctx != "" {
		b.WriteString(ctx)
	} else if in.Task == nil {
		return "", errors.New("el encargo no tiene tarea ni contexto: el agente no sabría qué hacer")
	}
	b.WriteString("\n\n")
	b.WriteString(strings.TrimSpace(string(common)))
	b.WriteString("\n\n")
	b.WriteString(strings.TrimSpace(string(contract)))
	b.WriteString("\n")
	return b.String(), nil
}

// Isolation decide si el agente trabaja en su propio worktree: los que
// escriben código sí, para no pisarse entre ellos.
func Isolation(kind string) string {
	if kind == "implementation" || kind == "test" {
		return "worktree"
	}
	return "shared"
}
