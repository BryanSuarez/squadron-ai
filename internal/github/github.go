// Package github lee y escribe PRs a través del CLI gh, que ya tiene la
// sesión del humano. sq no guarda tokens: usa los de gh.
//
// Todo pasa por un Runner para poder probarlo sin red.
package github

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// Runner ejecuta gh con los argumentos dados y devuelve su salida estándar.
// env se agrega al entorno del proceso (por ejemplo GH_TOKEN=…).
type Runner func(ctx context.Context, stdin []byte, env []string, args ...string) ([]byte, error)

// Timeout es lo máximo que sq espera a una llamada de gh. Sin tope, un gh
// colgado (red caída a medias, un prompt de credenciales) deja colgada la
// corrida programada y a todos los que esperan la base.
var Timeout = 2 * time.Minute

// CLI es el Runner real: ejecuta el binario gh.
func CLI(ctx context.Context, stdin []byte, env []string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, Timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "gh", args...)
	// gh nunca debe quedarse esperando una respuesta en el teclado.
	cmd.Env = append(os.Environ(), append([]string{"GH_PROMPT_DISABLED=1", "GH_NO_UPDATE_NOTIFIER=1"}, env...)...)
	cmd.WaitDelay = 5 * time.Second
	if stdin != nil {
		cmd.Stdin = bytes.NewReader(stdin)
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return nil, fmt.Errorf("gh %s: sin respuesta en %s", strings.Join(args[:min(len(args), 3)], " "), Timeout)
		}
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		return nil, fmt.Errorf("gh %s: %s", strings.Join(args[:min(len(args), 3)], " "), msg)
	}
	return out, nil
}

// Client habla con GitHub. writeEnv se usa en todo lo que escribe: publicar
// revisiones, aprobar y mergear. Con el token de una cuenta de servicio, todo
// eso sale a nombre de ella; vacío, sale con la cuenta de gh del humano. Las
// lecturas siempre van con la cuenta del humano.
type Client struct {
	run      Runner
	writeEnv []string
	ignored  []string // checks de CI que no cuentan
}

func New(run Runner, writeEnv []string) *Client { return &Client{run: run, writeEnv: writeEnv} }

// Ignoring devuelve el mismo cliente sin contar los checks con esos nombres.
func (c *Client) Ignoring(checks []string) *Client {
	out := *c
	out.ignored = checks
	return &out
}

// Summary es un PR tal como lo devuelve la búsqueda.
type Summary struct {
	Repo   string `json:"repo"`
	Number int    `json:"number"`
	Title  string `json:"title"`
}

func (s Summary) Ref() string { return Ref(s.Repo, s.Number) }

// Ref es la referencia de un PR en sq: owner/repo#N.
func Ref(repo string, number int) string { return fmt.Sprintf("%s#%d", repo, number) }

var refRe = regexp.MustCompile(`^([\w.-]+/[\w.-]+)#(\d+)$`)

// ParseRef separa owner/repo#N.
func ParseRef(ref string) (repo string, number int, err error) {
	m := refRe.FindStringSubmatch(ref)
	if m == nil {
		return "", 0, fmt.Errorf("referencia de PR %q: se espera owner/repo#N", ref)
	}
	n, _ := strconv.Atoi(m[2])
	return m[1], n, nil
}

// PR es lo que sq necesita de un pull request para decidir.
type PR struct {
	Repo           string `json:"repo"`
	Number         int    `json:"number"`
	Title          string `json:"title"`
	URL            string `json:"url"`
	Author         string `json:"author"`
	Body           string `json:"body,omitempty"`
	State          string `json:"state"` // OPEN | MERGED | CLOSED
	Draft          bool   `json:"draft"`
	HeadRef        string `json:"headRef"`
	HeadSHA        string `json:"headSha"`
	BaseRef        string `json:"baseRef"`
	Additions      int    `json:"additions"`
	Deletions      int    `json:"deletions"`
	ChangedFiles   int    `json:"changedFiles"`
	Mergeable      string `json:"mergeable"` // MERGEABLE | CONFLICTING | UNKNOWN
	ReviewDecision string `json:"reviewDecision,omitempty"`
	MergedBy       string `json:"mergedBy,omitempty"`
	Checks         Checks `json:"checks"`
	// Files incluye las rutas de origen de los renombres: mover un archivo
	// fuera de una ruta sensible también toca esa ruta.
	Files []string `json:"files"`
	// FileLines: líneas cambiadas de cada archivo del PR (sin las rutas de
	// origen de los renombres). Sirve para repartir un PR grande en partes.
	FileLines map[string]int `json:"fileLines,omitempty"`
	// FilesComplete es false si GitHub no devolvió la lista entera (tope de
	// 3000 archivos o menos archivos de los que dice changedFiles).
	FilesComplete bool      `json:"filesComplete"`
	CreatedAt     time.Time `json:"createdAt"`
	UpdatedAt     time.Time `json:"updatedAt"`
}

