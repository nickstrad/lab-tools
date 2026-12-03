package main

import (
	"context"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/nickstrad/lab-tools/artifact-backup/internal/backup"
	"github.com/nickstrad/lab-tools/artifact-backup/internal/cli"
	"github.com/nickstrad/lab-tools/artifact-backup/internal/github"
	"github.com/nickstrad/lab-tools/artifact-backup/internal/objectstore"
	"github.com/nickstrad/lab-tools/artifact-backup/internal/otlp"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	config := cli.Config{
		Env: os.Getenv,
		Source: github.Client{Base: "https://api.github.com", Token: os.Getenv("BACKUP_GITHUB_TOKEN"),
			HTTP: &http.Client{Timeout: 30 * time.Minute, CheckRedirect: github.Redirect}},
		MakeStore: func(destination string) (backup.Store, error) { return objectstore.New(destination) },
	}
	if endpoint := os.Getenv("BACKUP_OTLP_METRICS_URL"); endpoint != "" {
		config.Metrics = otlp.Client{Endpoint: endpoint}
	}
	status := cli.Run(ctx, os.Args[1:], os.Stdout, os.Stderr, config)
	stop()
	os.Exit(status)
}
