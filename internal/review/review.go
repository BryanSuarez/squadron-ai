// Package review decide qué hacer con cada PR del equipo: revisarlo,
// esperar al autor o al CI, publicar los cambios pedidos, mergearlo o
// consultar al humano.
//
// Todo es determinista: los veredictos los da un agente (un modelo por
// proveedor), pero las reglas para actuar sobre ellos las aplica sq.
package review

import (
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/BryanSuarez/squadron-ai/internal/config"
	"github.com/BryanSuarez/squadron-ai/internal/github"
	"github.com/BryanSuarez/squadron-ai/internal/policy"
	"github.com/BryanSuarez/squadron-ai/internal/result"
)

// Verdict es la revisión de un agente sobre un commit del PR.
type Verdict struct {
	Round    int    `json:"round"`
	HeadSHA  string `json:"headSha"`
	Provider string `json:"provider"`
	// Family es el driver de T3 del revisor (claudeAgent, codex…). Vacío en
	// veredictos de antes de que sq la guardara: valen por su proveedor.
	Family    string           `json:"family,omitempty"`
	Model     string           `json:"model"`
	Verdict   string           `json:"verdict"` // approve | request_changes
	Summary   string           `json:"summary"`
	Findings  []result.Finding `json:"findings,omitempty"`
	CreatedAt time.Time        `json:"createdAt"`
	// Part y Parts: en un PR revisado por partes, qué parte cubre el
	// veredicto y en cuántas se repartió. Cero = el PR entero.
	Part  int `json:"part,omitempty"`
	Parts int `json:"parts,omitempty"`
}

func (v Verdict) Reviewer() string { return v.Provider + "/" + v.Model }

// Label es el revisor y, si revisó una parte, cuál.
func (v Verdict) Label() string {
	if v.Parts == 0 {
		return v.Reviewer()
	}
	return fmt.Sprintf("%s · parte %d/%d", v.Reviewer(), v.Part, v.Parts)
}

// Side es de qué lado de la revisión cruzada está el veredicto: su familia de
// proveedor. La cuenta personal y el hub de un mismo proveedor son un solo
// lado, así que no bastan para la revisión cruzada.
func (v Verdict) Side() string {
	if v.Family != "" {
		return v.Family
	}
	return v.Provider
}

// Decisiones de una ronda.
const (
	Pending        = "pending"         // falta la revisión cruzada
	Approve        = "approve"         // los dos proveedores aprueban
	RequestChanges = "request_changes" // los dos piden cambios
	Disagree       = "disagree"        // uno aprueba y el otro pide cambios
)

// Round es una ronda de revisión: todos los veredictos sobre un mismo commit.
// Cuando el autor sube cambios empieza una ronda nueva.
type Round struct {
	Number        int       `json:"number"`
	HeadSHA       string    `json:"headSha"`
	Verdicts      []Verdict `json:"verdicts"`
	Decision      string    `json:"decision"`
	LastVerdictAt time.Time `json:"lastVerdictAt,omitzero"`
	// Parts: en cuántas partes se revisa el PR (0 = entero). Missing: qué
	// partes siguen sin su revisión cruzada.
	Parts   int      `json:"parts,omitempty"`
	Missing []string `json:"missing,omitempty"`
}

// Providers devuelve los proveedores que ya revisaron en la ronda.
func (r Round) Providers() []string {
	var out []string
	for _, v := range r.Verdicts {
		if !slices.Contains(out, v.Provider) {
			out = append(out, v.Provider)
		}
	}
	return out
}

// RoundFor arma la ronda del commit headSHA. Si ya hay veredictos sobre ese
// commit es esa ronda; si el autor subió cambios, es la siguiente. De cada
// familia de proveedor vale su último veredicto. Si la ronda se revisó por
// partes, lo deduce de sus veredictos.
func RoundFor(all []Verdict, headSHA string) Round { return RoundPlanned(all, headSHA, -1) }

