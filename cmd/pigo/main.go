package main

import (
	"context"
	"net/http"
	"os"
	"os/signal"
	"runtime/debug"
	"strings"
	"syscall"

	"github.com/jiangbo202/pigo/internal/cli"
	"github.com/jiangbo202/pigo/internal/config"
	"github.com/jiangbo202/pigo/internal/model"
	"github.com/jiangbo202/pigo/internal/model/chatcompletions"
	"github.com/jiangbo202/pigo/internal/model/messages"
	"github.com/jiangbo202/pigo/internal/model/provider"
)

func run() int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer stop()

	httpClient := &http.Client{}
	providers := []model.Provider{chatcompletions.OpenAI(httpClient), chatcompletions.DeepSeek(httpClient), messages.Anthropic(httpClient), messages.DeepSeek(httpClient)}
	providers = append(providers, chatcompletions.CompatibleProviders(httpClient)...)
	registry, err := model.NewRegistry(providers...)
	if err != nil {
		panic(err)
	}
	app := cli.App{
		Input: os.Stdin, Output: os.Stdout, Diagnostics: os.Stderr, Env: os.Getenv,
		Models: registry, DefaultModel: config.DefaultModel,
		Compat: func(spec config.ProviderSpec) (model.Client, error) {
			return provider.ConfiguredClient(httpClient, spec)
		},
	}
	return app.Run(ctx, os.Args[1:])
}

func main() {
	if cli.Version == cli.DevelopmentVersion {
		if info, ok := debug.ReadBuildInfo(); ok && info.Main.Version != "" && info.Main.Version != "(devel)" {
			cli.Version = strings.TrimPrefix(info.Main.Version, "v")
		}
	}
	os.Exit(run())
}
