// Comando sq: la columna vertebral determinista de SquadronAI.
package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"

	"github.com/BryanSuarez/squadron-ai/internal/cli"
)

func main() {
	// Ctrl+C o un SIGTERM (el orquestador que cierra la sesión, un timeout de
	// la tarea programada) cancelan el contexto: las operaciones en curso
	// terminan limpio y la transacción abierta se deshace.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	code := cli.Run(ctx, os.Args[1:], os.Stdin, os.Stdout, os.Stderr)
	stop()
	os.Exit(code)
}
