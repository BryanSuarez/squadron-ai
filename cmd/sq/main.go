// Comando sq: la columna vertebral determinista de SquadronAI.
package main

import (
	"context"
	"os"
	"os/signal"

	"github.com/BryanSuarez/squadron-ai/internal/cli"
)

func main() {
	// Ctrl+C cancela el contexto y las operaciones en curso terminan limpio.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	code := cli.Run(ctx, os.Args[1:], os.Stdin, os.Stdout, os.Stderr)
	stop()
	os.Exit(code)
}
