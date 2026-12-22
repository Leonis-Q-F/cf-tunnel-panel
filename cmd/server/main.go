package main

import (
	"context"
	"errors"
	"flag"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"cf-tunnel-panel/internal/api"
	"cf-tunnel-panel/internal/config"
	"cf-tunnel-panel/internal/webassets"
)

func main() {
	if e := run(); e != nil {
		log.Fatal(e)
	}
}

func run() error {
	check := flag.Bool("healthcheck", false, "检查本机面板健康状态")
	flag.Parse()
	if *check {
		return healthcheck(config.ListenAddr())
	}
	cfg, e := config.Load()
	if e != nil {
		return e
	}
	panel, e := api.NewServer(cfg, webassets.FS)
	if e != nil {
		return e
	}
	defer func() { _ = panel.Close() }()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	srv := &http.Server{
		Addr: cfg.ListenAddr, BaseContext: func(net.Listener) context.Context { return ctx },
		Handler:           panel,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       20 * time.Second,
		IdleTimeout:       time.Minute,
	}
	done := make(chan error, 1)
	go func() { done <- srv.ListenAndServe() }()
	select {
	case e = <-done:
		if errors.Is(e, http.ErrServerClosed) {
			return nil
		}
		return e
	case <-ctx.Done():
		shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		return srv.Shutdown(shutdown)
	}
}
