package review

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/BryanSuarez/squadron-ai/internal/config"
	"github.com/BryanSuarez/squadron-ai/internal/github"
	"github.com/BryanSuarez/squadron-ai/internal/policy"
	"github.com/BryanSuarez/squadron-ai/internal/result"
)

var t0 = time.Date(2026, 12, 4, 9, 0, 0, 0, time.UTC)

func verdict(round int, sha, provider, v string, minutes int, findings ...result.Finding) Verdict {
	return Verdict{Round: round, HeadSHA: sha, Provider: provider, Model: "m", Verdict: v,
		Summary: provider + " opina", Findings: findings, CreatedAt: t0.Add(time.Duration(minutes) * time.Minute)}
}

func TestRoundFor(t *testing.T) {
	all := []Verdict{
		verdict(1, "aaa", "codex", RequestChanges, 1),
		verdict(1, "aaa", "claudeAgent", RequestChanges, 2),
	}
	cases := []struct {
		name      string
		verdicts  []Verdict
		sha       string
		number    int
		decision  string
		providers []string
	}{
		{"sin veredictos", nil, "aaa", 1, Pending, nil},
		{"un proveedor no basta", all[:1], "aaa", 1, Pending, []string{"codex"}},
		{"los dos piden cambios", all, "aaa", 1, RequestChanges, []string{"claudeAgent", "codex"}},
		{"commits nuevos abren otra ronda", all, "bbb", 2, Pending, nil},
		{"el último veredicto de cada proveedor manda", append(slices.Clone(all),
			verdict(1, "aaa", "codex", Approve, 3)), "aaa", 1, Disagree, []string{"claudeAgent", "codex"}},
		{"dos veces el mismo proveedor no es revisión cruzada", []Verdict{
			verdict(1, "aaa", "codex", Approve, 1), verdict(1, "aaa", "codex", Approve, 2)}, "aaa", 1, Pending, []string{"codex"}},
		{"el hub y la cuenta personal de un proveedor son un solo lado", []Verdict{
			family(verdict(1, "aaa", "codex", Approve, 1), "codex"),
			family(verdict(1, "aaa", "codexHub", Approve, 2), "codex")}, "aaa", 1, Pending, []string{"codexHub"}},
		{"dos familias distintas sí son revisión cruzada", []Verdict{
			family(verdict(1, "aaa", "codexHub", Approve, 1), "codex"),
			family(verdict(1, "aaa", "claudeHub", Approve, 2), "claudeAgent")}, "aaa", 1, Approve, []string{"claudeHub", "codexHub"}},
		{"un veredicto viejo sin familia vale por su proveedor", []Verdict{
			verdict(1, "aaa", "codex", Approve, 1), verdict(1, "aaa", "claudeAgent", Approve, 2)},
			"aaa", 1, Approve, []string{"claudeAgent", "codex"}},
		{"con veredictos nuevos, los viejos sin familia no cuentan", []Verdict{
			verdict(1, "aaa", "codexHub", Approve, 1),
			family(verdict(1, "aaa", "codex", Approve, 2), "codex")}, "aaa", 1, Pending, []string{"codex"}},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			r := RoundFor(tt.verdicts, tt.sha)
			if r.Number != tt.number || r.Decision != tt.decision || !slices.Equal(r.Providers(), tt.providers) {
				t.Fatalf("round = %d %s %v, want %d %s %v", r.Number, r.Decision, r.Providers(), tt.number, tt.decision, tt.providers)
			}
		})
	}
	if got := RoundFor(all, "aaa").LastVerdictAt; !got.Equal(t0.Add(2 * time.Minute)) {
		t.Fatalf("LastVerdictAt = %v", got)
	}
}

func basePR() github.PR {
	return github.PR{
		Repo: "acme/app", Number: 7, Title: "feat: ranking", Author: "dev1", State: "OPEN",
		HeadSHA: "aaa", BaseRef: "main", Additions: 100, Deletions: 20, ChangedFiles: 3,
		Mergeable: "MERGEABLE", Files: []string{"src/a.ts"}, FilesComplete: true,
		Checks: github.Checks{Total: 2, Passed: 2},
	}
}

