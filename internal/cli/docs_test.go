package cli

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

var (
	sqSpanRe = regexp.MustCompile("`sq ([a-z][a-z-]*)((?: [a-z][a-z|-]*)?)([^`\n]*)`")
	flagRe   = regexp.MustCompile(` -([a-z][a-z-]*)`)
)

// Las skills, los roles y las guías solo nombran comandos y opciones que sq
// tiene. Un agente que sigue una skill con un comando que no existe se queda
// a mitad de la tarea, y una guía desactualizada le pasa lo mismo a un dev.
func TestDocsOnlyNameRealCommands(t *testing.T) {
	var files []string
	for _, pattern := range []string{"../../skills/*/SKILL.md", "../../roles/*.md", "../../docs/*.md", "../../README.md", "../../CONTRIBUTING.md"} {
		matches, err := filepath.Glob(pattern)
		if err != nil || len(matches) == 0 {
			t.Fatalf("%s: sin archivos (%v)", pattern, err)
		}
		files = append(files, matches...)
	}
	help := map[string]string{} // comando → su ayuda; "" si no existe
	helpOf := func(cmd ...string) string {
		key := strings.Join(cmd, " ")
		if h, ok := help[key]; ok {
			return h
		}
		r := run(t, "", append(cmd, "-h")...)
		if r.code != 0 {
			r.stdout = ""
		}
		help[key] = r.stdout
		return r.stdout
	}
	checked := 0
	for _, file := range files {
		data, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range sqSpanRe.FindAllStringSubmatch(string(data), -1) {
			group, subs, rest := m[1], strings.TrimSpace(m[2]), m[3]
			// Lo que sigue a una tubería o redirección ya no son opciones de sq.
			if i := strings.IndexAny(rest, "|<>;&"); i >= 0 {
				rest = rest[:i]
			}
			var usages []string
			switch {
			case group == "help": // sq help <comando>: vale si esa ayuda existe
				if r := run(t, "", append([]string{"help"}, strings.Fields(subs)...)...); r.code != 0 {
					t.Errorf("%s: %s pide una ayuda que sq no tiene", file, m[0])
				}
				checked++
				continue
			case subs == "":
				usages = []string{helpOf(group)}
			default:
				for sub := range strings.SplitSeq(subs, "|") {
					if h := helpOf(group, sub); strings.Contains(h, "Opciones:") {
						usages = append(usages, h)
					} else if h := helpOf(group); strings.Contains(h, "Opciones:") {
						usages = append(usages, h) // comando de una palabra seguido de un argumento
					} else {
						usages = append(usages, "")
					}
				}
			}
			for _, usage := range usages {
				checked++
				if usage == "" {
					t.Errorf("%s: %s nombra un comando que sq no tiene", file, m[0])
					continue
				}
				for _, f := range flagRe.FindAllStringSubmatch(rest, -1) {
					if f[1] == "h" || f[1] == "help" {
						continue
					}
					if !strings.Contains(usage, "  -"+f[1]+"\n") && !strings.Contains(usage, "  -"+f[1]+" ") {
						t.Errorf("%s: %s usa -%s, que ese comando no tiene", file, m[0], f[1])
					}
				}
			}
		}
	}
	if checked < 50 {
		t.Fatalf("solo se revisaron %d menciones: la búsqueda dejó de encontrar los comandos", checked)
	}
}
