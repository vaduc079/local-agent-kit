package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"

	"github.com/vaduc079/local-agent-kit/internal/app"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	code := app.Run(ctx, os.Args[1:], app.DefaultDependencies())
	stop()
	os.Exit(code)
}