func (p PR) Ref() string { return Ref(p.Repo, p.Number) }

// Lines son las líneas cambiadas: lo que mide el tamaño de un PR.
func (p PR) Lines() int { return p.Additions + p.Deletions }

// Checks resume los checks de CI del último commit. Los omitidos y neutros
// no cuentan: un check que no corrió no verificó nada.
type Checks struct {
	Total   int      `json:"total"`
	Passed  int      `json:"passed"`
	Failed  []string `json:"failed,omitempty"`
	Pending []string `json:"pending,omitempty"`
}

// State es none (sin CI), red, pending o green.
func (c Checks) State() string {
	switch {
	case c.Total == 0:
		return "none"
	case len(c.Failed) > 0:
		return "red"
	case len(c.Pending) > 0:
		return "pending"
	default:
		return "green"
	}
}

const searchFields = "number,repository,title"

// ReviewRequested devuelve los PRs abiertos que piden revisión directamente
// al usuario de gh. user-review-requested deja fuera los pedidos a un equipo
// del que es miembro: si no, cada tech lead de ese equipo revisaría el mismo
// PR. Es el mismo criterio del webhook (requested_reviewer.login).
func (c *Client) ReviewRequested(ctx context.Context) ([]Summary, error) {
	out, err := c.run(ctx, nil, nil, "search", "prs", "user-review-requested:@me", "--state=open",
		"--json", searchFields, "--limit", "100")
	if err != nil {
		return nil, err
	}
	var raw []struct {
		Number     int    `json:"number"`
		Title      string `json:"title"`
		Repository struct {
			NameWithOwner string `json:"nameWithOwner"`
		} `json:"repository"`
	}
	if err := json.Unmarshal(out, &raw); err != nil {
		return nil, fmt.Errorf("leer la búsqueda de gh: %w", err)
	}
	prs := make([]Summary, len(raw))
	for i, r := range raw {
		prs[i] = Summary{Repo: r.Repository.NameWithOwner, Number: r.Number, Title: r.Title}
	}
	return prs, nil
}

const viewFields = "number,title,url,author,body,state,isDraft,headRefName,headRefOid,baseRefName," +
	"additions,deletions,changedFiles,mergeable,reviewDecision,mergedBy,statusCheckRollup,createdAt,updatedAt"

// PullRequest lee un PR completo, con la lista entera de archivos (gh pr
// view la corta en 100 y la política necesita verlos todos).
func (c *Client) PullRequest(ctx context.Context, repo string, number int) (PR, error) {
	out, err := c.run(ctx, nil, nil, "pr", "view", strconv.Itoa(number), "-R", repo, "--json", viewFields)
	if err != nil {
		return PR{}, err
	}
	pr, err := parseView(out)
	if err != nil {
		return PR{}, fmt.Errorf("leer %s: %w", Ref(repo, number), err)
	}
	pr.Repo = repo
	pr.Checks = pr.Checks.without(c.ignored)
	files, err := c.run(ctx, nil, nil, "api", "--paginate",
		fmt.Sprintf("repos/%s/pulls/%d/files", repo, number), "--jq", filesJQ)
	if err != nil {
		return PR{}, err
	}
	pr.Files, pr.FileLines, pr.FilesComplete = parseFiles(string(files), pr.ChangedFiles)
	return pr, nil
}

// HumanReview es una revisión ya publicada en un PR.
type HumanReview struct {
	Login string    `json:"login"`
	State string    `json:"state"` // APPROVED | CHANGES_REQUESTED | COMMENTED | DISMISSED
	SHA   string    `json:"sha"`
	At    time.Time `json:"at"`
	Body  string    `json:"body"` // solo el comienzo: alcanza para saber quién la escribió
}

const reviewsJQ = `.[] | {login: .user.login, state: .state, sha: .commit_id, at: .submitted_at, body: ((.body // "") | .[0:120])}`

// Reviews devuelve las revisiones publicadas en un PR, en orden.
func (c *Client) Reviews(ctx context.Context, repo string, number int) ([]HumanReview, error) {
	out, err := c.run(ctx, nil, nil, "api", "--paginate",
		fmt.Sprintf("repos/%s/pulls/%d/reviews", repo, number), "--jq", reviewsJQ)
	if err != nil {
		return nil, err
	}
	var reviews []HumanReview
	for line := range strings.SplitSeq(strings.TrimSpace(string(out)), "\n") {
		if line == "" {
			continue
		}
		var r HumanReview
		if err := json.Unmarshal([]byte(line), &r); err != nil {
			return nil, fmt.Errorf("leer las revisiones de %s: %w", Ref(repo, number), err)
		}
		reviews = append(reviews, r)
	}
	return reviews, nil
}