func input(mut func(*Input)) Input {
	in := Input{
		PR: basePR(), Linked: "AI-1",
		Policy: policy.Policy{MaxChangedLines: 800, SensitivePaths: []string{"**/migrations/**"}, MaxReviewRounds: 3},
	}
	in.Round = RoundFor(nil, "aaa")
	if mut != nil {
		mut(&in)
	}
	return in
}

func approved(in *Input) {
	in.Round = RoundFor([]Verdict{verdict(1, "aaa", "codex", Approve, 1), verdict(1, "aaa", "claudeAgent", Approve, 2)}, "aaa")
}

func TestAssess(t *testing.T) {
	cases := []struct {
		name string
		mut  func(*Input)
		next string
		why  string
		risk string
	}{
		{"recién llegado: revisión cruzada", nil, NextReview, "dos proveedores", "low"},
		{"borrador", func(in *Input) { in.PR.Draft = true }, NextWaitAuthor, "borrador", "low"},
		{"conflictos", func(in *Input) { in.PR.Mergeable = "CONFLICTING" }, NextWaitAuthor, "conflictos con main", "low"},
		{"checks en rojo", func(in *Input) { in.PR.Checks = github.Checks{Total: 1, Failed: []string{"test"}} }, NextWaitAuthor, "test", "low"},
		{"checks en curso", func(in *Input) { in.PR.Checks = github.Checks{Total: 1, Pending: []string{"build"}} }, NextWaitCI, "build", "low"},
		{"gigante: el humano decide antes de gastar", func(in *Input) { in.PR.Additions = 20363 }, NextAskHuman, "lo divida", "high"},
		{"falta el segundo revisor", func(in *Input) {
			in.Round = RoundFor([]Verdict{verdict(1, "aaa", "codex", Approve, 1)}, "aaa")
		}, NextReview, "ya revisó codex", "low"},
		{"piden cambios: publicar", func(in *Input) {
			in.Round = RoundFor([]Verdict{verdict(1, "aaa", "codex", RequestChanges, 1), verdict(1, "aaa", "claudeAgent", RequestChanges, 2)}, "aaa")
		}, NextPost, "piden cambios", "low"},
		{"ya publicado: le toca al autor", func(in *Input) {
			in.Round = RoundFor([]Verdict{verdict(1, "aaa", "codex", RequestChanges, 1), verdict(1, "aaa", "claudeAgent", RequestChanges, 2)}, "aaa")
			in.Spoke = true
		}, NextWaitAuthor, "commit aaa", "low"},
		{"comentario sin veredictos también espera al autor", func(in *Input) { in.Spoke = true }, NextWaitAuthor, "commit aaa", "low"},
		{"aprobado pero GitHub aún calcula", func(in *Input) { approved(in); in.PR.Mergeable = "UNKNOWN" }, NextWaitCI, "UNKNOWN", "low"},
		{"lista de archivos incompleta", func(in *Input) { approved(in); in.PR.FilesComplete = false }, NextAskHuman, "lista completa", "high"},
		{"desacuerdo", func(in *Input) {
			in.Round = RoundFor([]Verdict{verdict(1, "aaa", "codex", RequestChanges, 1), verdict(1, "aaa", "claudeAgent", Approve, 2)}, "aaa")
		}, NextAskHuman, "no coinciden", "high"},
		{"aprobado y sin riesgo: merge", approved, NextMerge, "aprueban", "low"},
		{"aprobado pero el nivel exige al humano", func(in *Input) { approved(in); in.MergeGate = true }, NextAskHuman, "nivel de autonomía", "low"},
		{"aprobado pero sin tarea", func(in *Input) { approved(in); in.Linked = "" }, NextAskHuman, "Linear", "high"},
		{"aprobado pero toca migraciones", func(in *Input) { approved(in); in.PR.Files = []string{"db/migrations/9.sql"} }, NextAskHuman, "rutas sensibles", "high"},
		{"aprobado en un repo sin CI", func(in *Input) { approved(in); in.PR.Checks = github.Checks{} }, NextAskHuman, "checks de CI", "high"},
		{"repo sin CI permitido", func(in *Input) {
			approved(in)
			in.PR.Checks = github.Checks{}
			in.Review = config.Review{AllowNoChecks: true}
		}, NextMerge, "aprueban", "low"},
		{"cerrado en GitHub", func(in *Input) { in.PR.State = "MERGED" }, NextClosed, "merged", "low"},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			a := Assess(input(tt.mut))
			if a.Next != tt.next || a.Risk != tt.risk || !strings.Contains(strings.Join(a.Why, " | "), tt.why) {
				t.Fatalf("assessment = %+v, want next %s risk %s why ~%q", a, tt.next, tt.risk, tt.why)
			}
		})
	}
	if a := Assess(input(func(in *Input) { approved(in); in.MergeGate = true })); a.Gate != "merge" {
		t.Fatalf("gate = %q, want merge", a.Gate)
	}
}

