// Command forest is the Forest MDM server.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"forestmdm/internal/api"
	"forestmdm/internal/app"
	"forestmdm/internal/channel/agent"
	"forestmdm/internal/channel/android"
	"forestmdm/internal/channel/apple"
	"forestmdm/internal/channel/windows"
	"forestmdm/internal/metrics"
)

const usage = `forest - self-hosted device management

Usage:
  forest serve         run the server (default)
  forest healthcheck   exit 0 if a local server answers /readyz
  forest version       print the version

Configuration is read from FOREST_* environment variables; see docs/self-hosting/configuration.md.
`

func main() {
	cmd := "serve"
	if len(os.Args) > 1 {
		cmd = os.Args[1]
	}
	switch cmd {
	case "serve":
		if err := serve(); err != nil {
			fmt.Fprintln(os.Stderr, "forest:", err)
			os.Exit(1)
		}
	case "healthcheck":
		os.Exit(healthcheck())
	case "version", "--version", "-v":
		fmt.Println(app.Version)
	default:
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}
}

func healthcheck() int {
	cfg := app.ConfigFromEnv()
	addr := cfg.Addr
	if len(addr) > 0 && addr[0] == ':' {
		addr = "127.0.0.1" + addr
	}
	c := http.Client{Timeout: 3 * time.Second}
	resp, err := c.Get("http://" + addr + "/readyz")
	if err != nil {
		return 1
	}
	resp.Body.Close()
	if resp.StatusCode != 200 {
		return 1
	}
	return 0
}

func serve() error {
	cfg := app.ConfigFromEnv()
	level := slog.LevelInfo
	if os.Getenv("FOREST_LOG_LEVEL") == "debug" {
		level = slog.LevelDebug
	}
	var handler slog.Handler = slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: level})
	if cfg.LogJSON {
		handler = slog.NewJSONHandler(os.Stderr, &slog.HandlerOptions{Level: level})
	}
	log := slog.New(handler)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	a, err := app.New(ctx, cfg, log)
	if err != nil {
		return err
	}
	defer a.Close()

	// Channels: the order here is the order they appear in the console.
	a.AddChannel(apple.New())
	a.AddChannel(windows.New())
	a.AddChannel(android.New())
	a.AddChannel(agent.New())

	srv := api.New(a)
	for _, c := range a.Channels() {
		if err := c.Start(ctx, a); err != nil {
			return fmt.Errorf("start %s channel: %w", c.Info().ID, err)
		}
	}

	go a.Maintain(ctx)

	if !a.Initialized(ctx) {
		log.Info("first run: open the console and create the first administrator", "setup_code", a.SetupCode())
		fmt.Fprintf(os.Stderr, "\n    Forest setup code: %s\n\n", a.SetupCode())
	}

	// ReadTimeout bounds how long a client may take to send a request, body
	// included, so slow uploads cannot hold connections and memory for ever.
	// The largest legitimate body is an agent check-in with its software list.
	// There is no WriteTimeout: agents hold a check-in open for up to 50
	// seconds and downloads of the agent take as long as the link needs.
	httpSrv := &http.Server{Addr: cfg.Addr, Handler: srv, ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout: 2 * time.Minute, IdleTimeout: 2 * time.Minute}
	servers := []*http.Server{httpSrv}
	if addr := os.Getenv("FOREST_METRICS_ADDR"); addr != "" {
		srv.Metrics = metrics.New(a)
		servers = append(servers, &http.Server{Addr: addr, Handler: srv.Metrics, ReadHeaderTimeout: 5 * time.Second, WriteTimeout: 10 * time.Second})
	}
	errc := make(chan error, len(servers))
	for _, server := range servers {
		go func() {
			log.Info("forest is listening", "addr", server.Addr, "metrics", server != httpSrv, "version", app.Version, "database", a.Store.Driver())
			errc <- server.ListenAndServe()
		}()
	}
	select {
	case err = <-errc:
		stop()
	case <-ctx.Done():
	}
	// Keep request contexts and the database alive for 50-second agent polls.
	log.Info("shutting down")
	sctx, cancel := context.WithTimeout(context.Background(), 75*time.Second)
	defer cancel()
	for _, server := range servers {
		if shutdownErr := server.Shutdown(sctx); shutdownErr != nil {
			err = errors.Join(err, shutdownErr, server.Close())
		}
	}
	return err
}
