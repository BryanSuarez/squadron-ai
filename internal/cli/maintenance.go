package cli

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/BryanSuarez/squadron-ai/internal/config"
)

// squadronHome devuelve la carpeta donde vive la base: la de -db si se
// indicó, o ~/.squadron.
func squadronHome(dbPath string) (string, error) {
	if dbPath != "" {
		return filepath.Dir(dbPath), nil
	}
	return config.Home()
}

// backup deja una copia consistente de la base, aunque haya otros sq
// trabajando. La base guarda las decisiones del humano, los veredictos y las
// lecciones: no se reconstruye desde GitHub ni desde Linear.
func (a app) backup(ctx context.Context, args []string) error {
	fs := flags("backup")
	dbPath := fs.String("db", "", "ruta de la base")
	dir := fs.String("dir", "", "carpeta de los respaldos; vacío = ~/.squadron/backups")
	keep := fs.Int("keep", 14, "cuántos respaldos conservar en esa carpeta (0 = todos)")
	if err := parse(fs, args); err != nil {
		return err
	}
	if *keep < 0 {
		return fmt.Errorf("%w: -keep no puede ser negativo", errUsage)
	}
	home, err := squadronHome(*dbPath)
	if err != nil {
		return err
	}
	if *dir == "" {
		*dir = filepath.Join(home, "backups")
	}
	if err := os.MkdirAll(*dir, 0o700); err != nil {
		return err
	}
	s, err := openStore(ctx, *dbPath)
	if err != nil {
		return err
	}
	defer s.Close()
	dest := filepath.Join(*dir, "squadron-"+time.Now().Format("20060102-150405")+".db")
	if err := s.Backup(ctx, dest); err != nil {
		return err
	}
	info, err := os.Stat(dest)
	if err != nil {
		return err
	}
	// Los nombres llevan la fecha: en orden alfabético, el más viejo va primero.
	removed := []string{}
	if *keep > 0 {
		old, err := filepath.Glob(filepath.Join(*dir, "squadron-*.db"))
		if err != nil {
			return err
		}
		slices.Sort(old)
		for len(old) > *keep {
			if err := os.Remove(old[0]); err != nil {
				return err
			}
			removed = append(removed, old[0])
			old = old[1:]
		}
	}
	return a.print(map[string]any{"backup": dest, "bytes": info.Size(), "removed": removed,
		"restore": "con sq cerrado: copia ese archivo sobre " + filepath.Join(home, "squadron.db") + " y borra los archivos -wal y -shm que queden a su lado"})
}

// clean borra los encargos y los borradores de revisión viejos. Son copias
// de trabajo: lo que importa (decisiones, veredictos) está en la base.
func (a app) clean(args []string) error {
	fs := flags("clean")
	dbPath := fs.String("db", "", "ruta de la base (para ubicar la carpeta de sq)")
	older := fs.Duration("older", 30*24*time.Hour, "borrar lo que no cambia hace más de este lapso")
	dryRun := fs.Bool("dry-run", false, "mostrar qué se borraría sin borrar")
	if err := parse(fs, args); err != nil {
		return err
	}
	if *older < time.Hour {
		return fmt.Errorf("%w: -older debe ser de al menos 1h: los encargos recientes están en uso", errUsage)
	}
	home, err := squadronHome(*dbPath)
	if err != nil {
		return err
	}
	cutoff := time.Now().Add(-*older)
	removed := []string{}
	var bytes int64
	// Solo estas dos carpetas y solo archivos .md directos: nunca la base,
	// la configuración ni las credenciales que viven al lado.
	for _, sub := range []string{"briefs", "reviews"} {
		entries, err := os.ReadDir(filepath.Join(home, sub))
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return err
		}
		for _, e := range entries {
			info, err := e.Info()
			if err != nil || !info.Mode().IsRegular() || !strings.HasSuffix(e.Name(), ".md") || info.ModTime().After(cutoff) {
				continue
			}
			p := filepath.Join(home, sub, e.Name())
			if !*dryRun {
				if err := os.Remove(p); err != nil {
					return err
				}
			}
			removed = append(removed, p)
			bytes += info.Size()
		}
	}
	return a.print(map[string]any{"removed": len(removed), "bytes": bytes, "dryRun": *dryRun, "files": removed})
}

// lessons atiende sq lessons add | list | retire: lo que el humano corrigió
// y quiere que la squad recuerde. Las lecciones vigentes de un rol viajan en
// cada encargo que sq delegate arma para ese rol.
func (a app) lessonsAdd(ctx context.Context, args []string) error {
	fs := flags("lessons add")
	cfgPath := fs.String("config", "", "ruta de squadron.yaml")
	dbPath := fs.String("db", "", "ruta de la base")
	role := fs.String("role", "", "rol que debe recordarla")
	text := fs.String("text", "", "la lección, en una o dos frases; - = stdin")
	quote := fs.String("quote", "", "palabras exactas del humano al aprobarla")
	if err := parse(fs, args); err != nil {
		return err
	}
	if err := required(fs, "role", "text", "quote"); err != nil {
		return err
	}
	c, err := loadConfig(*cfgPath)
	if err != nil {
		return err
	}
	if _, _, err := c.Role(*role); err != nil {
		return fmt.Errorf("%w: %v", errUsage, err)
	}
	body := *text
	if body == "-" {
		data, err := readInput(a.stdin, "-")
		if err != nil {
			return err
		}
		body = string(data)
	}
	// Una lección va en todos los encargos del rol: tiene que ser corta.
	if n := len([]rune(strings.TrimSpace(body))); n > maxLessonChars {
		return fmt.Errorf("%w: la lección tiene %d caracteres (tope %d): resúmela en lo que el rol debe hacer distinto", errUsage, n, maxLessonChars)
	}
	s, err := openStore(ctx, *dbPath)
	if err != nil {
		return err
	}
	defer s.Close()
	l, err := s.AddLesson(ctx, *role, body, *quote)
	if err != nil {
		return fmt.Errorf("%w: %v", errUsage, err)
	}
	return a.print(map[string]any{"lesson": l})
}

const (
	maxLessonChars = 400
	// maxLessonsInBrief: las más recientes que caben en un encargo sin
	// taparlo. Las demás siguen en sq lessons list.
	maxLessonsInBrief = 15
)

func (a app) lessonsList(ctx context.Context, args []string) error {
	fs := flags("lessons list")
	fs.String("config", "", "ruta de squadron.yaml (no se usa; se acepta por consistencia)")
	dbPath := fs.String("db", "", "ruta de la base")
	role := fs.String("role", "", "solo las de este rol")
	all := fs.Bool("all", false, "incluir las retiradas")
	if err := parse(fs, args); err != nil {
		return err
	}
	s, err := openStore(ctx, *dbPath)
	if err != nil {
		return err
	}
	defer s.Close()
	ls, err := s.Lessons(ctx, *role, *all)
	if err != nil {
		return err
	}
	return a.print(map[string]any{"lessons": ls})
}

func (a app) lessonsRetire(ctx context.Context, args []string) error {
	fs := flags("lessons retire")
	fs.String("config", "", "ruta de squadron.yaml (no se usa; se acepta por consistencia)")
	dbPath := fs.String("db", "", "ruta de la base")
	id := fs.Int64("id", 0, "id de la lección")
	if err := parse(fs, args); err != nil {
		return err
	}
	if err := required(fs, "id"); err != nil {
		return err
	}
	s, err := openStore(ctx, *dbPath)
	if err != nil {
		return err
	}
	defer s.Close()
	if err := s.RetireLesson(ctx, *id); err != nil {
		return err
	}
	return a.print(map[string]any{"retired": *id})
}