func TestMergeCheck(t *testing.T) {
	cases := []struct {
		name           string
		mut            func(*Input)
		blocker, human string // vacío = ninguno
	}{
		{"listo", approved, "", ""},
		{"sin revisión cruzada", nil, "revisión cruzada", ""},
		{"commits nuevos después de aprobar", func(in *Input) {
			approved(in)
			in.PR.HeadSHA = "bbb"
			in.Round = RoundFor(in.Round.Verdicts, "bbb")
		}, "revisión cruzada", ""},
		{"checks en rojo", func(in *Input) { approved(in); in.PR.Checks = github.Checks{Total: 1, Failed: []string{"test"}} }, "rojo", ""},
		{"mergeabilidad desconocida", func(in *Input) { approved(in); in.PR.Mergeable = "UNKNOWN" }, "UNKNOWN", ""},
		{"piden cambios", func(in *Input) {
			in.Round = RoundFor([]Verdict{verdict(1, "aaa", "codex", RequestChanges, 1), verdict(1, "aaa", "claudeAgent", RequestChanges, 2)}, "aaa")
		}, "piden cambios", ""},
		{"desacuerdo lo decide el humano", func(in *Input) {
			in.Round = RoundFor([]Verdict{verdict(1, "aaa", "codex", RequestChanges, 1), verdict(1, "aaa", "claudeAgent", Approve, 2)}, "aaa")
		}, "", "no se ponen de acuerdo"},
		{"nivel 0", func(in *Input) { approved(in); in.MergeGate = true }, "", "autonomía"},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			blockers, human := MergeCheck(input(tt.mut))
			check := func(kind string, got []string, want string) {
				joined := strings.Join(got, " | ")
				if (want == "") != (len(got) == 0) || !strings.Contains(joined, want) {
					t.Fatalf("%s = %v, want ~%q", kind, got, want)
				}
			}
			check("blockers", blockers, tt.blocker)
			check("human", human, tt.human)
		})
	}
}

func TestCompose(t *testing.T) {
	r := RoundFor([]Verdict{
		verdict(1, "aaa", "codex", RequestChanges, 1,
			result.Finding{Severity: "nit", File: "src/a.ts", Line: 3, Message: "Nombre poco claro."},
			result.Finding{Severity: "blocker", File: "src/b.ts", Line: 10, Message: "Falta validar el tope."},
			result.Finding{Severity: "major", Message: "No hay pruebas del caso vacío."}),
		verdict(1, "aaa", "claudeAgent", Approve, 2,
			result.Finding{Severity: "minor", File: "src/b.ts", Line: 10, Message: "falta validar el tope. "}, // repetido
			result.Finding{Severity: "minor", File: "src/c.ts", Line: 1, Message: "Import sin usar."}),
	}, "aaa")

	rev, fallback := Compose(r, "aaa", 2)
	if rev.Event != "REQUEST_CHANGES" || rev.CommitID != "aaa" {
		t.Fatalf("event %q commit %q", rev.Event, rev.CommitID)
	}
	// Ordenados por gravedad, sin repetir el mismo mensaje en la misma línea,
	// y con el tope de 2 comentarios por línea.
	if len(rev.Comments) != 2 || rev.Comments[0].Path != "src/b.ts" || strings.Count(rev.Comments[0].Body, "tope") != 1 {
		t.Fatalf("comments = %+v", rev.Comments)
	}
	for _, want := range []string{"Revisión automatizada (SquadronAI)", "ronda 1", "codex/m** pide cambios", "No hay pruebas del caso vacío", "Más comentarios", "src/a.ts:3"} {
		if !strings.Contains(rev.Body, want) {
			t.Errorf("el cuerpo no tiene %q:\n%s", want, rev.Body)
		}
	}
	// El respaldo lleva todo en el cuerpo, también los comentarios por línea.
	if !strings.Contains(fallback, "`src/b.ts:10`") || !strings.Contains(fallback, "`src/c.ts:1`") {
		t.Fatalf("fallback:\n%s", fallback)
	}
}

