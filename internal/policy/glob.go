package policy

import (
	"regexp"
	"strings"
)

// compileGlob convierte un patrón estilo .gitignore en una expresión regular:
//
//	**  cualquier cantidad de carpetas
//	*   cualquier texto dentro de un mismo nivel
//	?   un carácter dentro de un mismo nivel
//
// Un patrón sin "/" aplica en cualquier carpeta ("*.sql" == "**/*.sql").
func compileGlob(pattern string) (*regexp.Regexp, error) {
	if !strings.Contains(pattern, "/") {
		pattern = "**/" + pattern
	}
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
	b.WriteString("$")
	return regexp.Compile(b.String())
}
