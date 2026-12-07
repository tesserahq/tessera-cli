package main

import (
	"context"
	"os"
	"os/signal"

	"github.com/tesserahq/tessera-cli/internal/cli"
)

var version = "dev"

func main() {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	defer cancel()
	os.Exit(cli.Run(ctx, os.Args[1:], cli.Options{Version: version}))
}
