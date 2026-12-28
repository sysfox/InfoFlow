package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/infoflow/infoflow/backend/internal/auth"
	"github.com/infoflow/infoflow/backend/internal/config"
	"github.com/infoflow/infoflow/backend/internal/db"
	"github.com/infoflow/infoflow/backend/internal/realtime"
	"github.com/infoflow/infoflow/backend/internal/redisx"
	"github.com/infoflow/infoflow/backend/internal/router"
	"github.com/infoflow/infoflow/backend/internal/storage"
	"github.com/infoflow/infoflow/backend/internal/webui"
)

func main() {
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "serve":
			runServe()
			return
		case "migrate":
			if err := runMigrateCLI(os.Args[2:]); err != nil {
				fmt.Fprintf(os.Stderr, "migrate error: %v\n", err)
				os.Exit(1)
			}
			return
		default:
			fmt.Fprintf(os.Stderr, "unknown command: %s (expected serve|migrate)\n", os.Args[1])
			os.Exit(1)
		}
	}
	runServe()
}

func runServe() {
	cfg, err := config.Load()
	if err != nil {
		slog.Error("invalid configuration", "err", err)
		os.Exit(1)
	}

	logger := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: cfg.LogLevel}))
	slog.SetDefault(logger)

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	pool, err := db.Connect(ctx, cfg.DatabaseURL)
	if err != nil {
		slog.Error("failed to connect postgres", "err", err)
		os.Exit(1)
	}
	defer pool.Close()

	if cfg.AutoMigrate {
		if err := db.Migrate(ctx, pool); err != nil {
			slog.Error("failed to run database migrations", "err", err)
			os.Exit(1)
		}
	} else {
		slog.Info("auto-migrate disabled by configuration")
	}

	rdb, err := redisx.ConnectOptional(ctx, cfg.RedisURL, redisx.Options{
		HealthInterval:  cfg.RedisHealthInterval,
		CircuitCooldown: cfg.RedisCircuitCooldown,
	})
	if err != nil {
		slog.Error("invalid redis configuration", "err", err)
		os.Exit(1)
	}
	defer func() { _ = rdb.Close() }()
	go rdb.StartHealthMonitor(ctx)

	sessions := auth.NewSessionStore(pool, rdb, cfg.SessionTTL)
	go sessions.StartCleanupLoop(ctx)

	broker := realtime.NewBroker(rdb, pool)
	go broker.Start(ctx)

	store, err := storage.NewLocalDiskStore(cfg.UploadDir)
	if err != nil {
		slog.Error("failed to initialize storage", "err", err)
		os.Exit(1)
	}

	handler := router.NewWithRuntime(cfg, pool, rdb, store, sessions, broker)
	srv := &http.Server{
		Addr:              cfg.Addr,
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		// WriteTimeout kept 0 so long-lived SSE streams are not terminated prematurely.
		IdleTimeout: 120 * time.Second,
	}

	go func() {
		slog.Info("infoflow server starting",
			"addr", cfg.Addr,
			"ui_embedded", webui.Embedded && cfg.ServeUI,
		)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			slog.Error("http server error", "err", err)
			stop()
		}
	}()

	<-ctx.Done()
	slog.Info("shutting down infoflow server")

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		slog.Error("graceful shutdown error", "err", err)
	}
}

func runMigrateCLI(args []string) error {
	if len(args) == 0 {
		return errors.New("usage: infoflow migrate <status|up|down|to|history|dry-run> [flags]")
	}

	cfg, err := config.Load()
	if err != nil {
		return err
	}
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stderr, &slog.HandlerOptions{Level: cfg.LogLevel})))

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()

	pool, err := db.Connect(ctx, cfg.DatabaseURL)
	if err != nil {
		return err
	}
	defer pool.Close()

	action := args[0]
	switch action {
	case "status":
		report, err := db.GetMigrationStatus(ctx, pool)
		if err != nil {
			return err
		}
		return printJSON(report)

	case "history":
		report, err := db.GetMigrationStatus(ctx, pool)
		if err != nil {
			return err
		}
		return printJSON(report.History)

	case "up":
		results, err := db.MigrateUp(ctx, pool)
		if err != nil {
			return err
		}
		return printJSON(map[string]any{"applied": results})

	case "down":
		fs := flag.NewFlagSet("migrate down", flag.ContinueOnError)
		steps := fs.Int("steps", 1, "number of migrations to roll back")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		results, err := db.MigrateDown(ctx, pool, *steps)
		if err != nil {
			return err
		}
		return printJSON(map[string]any{"rolled_back": results})

	case "to":
		if len(args) < 2 {
			return errors.New("usage: infoflow migrate to <version|0>")
		}
		results, err := db.MigrateTo(ctx, pool, args[1])
		if err != nil {
			return err
		}
		return printJSON(map[string]any{"target": args[1], "executed": results})

	case "dry-run":
		fs := flag.NewFlagSet("migrate dry-run", flag.ContinueOnError)
		direction := fs.String("direction", "up", "migration direction (up|down)")
		steps := fs.Int("steps", 1, "number of steps for down dry-run")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		plan, err := db.DryRun(ctx, pool, *direction, *steps)
		if err != nil {
			return err
		}
		return printJSON(map[string]any{"direction": *direction, "plan": plan})

	default:
		return fmt.Errorf("unknown migrate action %q", action)
	}
}

func printJSON(v any) error {
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}
