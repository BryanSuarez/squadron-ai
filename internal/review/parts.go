package review

import (
	"fmt"
	"path"
	"slices"
	"strings"

	"github.com/BryanSuarez/squadron-ai/internal/github"
)

// Part es un trozo de un PR grande que un revisor puede leer entero.
type Part struct {
	Number int      `json:"number"` // desde 1
	Lines  int      `json:"lines"`
	Files  []string `json:"files"`
}

// Split reparte los archivos de un PR en partes de hasta maxLines líneas
// cambiadas. Es determinista: los dos revisores de una parte ven los mismos
// archivos.
//
// Recorre los archivos en orden de ruta, así una carpeta queda junta y cada
// prueba queda al lado de lo que prueba. Cierra una parte cuando el archivo
// siguiente no cabe, o cuando ya está a más de la mitad y el siguiente es de
// otra carpeta. Un archivo más grande que el tope va solo en su parte.
func Split(lines map[string]int, maxLines int) []Part {
	if maxLines <= 0 || len(lines) == 0 {
		return nil
	}
	files := make([]string, 0, len(lines))
	for f := range lines {
		files = append(files, f)
	}
	slices.Sort(files)
	var parts []Part
	cur := Part{}
	flush := func() {
		if len(cur.Files) > 0 {
			cur.Number = len(parts) + 1
			parts = append(parts, cur)
			cur = Part{}
		}
	}
	for _, f := range files {
		n := max(lines[f], 1) // un renombre o un binario cuenta como una línea
		if len(cur.Files) > 0 {
			full := cur.Lines+n > maxLines
			otherDir := path.Dir(f) != path.Dir(cur.Files[len(cur.Files)-1])
			if full || (otherDir && cur.Lines*2 >= maxLines) {
				flush()
			}
		}
		cur.Files = append(cur.Files, f)
		cur.Lines += n
	}
	flush()
	return parts
}

// partKey identifica un lado de la revisión de una parte.
type partKey struct {
	part int
	side string
}

// byParts arma los veredictos vigentes de una ronda repartida en n partes
// (n = 0: el PR entero) y su decisión. Cada parte necesita dos familias de
// proveedor, igual que un PR entero.
//
// La decisión de la ronda es la más exigente de sus partes: si a alguna le
// falta un revisor, falta la revisión; si en alguna no coinciden, no
// coinciden; si alguna pide cambios, se piden cambios.
func byParts(vs []Verdict, n int) (current []Verdict, decision string, missing []string) {
	latest := map[partKey]Verdict{}
	for _, v := range vs {
		if v.Parts == n {
			latest[partKey{v.Part, v.Side()}] = v
		}
	}
	keys := make([]partKey, 0, len(latest))
	for k := range latest {
		keys = append(keys, k)
	}
	slices.SortFunc(keys, func(a, b partKey) int {
		if a.part != b.part {
			return a.part - b.part
		}
		return strings.Compare(a.side, b.side)
	})
	perPart := map[int][]Verdict{}
	for _, k := range keys {
		current = append(current, latest[k])
		perPart[k.part] = append(perPart[k.part], latest[k])
	}
	first, last := 0, 0
	if n > 0 {
		first, last = 1, n
	}
	rank := map[string]int{Approve: 0, RequestChanges: 1, Disagree: 2, Pending: 3}
	decision = Approve
	for p := first; p <= last; p++ {
		d := decide(perPart[p])
		if rank[d] > rank[decision] {
			decision = d
		}
		if d == Pending && n > 0 {
			switch len(perPart[p]) {
			case 0:
				missing = append(missing, fmt.Sprintf("parte %d (dos revisores)", p))
			default:
				missing = append(missing, fmt.Sprintf("parte %d (el segundo; ya revisó %s)", p, perPart[p][0].Provider))
			}
		}
	}
	return current, decision, missing
}

// PartsProposal es lo que ve el humano antes de aprobar que un PR grande se
// revise por partes. Es determinista: el mismo commit con el mismo tope da el
// mismo texto, así sq exige que se ejecute el reparto que se aprobó.
func PartsProposal(pr github.PR, parts []Part, size int) string {
	var b strings.Builder
	fmt.Fprintf(&b, "**%s** · %s · de @%s · commit %s\n", pr.Ref(), pr.Title, pr.Author, short(pr.HeadSHA))
	fmt.Fprintf(&b, "- Tamaño: +%d −%d en %d archivos\n", pr.Additions, pr.Deletions, pr.ChangedFiles)
	fmt.Fprintf(&b, "- Reparto: %d partes de hasta %d líneas cambiadas\n", len(parts), size)
	fmt.Fprintf(&b, "- Costo: %d encargos de revisión (dos revisores de proveedores distintos por parte)\n", 2*len(parts))
	b.WriteString("\n**Partes**\n")
	for _, p := range parts {
		fmt.Fprintf(&b, "%d. %d líneas en %d archivos · %s\n", p.Number, p.Lines, len(p.Files), dirs(p.Files))
	}
	b.WriteString("\n¿Lo revisamos por partes, o prefieres pedirle al autor que lo divida?\n" + pr.URL + "\n")
	return b.String()
}

// dirs resume las carpetas de una parte: las tres con más archivos.
func dirs(files []string) string {
	count := map[string]int{}
	var order []string
	for _, f := range files {
		d := path.Dir(f)
		if count[d] == 0 {
			order = append(order, d)
		}
		count[d]++
	}
	slices.SortStableFunc(order, func(a, b string) int { return count[b] - count[a] })
	if len(order) > 3 {
		return strings.Join(order[:3], ", ") + fmt.Sprintf(" y %d carpetas más", len(order)-3)
	}
	return strings.Join(order, ", ")
}