// RoundPlanned es RoundFor cuando se sabe en cuántas partes se revisa el
// commit (0 = entero; negativo = deducirlo de los veredictos). Solo cuentan
// los veredictos de ese reparto: uno sobre el PR entero no cubre un PR que se
// decidió revisar por partes.
func RoundPlanned(all []Verdict, headSHA string, parts int) Round {
	last, lastSHA := 0, ""
	for _, v := range all {
		if v.Round >= last {
			last, lastSHA = v.Round, v.HeadSHA
		}
	}
	r := Round{Number: last, HeadSHA: headSHA, Decision: Pending, Parts: max(parts, 0)}
	if last == 0 || lastSHA != headSHA {
		r.Number = last + 1
		_, _, r.Missing = byParts(nil, r.Parts)
		return r
	}
	// Un veredicto de antes de la versión 5 no tiene familia: su lado es su
	// instancia, y codexHub junto a codex parecerían dos lados. Si la ronda
	// ya tiene veredictos con familia, los viejos no cuentan.
	withFamily := slices.ContainsFunc(all, func(v Verdict) bool {
		return v.Round == r.Number && v.HeadSHA == headSHA && v.Family != ""
	})
	var inRound []Verdict
	for _, v := range all {
		if v.Round == r.Number && v.HeadSHA == headSHA && (v.Family != "" || !withFamily) {
			inRound = append(inRound, v)
		}
	}
	if parts < 0 {
		r.Parts = 0
		if len(inRound) > 0 {
			r.Parts = inRound[len(inRound)-1].Parts
		}
	}
	r.Verdicts, r.Decision, r.Missing = byParts(inRound, r.Parts)
	for _, v := range r.Verdicts {
		if v.CreatedAt.After(r.LastVerdictAt) {
			r.LastVerdictAt = v.CreatedAt
		}
	}
	return r
}

// decide exige dos familias de proveedor distintas: quien escribe no se
// revisa solo, y un solo modelo no basta para mergear.
func decide(vs []Verdict) string {
	if len(vs) < 2 {
		return Pending
	}
	approvals := 0
	for _, v := range vs {
		if v.Verdict == Approve {
			approvals++
		}
	}
	switch approvals {
	case len(vs):
		return Approve
	case 0:
		return RequestChanges
	default:
		return Disagree
	}
}

// Próximo paso de un PR.
const (
	NextReview     = "review"      // delegar la revisión cruzada
	NextWaitCI     = "wait_ci"     // los checks siguen corriendo
	NextWaitAuthor = "wait_author" // le toca al autor
	NextPost       = "post"        // publicar los cambios pedidos
	NextMerge      = "merge"       // listo para squash and merge
	NextAskHuman   = "ask_human"   // decide el humano
	NextClosed     = "closed"      // ya no está abierto en GitHub
)

// Input es todo lo que hace falta para decidir sobre un PR.
type Input struct {
	PR     github.PR
	Linked string // tarea de Linear enlazada
	Round  Round
	// Spoke: la squad ya le habló al autor sobre este commit (cambios
	// pedidos o un comentario aprobado). Hasta que suba otro, le toca a él.
	Spoke   bool
	CostUSD float64 // gasto acumulado de la tarea
	// Tokens nuevos acumulados y ampliaciones de presupuesto aprobadas.
	Tokens       int64
	BudgetGrants int
	Policy       policy.Policy
	Review       config.Review
	// MergeGate: el nivel de autonomía de review exige que el humano apruebe
	// cada merge.
	MergeGate bool
}

// Assessment dice qué sigue con un PR y por qué.
type Assessment struct {
	Next string   `json:"next"`
	Why  []string `json:"why,omitempty"`
	// Gate es la compuerta que sq propone cuando next = ask_human. Vacía si
	// el humano tiene más de un camino (pedir cambios o mergear).
	Gate        string   `json:"gate,omitempty"`
	Risk        string   `json:"risk"` // low | high
	RiskReasons []string `json:"riskReasons,omitempty"`
}