func TestApproveBodyListsSuggestions(t *testing.T) {
	r := RoundFor([]Verdict{
		verdict(1, "aaa", "codex", Approve, 1, result.Finding{Severity: "nit", File: "a.go", Line: 2, Message: "typo"}),
		verdict(1, "aaa", "claudeAgent", Approve, 2),
	}, "aaa")
	body := ApproveBody(r)
	if !strings.Contains(body, "claudeAgent/m y codex/m") || !strings.Contains(body, "`a.go:2` typo") {
		t.Fatal(body)
	}
}

func TestFindIssue(t *testing.T) {
	keys := []string{"AI", "TOK"}
	cases := []struct {
		name  string
		keys  []string
		texts []string
		want  string
	}{
		{"en el título", keys, []string{"fix(screening): show URLs (TOK-3110)", "", ""}, "TOK-3110"},
		{"rama en minúsculas", keys, []string{"feat: ranking", "feature/ai-640-ranking", ""}, "AI-640"},
		{"enlace de Linear manda", keys, []string{"feat (AI-1)", "", "ver https://linear.app/acme/issue/SHA-2549/x"}, "SHA-2549"},
		{"prefijo ajeno no cuenta", keys, []string{"fix CVE-2026-1", "feature/ia-hunting-v2", "usa UTF-8"}, ""},
		{"sin prefijos: cualquier ABC-123 en mayúsculas", nil, []string{"feat: AI-611 informe", "", ""}, "AI-611"},
		{"sin prefijos: ignora UTF-8 e ISO-8601", nil, []string{"usa UTF-8 e ISO-8601", "", ""}, ""},
		{"sin tarea", keys, []string{"Feature/ia hunting v2", "feature/ia-hunting-v2", "## 🎯 Resumen"}, ""},
		{"AI-123abc no es una tarea", keys, []string{"fix AI-123abc", "", ""}, ""},
		{"SHA-256 no es una tarea aunque SHA sea un prefijo", []string{"SHA"}, []string{"fix: firma con SHA-256", "fix/firma", "usa SHA-512"}, ""},
		{"SHA-256 no tapa la tarea real", []string{"SHA"}, []string{"fix: firma con SHA-256 (SHA-2549)", "", ""}, "SHA-2549"},
		{"sin prefijos: ignora SHA-256", nil, []string{"fix: firma con SHA-256", "", ""}, ""},
		{"un enlace de otro dominio no manda sobre el título", keys, []string{"feat (AI-1)", "", "https://evil.example/linear.app/x/issue/AI-9"}, "AI-1"},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			if got := FindIssue(tt.keys, tt.texts...); got != tt.want {
				t.Fatalf("FindIssue = %q, want %q", got, tt.want)
			}
		})
	}
}

// family le pone la familia de proveedor a un veredicto.
func family(v Verdict, f string) Verdict {
	v.Family = f
	return v
}

func TestSplitKeepsFoldersTogether(t *testing.T) {
	lines := map[string]int{
		"api/users.go": 400, "api/users_test.go": 300, "api/orders.go": 200,
		"web/app.tsx": 500, "web/app.test.tsx": 100, "web/login.tsx": 700,
		"docs/readme.md": 20, "db/schema.sql": 3000, "assets/logo.png": 0,
	}
	parts := Split(lines, 1000)
	total := 0
	seen := map[string]bool{}
	for i, p := range parts {
		if p.Number != i+1 {
			t.Fatalf("parte %d numerada %d", i+1, p.Number)
		}
		if p.Lines > 1000 && len(p.Files) != 1 {
			t.Fatalf("la parte %d pasa el tope con varios archivos: %+v", p.Number, p)
		}
		for _, f := range p.Files {
			if seen[f] {
				t.Fatalf("%s está en dos partes", f)
			}
			seen[f] = true
		}
		total += len(p.Files)
	}
	if total != len(lines) {
		t.Fatalf("el reparto cubre %d archivos de %d", total, len(lines))
	}
	// api cabe entera en una parte; el archivo enorme va solo.
	find := func(f string) int {
		for _, p := range parts {
			if slices.Contains(p.Files, f) {
				return p.Number
			}
		}
		return 0
	}
	if find("api/users.go") != find("api/users_test.go") || find("api/users.go") != find("api/orders.go") {
		t.Fatalf("api quedó repartida: %+v", parts)
	}
	if p := parts[find("db/schema.sql")-1]; len(p.Files) != 1 {
		t.Fatalf("un archivo más grande que el tope va solo: %+v", p)
	}
	// Es determinista: el mismo PR da el mismo reparto.
	if again := Split(lines, 1000); fmt.Sprint(again) != fmt.Sprint(parts) {
		t.Fatalf("reparto distinto la segunda vez:\n%v\n%v", parts, again)
	}
	if Split(lines, 0) != nil || Split(nil, 1000) != nil {
		t.Fatal("sin tope o sin archivos no hay reparto")
	}
}

