package policy

import (
	"fmt"
	"regexp"
	"strings"
)

// compileGlob convierte un patrón estilo .gitignore en una expresión regular:
//
//	**  cualquier cantidad de carpetas
//	*   cualquier texto dentro de un mismo nivel
//	?   un carácter dentro de un mismo nivel
//
// Un patrón sin "/" aplica en cualquier carpeta ("*.sql" == "**/*.sql"); con
// "/" o "./" al inicio, solo desde la raíz del repo. Un patrón que termina en
// un nombre sin comodines ("terraform", "infra/", "/deploy") cubre también
// todo lo que hay dentro de esa carpeta: escrito así nunca coincidiría con un
// archivo, y una ruta sensible que no protege nada es peor que no tenerla.
func compileGlob(pattern string) (*regexp.Regexp, error) {
	orig := pattern
	pattern = strings.TrimSpace(pattern)
	anchored := false
	for strings.HasPrefix(pattern, "./") || strings.HasPrefix(pattern, "/") {
		pattern = strings.TrimPrefix(strings.TrimPrefix(pattern, "."), "/")
		anchored = true
	}
	pattern = strings.TrimRight(pattern, "/")
	if pattern == "" {
		return nil, fmt.Errorf("el patrón %q no nombra ninguna ruta", orig)
	}
	if !anchored && !strings.Contains(pattern, "/") {
		pattern = "**/" + pattern
	}
	last := pattern[strings.LastIndex(pattern, "/")+1:]
	dir := !strings.ContainsAny(last, "*?")
	var b strings.Builder
	b.WriteString("^")
	for i := 0; i < len(pattern); i++ {
		switch {
		case strings.HasPrefix(pattern[i:], "**/"):
			b.WriteString("(?:.*/)?")
			i += 2
		case strings.HasPrefix(pattern[i:], "**"):
			b.WriteString(".*")
			i++
		case pattern[i] == '*':
			b.WriteString("[^/]*")
		case pattern[i] == '?':
			b.WriteString("[^/]")
		default:
			b.WriteString(regexp.QuoteMeta(pattern[i : i+1]))
		}
	}
	if dir {
		b.WriteString("(?:/.*)?")
	}
	b.WriteString("$")
	return regexp.Compile(b.String())
}