// Risk evalúa la política de merge sobre el PR. Alto = el humano decide el
// merge aunque los dos revisores aprueben.
func Risk(in Input) []string {
	d := in.Policy.Evaluate(policy.Change{
		Action:       policy.ActionMerge,
		Files:        in.PR.Files,
		ChangedLines: in.PR.Lines(),
		LinkedIssue:  in.Linked,
		CostUSD:      in.CostUSD,
		Tokens:       in.Tokens,
		BudgetGrants: in.BudgetGrants,
		ReviewRound:  in.Round.Number,
		Disagreement: in.Round.Decision == Disagree,
	})
	reasons := d.Reasons
	if in.PR.Checks.State() == "none" && !in.Review.AllowNoChecks {
		reasons = append(reasons, "el repo no tiene checks de CI que verifiquen el PR")
	}
	if !in.PR.FilesComplete {
		reasons = append(reasons, "GitHub no devolvió la lista completa de archivos: la política no los vio todos")
	}
	return reasons
}

// Preconditions es lo que impide escribir en un PR, sea para pedir cambios o
// para mergear: cerrado, borrador, conflictos o CI que no está en verde.
func Preconditions(pr github.PR) []string {
	var out []string
	if pr.State != "OPEN" {
		out = append(out, "el PR no está abierto")
	}
	if pr.Draft {
		out = append(out, "es un borrador")
	}
	if pr.Mergeable == "CONFLICTING" {
		out = append(out, "tiene conflictos con "+pr.BaseRef)
	}
	switch pr.Checks.State() {
	case "red":
		out = append(out, "checks en rojo: "+strings.Join(pr.Checks.Failed, ", "))
	case "pending":
		out = append(out, "checks en curso: "+strings.Join(pr.Checks.Pending, ", "))
	}
	return out
}

// Assess decide el próximo paso de un PR.
func Assess(in Input) Assessment {
	risk := Risk(in)
	a := Assessment{Risk: "low", RiskReasons: risk}
	if len(risk) > 0 {
		a.Risk = "high"
	}
	next := func(n string, why ...string) Assessment {
		a.Next, a.Why = n, why
		return a
	}
	pr, r := in.PR, in.Round
	checks := pr.Checks
	switch {
	case pr.State != "OPEN":
		return next(NextClosed, "el PR está "+strings.ToLower(pr.State)+" en GitHub")
	case pr.Draft:
		return next(NextWaitAuthor, "es un borrador")
	case pr.Mergeable == "CONFLICTING":
		return next(NextWaitAuthor, "tiene conflictos con "+pr.BaseRef)
	case checks.State() == "red":
		return next(NextWaitAuthor, "checks en rojo: "+strings.Join(checks.Failed, ", "))
	case checks.State() == "pending":
		return next(NextWaitCI, "checks en curso: "+strings.Join(checks.Pending, ", "))
	case in.Spoke:
		return next(NextWaitAuthor, fmt.Sprintf("ya se le respondió sobre el commit %s; faltan commits nuevos", short(pr.HeadSHA)))
	case len(r.Verdicts) == 0 && r.Parts == 0 && in.Policy.MaxChangedLines > 0 && pr.Lines() > in.Policy.MaxChangedLines:
		// Revisar 20 000 líneas de una sola vez cuesta mucho y rinde poco:
		// primero el humano decide si se pide dividirlo o se revisa por
		// partes (sq pr parts), que cuesta dos revisiones por parte.
		return next(NextAskHuman, fmt.Sprintf("cambia %d líneas (tope %d): pide que lo divida (sq pr post -message) o revísalo por partes (sq pr parts)", pr.Lines(), in.Policy.MaxChangedLines))
	case r.Decision == Pending && r.Parts > 0:
		return next(NextReview, fmt.Sprintf("se revisa en %d partes; faltan: %s", r.Parts, strings.Join(r.Missing, ", ")))
	case r.Decision == Pending:
		why := "falta la revisión cruzada: dos proveedores distintos"
		if ps := r.Providers(); len(ps) > 0 {
			why = "falta el segundo revisor; ya revisó " + strings.Join(ps, ", ")
		}
		return next(NextReview, why)
	case r.Decision == RequestChanges && r.Parts > 0:
		return next(NextPost, "los revisores piden cambios en al menos una parte")
	case r.Decision == RequestChanges:
		return next(NextPost, "los dos revisores piden cambios")
	case r.Decision == Disagree:
		return next(NextAskHuman, "los revisores no coinciden: decide si se piden cambios o se mergea")
	}
	// Los dos aprueban.
	if pr.Mergeable != "MERGEABLE" {
		return next(NextWaitCI, fmt.Sprintf("GitHub aún calcula si se puede mergear (%s)", pr.Mergeable))
	}
	var human []string
	human = append(human, risk...)
	if in.MergeGate {
		human = append(human, "el nivel de autonomía de review exige tu aprobación para mergear")
	}
	if len(human) > 0 {
		a.Gate = "merge"
		return next(NextAskHuman, human...)
	}
	return next(NextMerge, "los dos revisores aprueban y no hay motivos para escalar")
}

