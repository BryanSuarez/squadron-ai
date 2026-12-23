package cli

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/BryanSuarez/squadron-ai/internal/config"
	"github.com/BryanSuarez/squadron-ai/internal/repos"
	"github.com/BryanSuarez/squadron-ai/internal/store"
)

// removedTree es una copia de trabajo borrada (o que se borraría con -dry-run).
type removedTree struct {
	Ref      string `json:"ref"`
	Repo     string `json:"repo"`
	Worktree string `json:"worktree"`
}

// keptTree es una copia que se conserva y por qué.
type keptTree struct {
	Ref      string `json:"ref"`
	Repo     string `json:"repo"`
	Worktree string `json:"worktree"`
	Why      string `json:"why"`
}

// repoClean borra las copias de trabajo que ya no sirven, solo si no se
// pierde nada: así ~/.squadron/worktrees no crece sin fin.
func (a app) repoClean(ctx context.Context, args []string) error {
	fs := flags("repo clean")
	dbPath := fs.String("db", "", "ruta de la base")
	id := fs.Int64("task", 0, "solo las copias de esta tarea, esté como esté")
	dryRun := fs.Bool("dry-run", false, "decir qué se borraría sin borrar nada")
	if err := parse(fs, args); err != nil {
		return err
	}
	home, err := config.Home()
	if err != nil {
		return err
	}
	s, err := openStore(ctx, *dbPath)
	if err != nil {
		return err
	}
	defer s.Close()
	out, err := cleanTrees(ctx, s, filepath.Join(home, "worktrees"), *id, *dryRun)
	if err != nil {
		return err
	}
	return a.print(out)
}

type cleanResult struct {
	Removed []removedTree `json:"removed"`
	Kept    []keptTree    `json:"kept"`
	DryRun  bool          `json:"dryRun"`
}

func cleanTrees(ctx context.Context, s *store.Store, root string, id int64, dryRun bool) (cleanResult, error) {
	out := cleanResult{Removed: []removedTree{}, Kept: []keptTree{}, DryRun: dryRun}
	var refs []string
	if id != 0 {
		t, err := s.Task(ctx, id)
		if err != nil {
			return out, err
		}
		refs = []string{t.Ref}
	} else {
		entries, err := os.ReadDir(root)
		if errors.Is(err, fs.ErrNotExist) {
			return out, nil
		}
		if err != nil {
			return out, err
		}
		for _, e := range entries {
			refs = append(refs, e.Name())
		}
	}
	for _, ref := range refs {
		dir := filepath.Join(root, ref)
		entries, err := os.ReadDir(dir)
		if errors.Is(err, fs.ErrNotExist) {
			continue // la tarea no tiene copias
		}
		if err != nil {
			out.Kept = append(out.Kept, keptTree{Ref: ref, Worktree: dir, Why: "no es una carpeta de copias de trabajo"})
			continue
		}
		if id == 0 {
			t, err := s.TaskByRef(ctx, ref)
			if errors.Is(err, store.ErrNotFound) {
				why := "no corresponde a ninguna tarea de la base"
				if len(entries) == 0 {
					out.Kept = append(out.Kept, keptTree{Ref: ref, Worktree: dir, Why: why})
				}
				for _, e := range entries {
					out.Kept = append(out.Kept, keptTree{ref, e.Name(), filepath.Join(dir, e.Name()), why})
				}
				continue
			}
			if err != nil {
				return out, err
			}
			if !t.State.Closed() {
				continue // la tarea sigue avanzando: sus copias se usan
			}
		}
		left := len(entries)
		for _, e := range entries {
			wt := filepath.Join(dir, e.Name())
			why, err := repos.Unsaved(ctx, wt)
			if err != nil {
				why = "no se pudo revisar: " + err.Error()
			}
			if why == "" && !dryRun {
				if err := repos.Remove(ctx, wt); err != nil {
					why = "no se pudo borrar: " + err.Error()
				}
			}
			if why != "" {
				out.Kept = append(out.Kept, keptTree{ref, e.Name(), wt, why})
				continue
			}
			out.Removed = append(out.Removed, removedTree{ref, e.Name(), wt})
			left--
		}
		if left == 0 && !dryRun {
			if err := os.Remove(dir); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return out, fmt.Errorf("quitar la carpeta vacía de %s: %w", ref, err)
			}
		}
	}
	return out, nil
}
