// Package linear habla con Linear por su API GraphQL y la API key personal
// del dev: lee tareas y, al cerrar una, publica el resumen y la mueve de
// estado (finish.go). Quién autoriza lo que se escribe lo decide sq, no este
// paquete.
//
// La key nunca aparece en una salida ni en un error: se lee de una variable de
// entorno o de un archivo privado, y viaja solo en la cabecera de la petición.
package linear

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"slices"
	"strings"
	"time"
)

// Endpoint es la API GraphQL de Linear.
const Endpoint = "https://api.linear.app/graphql"

// ErrNoKey indica que no hay API key configurada.
var ErrNoKey = errors.New("no hay API key de Linear")

// KeyHelp explica cómo configurar la key sin pasársela a nadie.
const KeyHelp = "crea una API key personal en Linear (Settings → Security & access → Personal API keys) " +
	"y guárdala tú mismo en ~/.squadron/linear.key con permisos 600, o expórtala en LINEAR_API_KEY"

// LoadKey busca la API key: primero en la variable de entorno env y después
// en el archivo path, que debe ser privado. Devuelve la key y de dónde salió.
func LoadKey(env, path string) (key, source string, err error) {
	if env != "" {
		if v := strings.TrimSpace(os.Getenv(env)); v != "" {
			return v, "variable " + env, nil
		}
	}
	info, err := os.Stat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return "", "", fmt.Errorf("%w: %s", ErrNoKey, KeyHelp)
	}
	if err != nil {
		return "", "", err
	}
	if perm := info.Mode().Perm(); perm&0o077 != 0 {
		return "", "", fmt.Errorf("%s tiene permisos %04o: otros usuarios pueden leer tu key; córrelo con chmod 600", path, perm)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return "", "", err
	}
	if key = strings.TrimSpace(string(data)); key == "" {
		return "", "", fmt.Errorf("%w: %s está vacío", ErrNoKey, path)
	}
	return key, "archivo " + path, nil
}

// Client habla con la API de Linear.
type Client struct {
	Endpoint string
	Key      string
	HTTP     *http.Client
}

// New arma un cliente con la key y un tiempo máximo por petición.
func New(key string) *Client {
	return &Client{Endpoint: Endpoint, Key: key, HTTP: &http.Client{Timeout: 30 * time.Second}}
}

// Issue es una tarea de Linear, aplanada para los agentes.
type Issue struct {
	Identifier  string    `json:"identifier"`
	Title       string    `json:"title"`
	Description string    `json:"description,omitempty"`
	URL         string    `json:"url"`
	State       string    `json:"state"`
	StateType   string    `json:"stateType"`
	Team        string    `json:"team"`
	Priority    int       `json:"priority"`
	Estimate    *float64  `json:"estimate,omitempty"`
	Assignee    string    `json:"assignee,omitempty"`
	Project     string    `json:"project,omitempty"`
	Labels      []string  `json:"labels,omitempty"`
	BranchName  string    `json:"branchName,omitempty"`
	CreatedAt   time.Time `json:"createdAt"`
	UpdatedAt   time.Time `json:"updatedAt"`
	Comments    []Comment `json:"comments,omitempty"`
}

// Comment es un comentario de una tarea.
type Comment struct {
	Author    string    `json:"author"`
	Body      string    `json:"body"`
	CreatedAt time.Time `json:"createdAt"`
}

// Filter acota las tareas de Mine. Vacío = todas las asignadas.
type Filter struct {
	States   []string // nombres de estado, por ejemplo "In Progress"
	Teams    []string // claves de equipo, por ejemplo "AI"
	OpenOnly bool     // sin las terminadas ni las canceladas
}

// issueFields son los campos que se piden de cada tarea. La descripción y los
// comentarios solo van en Issue: en una lista harían la respuesta enorme.
const issueFields = `identifier title url priority estimate branchName createdAt updatedAt
  state { name type } team { key } assignee { name } project { name } labels { nodes { name } }`

type rawIssue struct {
	Identifier  string    `json:"identifier"`
	Title       string    `json:"title"`
	Description string    `json:"description"`
	URL         string    `json:"url"`
	Priority    int       `json:"priority"`
	Estimate    *float64  `json:"estimate"`
	BranchName  string    `json:"branchName"`
	CreatedAt   time.Time `json:"createdAt"`
	UpdatedAt   time.Time `json:"updatedAt"`
	State       struct{ Name, Type string }
	Team        struct{ Key string }
	Assignee    *struct{ Name string }
	Project     *struct{ Name string }
	Labels      struct{ Nodes []struct{ Name string } }
	Comments    *struct {
		Nodes []struct {
			Body      string    `json:"body"`
			CreatedAt time.Time `json:"createdAt"`
			User      *struct{ Name string }
		}
	}
}