// MergeCheck separa lo que impide mergear (blockers, ni el humano lo salta)
// de lo que exige la aprobación del humano (human).
func MergeCheck(in Input) (blockers, human []string) {
	pr, r := in.PR, in.Round
	blockers = Preconditions(pr)
	if pr.Mergeable != "MERGEABLE" && pr.Mergeable != "CONFLICTING" {
		blockers = append(blockers, fmt.Sprintf("GitHub no lo da por mergeable (%s)", pr.Mergeable))
	}
	switch r.Decision {
	case Pending:
		why := fmt.Sprintf("falta la revisión cruzada del commit %s", short(pr.HeadSHA))
		if len(r.Missing) > 0 {
			why += ": " + strings.Join(r.Missing, ", ")
		}
		blockers = append(blockers, why)
	case RequestChanges:
		blockers = append(blockers, "los revisores piden cambios")
	}
	human = Risk(in)
	if in.MergeGate {
		human = append(human, "el nivel de autonomía de review exige tu aprobación para mergear")
	}
	return blockers, human
}

func short(sha string) string { return sha[:min(len(sha), 7)] }

var severityLabel = map[string]string{
	"blocker": "🛑 Bloqueante",
	"major":   "⚠️ Importante",
	"minor":   "💡 Menor",
	"nit":     "✏️ Detalle",
}

var severityRank = map[string]int{"blocker": 0, "major": 1, "minor": 2, "nit": 3}

const header = "🤖 **Revisión automatizada (SquadronAI)**"

// FromSquad dice si el cuerpo de una revisión publicada en GitHub lo escribió
// la squad. Sale con la cuenta del humano, así que solo el encabezado la
// distingue de una revisión que escribió él.
func FromSquad(body string) bool {
	return strings.Contains(body, "Revisión automatizada (SquadronAI)")
}

type spot struct {
	file     string
	line     int
	findings []result.Finding
}

func (s spot) rank() int {
	best := 9
	for _, f := range s.findings {
		best = min(best, severityRank[f.Severity])
	}
	return best
}

func (s spot) text() string {
	var b strings.Builder
	for i, f := range s.findings {
		if i > 0 {
			b.WriteString("\n\n")
		}
		fmt.Fprintf(&b, "**%s** · %s", severityLabel[f.Severity], f.Message)
	}
	return b.String()
}