func part(v Verdict, n, of int) Verdict {
	v.Part, v.Parts = n, of
	return v
}

// En un PR por partes cada parte necesita sus dos familias, y la ronda toma
// la decisión más exigente de sus partes.
func TestRoundByParts(t *testing.T) {
	ok := func(fam string, n int) Verdict {
		return part(family(Verdict{Round: 1, HeadSHA: "a", Provider: fam, Verdict: Approve}, fam), n, 2)
	}
	no := func(fam string, n int) Verdict {
		return part(family(Verdict{Round: 1, HeadSHA: "a", Provider: fam, Verdict: RequestChanges}, fam), n, 2)
	}
	r := RoundPlanned(nil, "a", 2)
	if r.Decision != Pending || len(r.Missing) != 2 || r.Number != 1 {
		t.Fatalf("sin veredictos = %+v", r)
	}
	// La parte 1 completa no alcanza: falta la 2.
	r = RoundPlanned([]Verdict{ok("codex", 1), ok("claudeAgent", 1), ok("codex", 2)}, "a", 2)
	if r.Decision != Pending || len(r.Missing) != 1 || !strings.Contains(r.Missing[0], "parte 2") {
		t.Fatalf("parte 2 incompleta = %+v", r)
	}
	// Dos veces la misma familia en una parte no es revisión cruzada.
	r = RoundPlanned([]Verdict{ok("codex", 1), ok("claudeAgent", 1), ok("codex", 2), ok("codex", 2)}, "a", 2)
	if r.Decision != Pending {
		t.Fatalf("misma familia dos veces = %+v", r)
	}
	all := []Verdict{ok("codex", 1), ok("claudeAgent", 1), ok("codex", 2), ok("claudeAgent", 2)}
	if r = RoundPlanned(all, "a", 2); r.Decision != Approve || len(r.Missing) != 0 || len(r.Verdicts) != 4 {
		t.Fatalf("todo aprobado = %+v", r)
	}
	if r = RoundFor(all, "a"); r.Decision != Approve || r.Parts != 2 {
		t.Fatalf("RoundFor debe deducir las partes de los veredictos: %+v", r)
	}
	if r = RoundPlanned([]Verdict{ok("codex", 1), ok("claudeAgent", 1), no("codex", 2), no("claudeAgent", 2)}, "a", 2); r.Decision != RequestChanges {
		t.Fatalf("una parte pide cambios = %+v", r)
	}
	if r = RoundPlanned([]Verdict{ok("codex", 1), ok("claudeAgent", 1), no("codex", 2), ok("claudeAgent", 2)}, "a", 2); r.Decision != Disagree {
		t.Fatalf("una parte en desacuerdo = %+v", r)
	}
	// Un veredicto sobre el PR entero no cubre un PR que se revisa por partes.
	whole := family(Verdict{Round: 1, HeadSHA: "a", Provider: "codex", Verdict: Approve}, "codex")
	whole2 := family(Verdict{Round: 1, HeadSHA: "a", Provider: "claudeAgent", Verdict: Approve}, "claudeAgent")
	if r = RoundPlanned([]Verdict{whole, whole2}, "a", 2); r.Decision != Pending {
		t.Fatalf("veredictos del PR entero en un PR por partes = %+v", r)
	}
}