// filesJQ emite una línea por ruta: "f<TAB>líneas cambiadas<TAB>ruta" y, si
// es un renombre, "p<TAB>ruta de origen". Las rutas pueden tener espacios.
const filesJQ = `.[] | "f\t" + ((.additions + .deletions) | tostring) + "\t" + .filename, (if .previous_filename then "p\t" + .previous_filename else empty end)`

// maxListedFiles es el tope de archivos que devuelve la API de GitHub.
const maxListedFiles = 3000

func parseFiles(out string, changed int) ([]string, map[string]int, bool) {
	files := []string{}
	lines := map[string]int{}
	listed := 0
	for line := range strings.SplitSeq(strings.TrimRight(out, "\n"), "\n") {
		kind, path, ok := strings.Cut(line, "\t")
		if !ok || path == "" {
			continue
		}
		if kind == "f" {
			listed++
			// "f<TAB>líneas<TAB>ruta"; sin el número, la ruta sola.
			if n, rest, ok := strings.Cut(path, "\t"); ok {
				if count, err := strconv.Atoi(n); err == nil && rest != "" {
					path = rest
					lines[path] = count
				}
			}
			if _, ok := lines[path]; !ok {
				lines[path] = 0
			}
		}
		if !slices.Contains(files, path) {
			files = append(files, path)
		}
	}
	return files, lines, listed >= changed && listed < maxListedFiles
}

