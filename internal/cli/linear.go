package cli

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"

	"github.com/BryanSuarez/squadron-ai/internal/config"
	"github.com/BryanSuarez/squadron-ai/internal/linear"
	"github.com/BryanSuarez/squadron-ai/internal/store"
)

// linearEndpoint es la API de Linear; las pruebas la apuntan a un servidor
// falso.
var linearEndpoint = linear.Endpoint

// linearKeyPath es el archivo de la API key cuando no está en el entorno.
func linearKeyPath() (string, error) {
	home, err := config.Home()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, "linear.key"), nil
}

func linearClient(c *config.Config) (*linear.Client, error) {
	path, err := linearKeyPath()
	if err != nil {
		return nil, err
	}
	key, _, err := linear.LoadKey(c.Linear.APIKeyEnv, path)
	if err != nil {
		return nil, err
	}
	cl := linear.New(key)
	cl.Endpoint = linearEndpoint
	return cl, nil
}

func (a app) linearIssue(ctx context.Context, args []string) error {
	fs := flags("linear issue")
	cfgPath := fs.String("config", "", "ruta de squadron.yaml")
	id := fs.String("id", "", "identificador de la tarea, por ejemplo AI-611")
	comments := fs.Bool("comments", false, "incluir los comentarios")
	if err := parse(fs, args); err != nil {
		return err
	}
	if err := required(fs, "id"); err != nil {
		return err
	}
	c, err := loadConfig(*cfgPath)
	if err != nil {
		return err
	}
	cl, err := linearClient(c)
	if err != nil {
		return err
	}
	is, err := cl.Issue(ctx, *id, *comments)
	if err != nil {
		return err
	}
	return a.print(is)
}

func (a app) linearMine(ctx context.Context, args []string) error {
	fs := flags("linear mine")
	cfgPath := fs.String("config", "", "ruta de squadron.yaml")
	states := fs.String("state", "", "estados separados por coma; vacío = todas las abiertas")
	teams := fs.String("team", "", "claves de equipo separadas por coma; vacío = las de linear.teams")
	if err := parse(fs, args); err != nil {
		return err
	}
	c, err := loadConfig(*cfgPath)
	if err != nil {
		return err
	}
	cl, err := linearClient(c)
	if err != nil {
		return err
	}
	f := linear.Filter{States: splitList(*states), Teams: splitList(*teams), OpenOnly: *states == ""}
	if len(f.Teams) == 0 {
		f.Teams = c.Linear.Teams
	}
	issues, err := cl.Mine(ctx, f)
	if err != nil {
		return err
	}
	if issues == nil {
		issues = []linear.Issue{}
	}
	return a.print(issues)
}

// linearSweep compara tus tareas de Linear con las que sq ya conoce. Es
// determinista y barato: un programador de tareas lo corre seguido y solo
// despierta a la squad cuando newCount > 0.
func (a app) linearSweep(ctx context.Context, args []string) error {
	fs := flags("linear sweep")
	cfgPath := fs.String("config", "", "ruta de squadron.yaml")
	dbPath := fs.String("db", "", "ruta de la base")
	states := fs.String("state", "", "estados separados por coma; vacío = linear.sweep_states")
	teams := fs.String("team", "", "claves de equipo separadas por coma; vacío = linear.teams")
	if err := parse(fs, args); err != nil {
		return err
	}
	c, err := loadConfig(*cfgPath)
	if err != nil {
		return err
	}
	f := linear.Filter{States: splitList(*states), Teams: splitList(*teams)}
	if len(f.States) == 0 {
		f.States = c.Linear.SweepStates
	}
	if len(f.Teams) == 0 {
		f.Teams = c.Linear.Teams
	}
	if len(f.States) == 0 {
		return fmt.Errorf("%w: linear sweep: indica -state o define linear.sweep_states", errUsage)
	}
	cl, err := linearClient(c)
	if err != nil {
		return err
	}
	issues, err := cl.Mine(ctx, f)
	if err != nil {
		return err
	}
	s, err := openStore(ctx, *dbPath)
	if err != nil {
		return err
	}
	defer s.Close()
	type known struct {
		Identifier string `json:"identifier"`
		TaskID     int64  `json:"taskId"`
		TaskState  string `json:"taskState"`
	}
	fresh, seen := []linear.Issue{}, []known{}
	for _, is := range issues {
		t, err := s.TaskByRef(ctx, is.Identifier)
		switch {
		case errors.Is(err, store.ErrNotFound):
			fresh = append(fresh, is)
		case err != nil:
			return err
		default:
			seen = append(seen, known{is.Identifier, t.ID, string(t.State)})
		}
	}
	return a.print(map[string]any{"states": f.States, "teams": f.Teams, "newCount": len(fresh), "new": fresh, "known": seen})
}

// linearCheck dice si sq linear tiene una key utilizable, sin llamar a la API
// ni mostrarla.
func linearCheck(cfgPath string) Check {
	c := Check{Name: "linear"}
	cfg, err := loadConfig(cfgPath)
	if err != nil {
		c.Status, c.Detail = checkWarn, "sin configuración válida no se puede revisar"
		return c
	}
	path, err := linearKeyPath()
	if err != nil {
		c.Status, c.Detail = checkWarn, err.Error()
		return c
	}
	_, source, err := linear.LoadKey(cfg.Linear.APIKeyEnv, path)
	switch {
	case errors.Is(err, linear.ErrNoKey):
		c.Status, c.Detail = checkWarn, "sin API key: sq linear no funcionará (la squad puede seguir con el MCP de Linear)"
		c.Fix = linear.KeyHelp
	case err != nil:
		c.Status, c.Detail, c.Fix = checkError, err.Error(), "chmod 600 "+path
	default:
		c.Status, c.Detail = checkOK, "API key en "+source
	}
	return c
}