// Compose arma la revisión para GitHub con los hallazgos de los dos
// revisores, agrupados por línea y ordenados por gravedad. fallback es el
// mismo contenido sin comentarios por línea, por si GitHub los rechaza.
func Compose(r Round, headSHA string, limit int) (rev github.Review, fallback string) {
	spots := map[string]*spot{}
	var general []result.Finding
	event := "COMMENT"
	for _, v := range r.Verdicts {
		if v.Verdict == RequestChanges {
			event = "REQUEST_CHANGES"
		}
		for _, f := range v.Findings {
			if f.File == "" || f.Line <= 0 {
				general = append(general, f)
				continue
			}
			key := fmt.Sprintf("%s:%d", f.File, f.Line)
			if spots[key] == nil {
				spots[key] = &spot{file: f.File, line: f.Line}
			}
			if !slices.ContainsFunc(spots[key].findings, func(g result.Finding) bool {
				return strings.EqualFold(strings.TrimSpace(g.Message), strings.TrimSpace(f.Message))
			}) {
				spots[key].findings = append(spots[key].findings, f)
			}
		}
	}
	ordered := slices.Collect(maps.Values(spots))
	slices.SortFunc(ordered, func(a, b *spot) int {
		if d := a.rank() - b.rank(); d != 0 {
			return d
		}
		if d := strings.Compare(a.file, b.file); d != 0 {
			return d
		}
		return a.line - b.line
	})
	slices.SortStableFunc(general, func(a, b result.Finding) int { return severityRank[a.Severity] - severityRank[b.Severity] })

	inline, overflow := ordered, []*spot(nil)
	if len(ordered) > limit {
		inline, overflow = ordered[:limit], ordered[limit:]
	}

	var b strings.Builder
	fmt.Fprintf(&b, "%s · ronda %d\n\n", header, r.Number)
	for _, v := range r.Verdicts {
		verb := "aprueba"
		if v.Verdict == RequestChanges {
			verb = "pide cambios"
		}
		fmt.Fprintf(&b, "- **%s** %s: %s\n", v.Label(), verb, v.Summary)
	}
	if len(general) > 0 {
		b.WriteString("\n**Hallazgos generales**\n")
		for _, f := range general {
			fmt.Fprintf(&b, "- %s · %s\n", severityLabel[f.Severity], f.Message)
		}
	}
	listSpots := func(title string, ss []*spot) {
		if len(ss) == 0 {
			return
		}
		fmt.Fprintf(&b, "\n**%s**\n", title)
		for _, s := range ss {
			for _, f := range s.findings {
				fmt.Fprintf(&b, "- %s · `%s:%d` %s\n", severityLabel[f.Severity], s.file, s.line, f.Message)
			}
		}
	}
	listSpots("Más comentarios", overflow)
	legend := "\n🛑 y ⚠️ se corrigen antes del merge; 💡 y ✏️ son sugerencias.\n"
	body := b.String()
	listSpots("Comentarios por línea", inline)
	fallback = b.String() + legend

	rev = github.Review{CommitID: headSHA, Body: body + legend, Event: event}
	for _, s := range inline {
		rev.Comments = append(rev.Comments, github.Comment{Path: s.file, Line: s.line, Side: "RIGHT", Body: s.text()})
	}
	return rev, fallback
}

// ApproveBody es el texto de la aprobación en GitHub.
func ApproveBody(r Round) string {
	var reviewers, suggestions []string
	for _, v := range r.Verdicts {
		if !slices.Contains(reviewers, v.Reviewer()) {
			reviewers = append(reviewers, v.Reviewer())
		}
		for _, f := range v.Findings {
			where := ""
			if f.File != "" {
				where = fmt.Sprintf("`%s:%d` ", f.File, f.Line)
			}
			suggestions = append(suggestions, fmt.Sprintf("- %s · %s%s", severityLabel[f.Severity], where, f.Message))
		}
	}
	var b strings.Builder
	scope := ""
	if r.Parts > 0 {
		scope = fmt.Sprintf(" en %d partes, cada una con dos revisores", r.Parts)
	}
	fmt.Fprintf(&b, "%s: cumple la tarea y pasa los checks. Revisado%s por %s.\n", header, scope, strings.Join(reviewers, " y "))
	if len(suggestions) > 0 {
		b.WriteString("\nSugerencias para un próximo PR:\n" + strings.Join(suggestions, "\n") + "\n")
	}
	return b.String()
}