func parseView(data []byte) (PR, error) {
	var raw struct {
		Number         int       `json:"number"`
		Title          string    `json:"title"`
		URL            string    `json:"url"`
		Body           string    `json:"body"`
		State          string    `json:"state"`
		IsDraft        bool      `json:"isDraft"`
		HeadRefName    string    `json:"headRefName"`
		HeadRefOid     string    `json:"headRefOid"`
		BaseRefName    string    `json:"baseRefName"`
		Additions      int       `json:"additions"`
		Deletions      int       `json:"deletions"`
		ChangedFiles   int       `json:"changedFiles"`
		Mergeable      string    `json:"mergeable"`
		ReviewDecision string    `json:"reviewDecision"`
		CreatedAt      time.Time `json:"createdAt"`
		UpdatedAt      time.Time `json:"updatedAt"`
		Author         struct {
			Login string `json:"login"`
		} `json:"author"`
		MergedBy *struct {
			Login string `json:"login"`
		} `json:"mergedBy"`
		Checks []rollupItem `json:"statusCheckRollup"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return PR{}, err
	}
	pr := PR{
		Number: raw.Number, Title: raw.Title, URL: raw.URL, Author: raw.Author.Login, Body: raw.Body,
		State: raw.State, Draft: raw.IsDraft, HeadRef: raw.HeadRefName, HeadSHA: raw.HeadRefOid,
		BaseRef: raw.BaseRefName, Additions: raw.Additions, Deletions: raw.Deletions,
		ChangedFiles: raw.ChangedFiles, Mergeable: raw.Mergeable, ReviewDecision: raw.ReviewDecision,
		Checks: summarize(raw.Checks), CreatedAt: raw.CreatedAt, UpdatedAt: raw.UpdatedAt,
	}
	if raw.MergedBy != nil {
		pr.MergedBy = raw.MergedBy.Login
	}
	return pr, nil
}

// rollupItem es un CheckRun (name, status, conclusion) o un StatusContext
// (context, state) de statusCheckRollup.
type rollupItem struct {
	Name       string `json:"name"`
	Context    string `json:"context"`
	Status     string `json:"status"`
	Conclusion string `json:"conclusion"`
	State      string `json:"state"`
}

var (
	ignored = []string{"SKIPPED", "NEUTRAL"}
	passed  = []string{"SUCCESS"}
)

func summarize(items []rollupItem) Checks {
	var c Checks
	for _, it := range items {
		name := it.Name
		if name == "" {
			name = it.Context
		}
		// StatusContext: solo trae state.
		result := it.State
		if it.Status != "" { // CheckRun
			if it.Status != "COMPLETED" {
				c.Total++
				c.Pending = append(c.Pending, name)
				continue
			}
			result = it.Conclusion
		}
		switch {
		case slices.Contains(ignored, result):
			continue
		case slices.Contains(passed, result):
			c.Total++
			c.Passed++
		case result == "PENDING" || result == "EXPECTED" || result == "":
			c.Total++
			c.Pending = append(c.Pending, name)
		default: // FAILURE, ERROR, CANCELLED, TIMED_OUT, ACTION_REQUIRED…
			c.Total++
			c.Failed = append(c.Failed, name)
		}
	}
	return c
}

// without quita los checks con esos nombres que fallaron o siguen corriendo.
// Uno que pasó no se quita: no hay nada que perdonarle.
func (c Checks) without(names []string) Checks {
	ignored := func(name string) bool {
		return slices.ContainsFunc(names, func(n string) bool { return strings.EqualFold(n, name) })
	}
	before := len(c.Failed) + len(c.Pending)
	c.Failed = slices.DeleteFunc(slices.Clone(c.Failed), ignored)
	c.Pending = slices.DeleteFunc(slices.Clone(c.Pending), ignored)
	c.Total -= before - len(c.Failed) - len(c.Pending)
	return c
}

// Comment es un comentario sobre una línea del diff.
type Comment struct {
	Path string `json:"path"`
	Line int    `json:"line"`
	Side string `json:"side"`
	Body string `json:"body"`
}

// Review es una revisión de GitHub. Event: REQUEST_CHANGES, COMMENT o APPROVE.
type Review struct {
	CommitID string    `json:"commit_id"`
	Body     string    `json:"body"`
	Event    string    `json:"event"`
	Comments []Comment `json:"comments,omitempty"`
}

// ErrInlineRejected indica que GitHub no aceptó los comentarios por línea
// (por ejemplo, una línea que no está en el diff) y la revisión se publicó
// con todos los hallazgos en el cuerpo.
var ErrInlineRejected = errors.New("GitHub rechazó los comentarios por línea")

// PostReview publica una revisión. Si GitHub rechaza los comentarios por
// línea, la publica sin ellos con fallback como cuerpo y devuelve
// ErrInlineRejected junto con el resultado.
// MaxBody es el largo máximo que GitHub acepta en el cuerpo de una revisión o
// de un comentario (65 536 caracteres), con margen.
const MaxBody = 60000

// ClampBody recorta un texto que GitHub rechazaría por largo, y lo dice. Sin
// esto, una revisión con muchos hallazgos falla con 422 y no se publica nada.
func ClampBody(s string) string {
	if utf8.RuneCountInString(s) <= MaxBody {
		return s
	}
	const note = "\n\n… _Texto recortado: superaba el largo que GitHub acepta. Los hallazgos completos están en `sq pr show`._\n"
	r := []rune(s)
	cut := string(r[:MaxBody-utf8.RuneCountInString(note)])
	// Se corta en un fin de línea para no dejar un hallazgo a medias.
	if i := strings.LastIndex(cut, "\n"); i > len(cut)/2 {
		cut = cut[:i]
	}
	return cut + note
}

func (c *Client) PostReview(ctx context.Context, repo string, number int, r Review, fallback string) error {
	path := fmt.Sprintf("repos/%s/pulls/%d/reviews", repo, number)
	r.Body, fallback = ClampBody(r.Body), ClampBody(fallback)
	for i := range r.Comments {
		r.Comments[i].Body = ClampBody(r.Comments[i].Body)
	}
	body, err := json.Marshal(r)
	if err != nil {
		return err
	}
	_, err = c.run(ctx, body, c.writeEnv, "api", "--method", "POST", path, "--input", "-")
	// Solo un rechazo explícito (422) prueba que la revisión no se creó. Ante
	// otro error (red, 5xx) reintentar podría publicarla dos veces.
	if err == nil || len(r.Comments) == 0 || !strings.Contains(err.Error(), "HTTP 422") {
		return err
	}
	r.Comments, r.Body = nil, fallback
	if body, err = json.Marshal(r); err != nil {
		return err
	}
	if _, err := c.run(ctx, body, c.writeEnv, "api", "--method", "POST", path, "--input", "-"); err != nil {
		return err
	}
	return ErrInlineRejected
}

// Approve aprueba el commit revisado con la misma cuenta que publica las
// revisiones: nunca con la del humano si hay cuenta de servicio. La aprobación
// queda atada a headSHA: si el autor empuja otro commit, GitHub la muestra
// sobre el anterior.
func (c *Client) Approve(ctx context.Context, repo string, number int, headSHA, body string) error {
	payload, err := json.Marshal(Review{CommitID: headSHA, Body: ClampBody(body), Event: "APPROVE"})
	if err != nil {
		return err
	}
	_, err = c.run(ctx, payload, c.writeEnv, "api", "--method", "POST",
		fmt.Sprintf("repos/%s/pulls/%d/reviews", repo, number), "--input", "-")
	return err
}

// Merge hace squash and merge solo si la rama sigue en el commit revisado,
// con la misma cuenta que aprueba.
func (c *Client) Merge(ctx context.Context, repo string, number int, headSHA, subject string) error {
	_, err := c.run(ctx, nil, c.writeEnv, "pr", "merge", strconv.Itoa(number), "-R", repo, "--squash",
		"--match-head-commit", headSHA, "--subject", subject, "--body", "")
	return err
}