func (r rawIssue) flatten() Issue {
	is := Issue{
		Identifier: r.Identifier, Title: r.Title, Description: r.Description, URL: r.URL,
		State: r.State.Name, StateType: r.State.Type, Team: r.Team.Key, Priority: r.Priority,
		Estimate: r.Estimate, BranchName: r.BranchName, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt,
	}
	if r.Assignee != nil {
		is.Assignee = r.Assignee.Name
	}
	if r.Project != nil {
		is.Project = r.Project.Name
	}
	for _, l := range r.Labels.Nodes {
		is.Labels = append(is.Labels, l.Name)
	}
	if r.Comments != nil {
		for _, c := range r.Comments.Nodes {
			author := "(integración)"
			if c.User != nil {
				author = c.User.Name
			}
			is.Comments = append(is.Comments, Comment{Author: author, Body: c.Body, CreatedAt: c.CreatedAt})
		}
	}
	return is
}

// Issue trae una tarea por su identificador (AI-611), con descripción y, si
// comments es true, sus comentarios en orden.
func (c *Client) Issue(ctx context.Context, identifier string, comments bool) (Issue, error) {
	extra := ""
	if comments {
		extra = " comments(first: 100, orderBy: createdAt) { nodes { body createdAt user { name } } }"
	}
	q := `query($id: String!) { issue(id: $id) { description ` + issueFields + extra + ` } }`
	var out struct{ Issue *rawIssue }
	if err := c.do(ctx, q, map[string]any{"id": identifier}, &out); err != nil {
		return Issue{}, err
	}
	if out.Issue == nil {
		return Issue{}, fmt.Errorf("la tarea %s no existe o tu key no la ve", identifier)
	}
	is := out.Issue.flatten()
	slices.SortStableFunc(is.Comments, func(a, b Comment) int { return a.CreatedAt.Compare(b.CreatedAt) })
	return is, nil
}

// Mine trae las tareas asignadas al dueño de la key, de la más reciente a la
// más vieja, recorriendo todas las páginas.
func (c *Client) Mine(ctx context.Context, f Filter) ([]Issue, error) {
	filter := map[string]any{}
	state := map[string]any{}
	if len(f.States) > 0 {
		state["name"] = map[string]any{"in": f.States}
	}
	if f.OpenOnly {
		state["type"] = map[string]any{"nin": []string{"completed", "canceled"}}
	}
	if len(state) > 0 {
		filter["state"] = state
	}
	if len(f.Teams) > 0 {
		filter["team"] = map[string]any{"key": map[string]any{"in": f.Teams}}
	}
	q := `query($filter: IssueFilter, $after: String) { viewer { assignedIssues(filter: $filter, first: 100, after: $after, orderBy: updatedAt) {
  nodes { ` + issueFields + ` } pageInfo { hasNextPage endCursor } } } }`
	var all []Issue
	var after *string
	for page := 0; page < 20; page++ { // 2000 tareas asignadas es más que suficiente
		var out struct {
			Viewer struct {
				AssignedIssues struct {
					Nodes    []rawIssue
					PageInfo struct {
						HasNextPage bool
						EndCursor   string
					}
				}
			}
		}
		if err := c.do(ctx, q, map[string]any{"filter": filter, "after": after}, &out); err != nil {
			return nil, err
		}
		ai := out.Viewer.AssignedIssues
		for _, r := range ai.Nodes {
			all = append(all, r.flatten())
		}
		if !ai.PageInfo.HasNextPage {
			break
		}
		after = &ai.PageInfo.EndCursor
	}
	slices.SortStableFunc(all, func(a, b Issue) int { return b.UpdatedAt.Compare(a.UpdatedAt) })
	return all, nil
}

// do manda una consulta GraphQL y decodifica data en out.
func (c *Client) do(ctx context.Context, query string, vars map[string]any, out any) error {
	body, err := json.Marshal(map[string]any{"query": query, "variables": vars})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.Endpoint, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", c.Key) // las keys personales van sin "Bearer"
	req.Header.Set("User-Agent", "squadron-ai")
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return fmt.Errorf("no se pudo contactar a Linear: %w", redact(err, c.Key))
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	if err != nil {
		return err
	}
	var env struct {
		Data   json.RawMessage
		Errors []struct {
			Message    string
			Extensions struct{ Code string }
		}
	}
	jsonErr := json.Unmarshal(data, &env)
	switch {
	case resp.StatusCode == http.StatusUnauthorized:
		return errors.New("Linear rechazó la API key (401): revisa que siga vigente")
	case resp.StatusCode == http.StatusTooManyRequests || (len(env.Errors) > 0 && env.Errors[0].Extensions.Code == "RATELIMITED"):
		return errors.New("Linear limitó las peticiones: espera unos minutos")
	case len(env.Errors) > 0:
		msgs := make([]string, len(env.Errors))
		for i, e := range env.Errors {
			msgs[i] = e.Message
		}
		return fmt.Errorf("Linear respondió con errores: %s", strings.Join(msgs, "; "))
	case resp.StatusCode != http.StatusOK:
		return fmt.Errorf("Linear respondió %d", resp.StatusCode)
	case jsonErr != nil:
		return fmt.Errorf("respuesta de Linear inválida: %w", jsonErr)
	}
	return json.Unmarshal(env.Data, out)
}

// redact quita la key de un error de red, por si alguna capa la incluyera.
func redact(err error, key string) error {
	if key == "" || !strings.Contains(err.Error(), key) {
		return err
	}
	return errors.New(strings.ReplaceAll(err.Error(), key, "<key>"))
}