// Briefing es lo que ve el humano cuando una compuerta le pide decidir. Es
// determinista: el mismo commit con los mismos veredictos da el mismo texto,
// así sq puede exigir que se ejecute exactamente lo que se aprobó.
func Briefing(in Input, why []string, ask string) string {
	pr := in.PR
	var b strings.Builder
	fmt.Fprintf(&b, "**%s** · %s · de @%s · commit %s\n", pr.Ref(), pr.Title, pr.Author, short(pr.HeadSHA))
	linked := in.Linked
	if linked == "" {
		linked = "sin tarea de Linear enlazada"
	}
	fmt.Fprintf(&b, "- Tarea: %s\n", linked)
	fmt.Fprintf(&b, "- Tamaño: +%d −%d en %d archivos\n", pr.Additions, pr.Deletions, pr.ChangedFiles)
	fmt.Fprintf(&b, "- CI: %s\n", pr.Checks.State())
	if len(in.Round.Verdicts) > 0 {
		fmt.Fprintf(&b, "- Revisión cruzada, ronda %d:\n", in.Round.Number)
		for _, v := range in.Round.Verdicts {
			fmt.Fprintf(&b, "  - %s: %s — %s\n", v.Label(), v.Verdict, v.Summary)
		}
	}
	if len(why) > 0 {
		b.WriteString("\n**Por qué te consulto**\n")
		for _, w := range why {
			fmt.Fprintf(&b, "- %s\n", w)
		}
	}
	fmt.Fprintf(&b, "\n%s\n%s\n", ask, pr.URL)
	return b.String()
}

var (
	linearURL  = regexp.MustCompile(`https?://linear\.app/[^/\s]+/issue/([A-Za-z][A-Za-z0-9]*-\d+)(?:[/?#\s)]|$)`)
	anyKey     = regexp.MustCompile(`\b([A-Z][A-Z0-9]{1,9})-(\d+)\b`)
	notAnIssue = []string{"UTF", "ISO", "RFC", "HTTP", "TLS", "SSL", "CVE", "GPT"}
	// Nombres técnicos con forma de tarea. Valen aunque el prefijo sea el de
	// un equipo: una squad con prefijo SHA sigue escribiendo "SHA-256".
	notARef = []string{"SHA-1", "SHA-224", "SHA-256", "SHA-384", "SHA-512", "MD-5",
		"UTF-8", "UTF-16", "UTF-32", "ISO-8601", "ISO-8859", "AES-128", "AES-256", "RSA-2048", "RSA-4096",
		"HTTP-2", "HTTP-3", "TLS-1", "GPT-4", "GPT-5", "GPT-6", "P-256", "P-384", "X-509", "ES-256", "RS-256", "HS-256"}
)

// FindIssue busca la tarea de Linear en los textos, en orden (título, rama,
// descripción). Un enlace a linear.app manda sobre todo lo demás. Con keys,
// solo acepta esos prefijos y en cualquier capitalización (las ramas suelen
// ir en minúsculas); sin keys, acepta cualquier ABC-123 en mayúsculas.
func FindIssue(keys []string, texts ...string) string {
	for _, t := range texts {
		if m := linearURL.FindStringSubmatch(t); m != nil {
			return strings.ToUpper(m[1])
		}
	}
	if len(keys) > 0 {
		re := regexp.MustCompile(`(?i)(?:^|[^a-z0-9])(` + strings.Join(keys, "|") + `)-(\d+)(?:[^a-z0-9]|$)`)
		for _, t := range texts {
			for _, m := range re.FindAllStringSubmatch(t, -1) {
				if ref := strings.ToUpper(m[1]) + "-" + m[2]; !slices.Contains(notARef, ref) {
					return ref
				}
			}
		}
		return ""
	}
	for _, t := range texts {
		for _, m := range anyKey.FindAllStringSubmatch(t, -1) {
			if ref := m[1] + "-" + m[2]; !slices.Contains(notAnIssue, m[1]) && !slices.Contains(notARef, ref) {
				return ref
			}
		}
	}
	return ""
}
