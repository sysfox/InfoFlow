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
	"sync"
	"syscall"
	"time"

	"github.com/google/uuid"
	"github.com/infoflow/infoflow/backend/internal/auth"
	"github.com/infoflow/infoflow/backend/internal/backup"
	"github.com/infoflow/infoflow/backend/internal/buildinfo"
	"github.com/infoflow/infoflow/backend/internal/config"
	"github.com/infoflow/infoflow/backend/internal/db"
	"github.com/infoflow/infoflow/backend/internal/httpx"
	"github.com/infoflow/infoflow/backend/internal/modules/compute"
	"github.com/infoflow/infoflow/backend/internal/modules/mcp"
	"github.com/infoflow/infoflow/backend/internal/modules/node"
	"github.com/infoflow/infoflow/backend/internal/ota"
	"github.com/infoflow/infoflow/backend/internal/realtime"
	"github.com/infoflow/infoflow/backend/internal/redisx"
	"github.com/infoflow/infoflow/backend/internal/router"
	"github.com/infoflow/infoflow/backend/internal/storage"
	"github.com/infoflow/infoflow/backend/internal/telemetry"
	"github.com/infoflow/infoflow/backend/internal/webui"
)

func main() {
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "version", "--version", "-v":
			fmt.Println(buildinfo.String())
			return
		case "serve":
			runServe()
			return
		case "migrate":
			if err := runMigrateCLI(os.Args[2:]); err != nil {
				fmt.Fprintf(os.Stderr, "migrate error: %v\n", err)
				os.Exit(1)
			}
			return
		case "db":
			if err := runDBCLI(os.Args[2:]); err != nil {
				fmt.Fprintf(os.Stderr, "db error: %v\n", err)
				os.Exit(1)
			}
			return
		case "backup":
			if err := runBackupCLI(os.Args[2:]); err != nil {
				fmt.Fprintf(os.Stderr, "backup error: %v\n", err)
				os.Exit(1)
			}
			return
		case "report":
			if err := runReportCLI(os.Args[2:]); err != nil {
				fmt.Fprintf(os.Stderr, "report error: %v\n", err)
				os.Exit(1)
			}
			return
		default:
			fmt.Fprintf(os.Stderr, "unknown command: %s (expected serve|version|migrate|db|backup|report)\n", os.Args[1])
			os.Exit(1)
		}
	}
	runServe()
}

func newDBManager(ctx context.Context, cfg *config.Config) (*db.Manager, error) {
	return db.NewManager(ctx, db.ManagerConfig{
		PrimaryURL:        cfg.DatabaseURL,
		SecondaryURL:      cfg.SecondaryDatabaseURL,
		Mode:              db.DBMode(cfg.DBMode),
		HealthInterval:    cfg.DBHealthInterval,
		FailoverThreshold: cfg.DBFailoverThreshold,
		RecoveryThreshold: cfg.DBRecoveryThreshold,
		AutoFailback:      cfg.DBAutoFailback,
		SyncInterval:      cfg.DBSyncInterval,
	})
}

func connectDBWithRetry(ctx context.Context, cfg *config.Config) (*db.Manager, error) {
	deadline := time.Now().Add(cfg.DBStartupWait)
	delay := time.Second
	for attempt := 1; ; attempt++ {
		dbMgr, err := newDBManager(ctx, cfg)
		if err == nil {
			return dbMgr, nil
		}
		remaining := time.Until(deadline)
		if cfg.DBStartupWait <= 0 || remaining <= 0 {
			return nil, err
		}
		wait := delay
		if wait > remaining {
			wait = remaining
		}
		slog.Warn("database not ready at startup; retrying", "attempt", attempt, "retry_in", wait, "err", err)
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil, ctx.Err()
		case <-timer.C:
		}
		delay *= 2
		if delay > 5*time.Second {
			delay = 5 * time.Second
		}
	}
}

func runServe() {
	cfg, err := config.Load()
	if err != nil {
		slog.Error("invalid configuration", "err", err)
		os.Exit(1)
	}
	if err := httpx.ConfigureTrustedProxies(cfg.TrustedProxies); err != nil {
		slog.Error("invalid trusted proxies configuration", "err", err)
		os.Exit(1)
	}

	logStats, logHandler, logCloser, err := telemetry.NewMultiHandler(cfg.LogLevel, cfg.LogFile)
	if err != nil {
		slog.Error("failed to initialize logger", "err", err)
		os.Exit(1)
	}
	defer func() { _ = logCloser.Close() }()
	slog.SetDefault(slog.New(logHandler))

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	dbMgr, err := connectDBWithRetry(ctx, cfg)
	if err != nil {
		slog.Error("failed to initialize database manager", "err", err)
		os.Exit(1)
	}
	defer dbMgr.Close()

	backupSvc, err := backup.NewService(dbMgr, backup.Options{
		BackupDir:      cfg.BackupDir,
		UploadDir:      cfg.UploadDir,
		Enabled:        cfg.BackupEnabled,
		Interval:       cfg.BackupInterval,
		Jitter:         cfg.BackupJitter,
		RetentionCount: cfg.BackupRetentionCount,
		RetentionDays:  cfg.BackupRetentionDays,
		IncludeUploads: cfg.BackupIncludeUploads,
	})
	if err != nil {
		slog.Error("failed to initialize backup service", "err", err)
		os.Exit(1)
	}

	if cfg.AutoMigrate {
		if cfg.BackupBeforeMigrate {
			if activePool := dbMgr.ActivePool(); activePool != nil {
				if plan, pErr := db.DryRun(ctx, activePool, "up", 0); pErr == nil && len(plan) > 0 {
					slog.Info("pending migrations detected; creating pre_migration backup", "pending", len(plan))
					if _, bErr := backupSvc.CreateBackup(ctx, backup.CreateOptions{
						Trigger: backup.TriggerPreMigration,
						Note:    fmt.Sprintf("auto backup before %d migration(s)", len(plan)),
					}); bErr != nil {
						slog.Error("pre-migration backup failed; aborting startup", "err", bErr)
						os.Exit(1)
					}
				}
			}
		}
		if err := db.MigrateAll(ctx, dbMgr); err != nil {
			slog.Error("failed to run database migrations", "err", err)
			os.Exit(1)
		}
	} else {
		slog.Info("auto-migrate disabled by configuration")
	}

	workerCtx, cancelWorkers := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	startWorker := func(fn func(context.Context)) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			fn(workerCtx)
		}()
	}

	startWorker(dbMgr.StartHealthMonitor)
	startWorker(dbMgr.StartStandbySyncLoop)
	startWorker(backupSvc.StartScheduler)

	rdb, err := redisx.ConnectOptional(ctx, cfg.RedisURL, redisx.Options{
		HealthInterval:  cfg.RedisHealthInterval,
		CircuitCooldown: cfg.RedisCircuitCooldown,
	})
	if err != nil {
		slog.Error("invalid redis configuration", "err", err)
		os.Exit(1)
	}
	defer func() { _ = rdb.Close() }()
	startWorker(rdb.StartHealthMonitor)

	sessions := auth.NewSessionStore(dbMgr, rdb, cfg.SessionTTL)
	startWorker(sessions.StartCleanupLoop)

	broker := realtime.NewBroker(rdb, dbMgr)
	startWorker(broker.Start)

	httpCollector := telemetry.NewHTTPCollector(time.Duration(cfg.SlowRequestMS) * time.Millisecond)
	reporter := telemetry.NewReporter(telemetry.ReportOptions{
		Enabled:       cfg.ReportEnabled,
		Interval:      cfg.ReportInterval,
		ReportDir:     cfg.ReportDir,
		WebhookURL:    cfg.ReportWebhookURL,
		WebhookSecret: cfg.ReportWebhookSecret,
	}, logStats, httpCollector, dbMgr, rdb, backupSvc, broker.ActiveConnections)
	startWorker(reporter.StartScheduler)

	store, err := storage.NewLocalDiskStore(cfg.UploadDir)
	if err != nil {
		slog.Error("failed to initialize storage", "err", err)
		os.Exit(1)
	}

	nodeH := node.NewHandler(dbMgr, rdb, broker, node.Options{
		ReleasesDir:    cfg.AgentReleasesDir,
		MaxBinaryMB:    cfg.AgentMaxBinaryMB,
		SigningSecret:  cfg.SigningSecret,
		PublicURL:      cfg.PublicURL,
		AllowedOrigins: cfg.CORSOrigins,
		RequireHTTPS:   cfg.CookieSecure,
	})
	otaSvc := ota.NewService(dbMgr, nodeH, ota.Options{
		DefaultBaseURL:    cfg.UpdateBaseURL,
		AllowInsecureHTTP: cfg.UpdateAllowInsecureHTTP,
		DefaultInterval:   cfg.UpdateCheckInterval,
		MaxBinaryBytes:    cfg.AgentMaxBinaryMB * 1024 * 1024,
	})
	nodeH.WithOTA(otaSvc)
	computeH := compute.NewHandler(dbMgr, nodeH.Hub(), broker, compute.Options{
		PublicURL:     cfg.PublicURL,
		SigningSecret: cfg.SigningSecret,
	})
	computeH.WithReleaseVersionResolver(nodeH.LatestAvailableVersionForTarget)
	nodeH.WithComputeMessageHandler(computeH.HandleAgentMessage)
	nodeH.WithComputeLifecycleHooks(
		func(_ context.Context, nodeID uuid.UUID) {
			go func() {
				dispatchCtx, cancel := context.WithTimeout(workerCtx, 10*time.Second)
				defer cancel()
				if err := computeH.TryDispatchNode(dispatchCtx, nodeID); err != nil {
					slog.Warn("compute dispatch on node online failed", "node_id", nodeID, "err", err)
				}
			}()
		},
		nil,
	)
	startWorker(nodeH.StartSweeper)
	startWorker(nodeH.StartTaskScheduler)
	startWorker(otaSvc.StartScheduler)
	startWorker(computeH.StartScheduler)

	mcpH := mcp.NewHandler(dbMgr, computeH, cfg.SigningSecret, cfg.PublicURL)

	handler := router.NewWithRuntime(cfg, dbMgr, rdb, store, router.RuntimeDeps{
		Sessions:      sessions,
		Broker:        broker,
		Backup:        backupSvc,
		HTTPCollector: httpCollector,
		Reporter:      reporter,
		Nodes:         nodeH,
		Compute:       computeH,
		MCP:           mcpH,
		OTA:           otaSvc,
	})
	srv := &http.Server{
		Addr:              cfg.Addr,
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
		// Streaming compute bundle uploads and agent transfers clear per-request read deadlines
		// via http.NewResponseController(w).SetReadDeadline(time.Time{}) so ReadTimeout does not kill large streams.
		ReadTimeout: 30 * time.Second,
		// WriteTimeout kept 0 so long-lived SSE streams are not terminated prematurely.
		IdleTimeout: 120 * time.Second,
	}

	go func() {
		st := dbMgr.Status()
		slog.Info("infoflow server starting",
			"version", buildinfo.Version,
			"commit", buildinfo.Commit,
			"addr", cfg.Addr,
			"ui_embedded", webui.Embedded && cfg.ServeUI,
			"db_state", st.State,
			"db_active_node", st.ActiveNode,
			"db_secondary_configured", st.Secondary.Configured,
			"redis_mode", rdb.Mode(),
		)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			slog.Error("http server error", "err", err)
			stop()
		}
	}()

	<-ctx.Done()
	slog.Info("shutting down infoflow server")

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		slog.Error("graceful shutdown error", "err", err)
	}

	cancelWorkers()
	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()
	select {
	case <-done:
		slog.Info("all background workers stopped cleanly")
	case <-time.After(15 * time.Second):
		slog.Warn("timed out waiting for background workers to exit")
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

func runDBCLI(args []string) error {
	if len(args) == 0 {
		return errors.New("usage: infoflow db <status|sync>")
	}
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stderr, &slog.HandlerOptions{Level: cfg.LogLevel})))

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()

	mgr, err := newDBManager(ctx, cfg)
	if err != nil {
		return err
	}
	defer mgr.Close()

	switch args[0] {
	case "status":
		return printJSON(mgr.Status())
	case "sync":
		report, err := mgr.SyncStandby(ctx)
		if err != nil {
			return err
		}
		return printJSON(report)
	default:
		return fmt.Errorf("unknown db action %q", args[0])
	}
}

func runBackupCLI(args []string) error {
	if len(args) == 0 {
		return errors.New("usage: infoflow backup <create|list|verify|restore> [flags]")
	}
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stderr, &slog.HandlerOptions{Level: cfg.LogLevel})))

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
	defer cancel()

	switch args[0] {
	case "verify":
		if len(args) < 2 {
			return errors.New("usage: infoflow backup verify <archive.tar.gz>")
		}
		res, err := backup.VerifyArchive(args[1])
		if err != nil {
			return err
		}
		if err := printJSON(res); err != nil {
			return err
		}
		if !res.Valid {
			return errors.New("backup archive verification failed")
		}
		return nil

	case "create":
		fs := flag.NewFlagSet("backup create", flag.ContinueOnError)
		note := fs.String("note", "", "optional note describing this backup")
		includeUploads := fs.Bool("include-uploads", cfg.BackupIncludeUploads, "include uploaded files in archive")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		mgr, err := newDBManager(ctx, cfg)
		if err != nil {
			return err
		}
		defer mgr.Close()
		svc, err := backup.NewService(mgr, backup.Options{
			BackupDir:      cfg.BackupDir,
			UploadDir:      cfg.UploadDir,
			Enabled:        cfg.BackupEnabled,
			RetentionCount: cfg.BackupRetentionCount,
			RetentionDays:  cfg.BackupRetentionDays,
			IncludeUploads: cfg.BackupIncludeUploads,
		})
		if err != nil {
			return err
		}
		rec, err := svc.CreateBackup(ctx, backup.CreateOptions{
			Trigger:        backup.TriggerCLI,
			Note:           *note,
			IncludeUploads: includeUploads,
		})
		if err != nil {
			return err
		}
		return printJSON(rec)

	case "list":
		mgr, err := newDBManager(ctx, cfg)
		if err != nil {
			return err
		}
		defer mgr.Close()
		svc, err := backup.NewService(mgr, backup.Options{BackupDir: cfg.BackupDir, UploadDir: cfg.UploadDir})
		if err != nil {
			return err
		}
		list, err := svc.ListBackups(ctx)
		if err != nil {
			return err
		}
		return printJSON(list)

	case "restore":
		fs := flag.NewFlagSet("backup restore", flag.ContinueOnError)
		yes := fs.Bool("yes", false, "confirm destructive database restore")
		restoreUploads := fs.Bool("restore-uploads", true, "restore uploaded attachments")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		if fs.NArg() < 1 {
			return errors.New("usage: infoflow backup restore [--yes] [--restore-uploads=true|false] <archive.tar.gz>")
		}
		if !*yes {
			return errors.New("refusing to restore without --yes confirmation flag")
		}
		mgr, err := newDBManager(ctx, cfg)
		if err != nil {
			return err
		}
		defer mgr.Close()
		res, err := backup.RestoreArchive(ctx, mgr, cfg.UploadDir, fs.Arg(0), backup.RestoreOptions{
			RestoreUploads: *restoreUploads,
		})
		if err != nil {
			return err
		}
		return printJSON(res)

	default:
		return fmt.Errorf("unknown backup action %q", args[0])
	}
}

func runReportCLI(args []string) error {
	if len(args) == 0 || args[0] != "generate" {
		return errors.New("usage: infoflow report generate [--format json|markdown]")
	}
	fs := flag.NewFlagSet("report generate", flag.ContinueOnError)
	format := fs.String("format", "markdown", "output format (markdown|json)")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}

	cfg, err := config.Load()
	if err != nil {
		return err
	}
	logStats, logHandler, logCloser, err := telemetry.NewMultiHandler(cfg.LogLevel, cfg.LogFile)
	if err != nil {
		return err
	}
	defer func() { _ = logCloser.Close() }()
	slog.SetDefault(slog.New(logHandler))

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	mgr, err := newDBManager(ctx, cfg)
	if err != nil {
		return err
	}
	defer mgr.Close()

	rdb, err := redisx.ConnectOptional(ctx, cfg.RedisURL, redisx.Options{
		HealthInterval:  cfg.RedisHealthInterval,
		CircuitCooldown: cfg.RedisCircuitCooldown,
	})
	if err != nil {
		return err
	}
	defer func() { _ = rdb.Close() }()

	backupSvc, err := backup.NewService(mgr, backup.Options{
		BackupDir:      cfg.BackupDir,
		UploadDir:      cfg.UploadDir,
		Enabled:        cfg.BackupEnabled,
		Interval:       cfg.BackupInterval,
		Jitter:         cfg.BackupJitter,
		RetentionCount: cfg.BackupRetentionCount,
		RetentionDays:  cfg.BackupRetentionDays,
		IncludeUploads: cfg.BackupIncludeUploads,
	})
	if err != nil {
		return err
	}

	reporter := telemetry.NewReporter(telemetry.ReportOptions{
		Enabled:       cfg.ReportEnabled,
		Interval:      cfg.ReportInterval,
		ReportDir:     cfg.ReportDir,
		WebhookURL:    cfg.ReportWebhookURL,
		WebhookSecret: cfg.ReportWebhookSecret,
	}, logStats, telemetry.NewHTTPCollector(time.Duration(cfg.SlowRequestMS)*time.Millisecond), mgr, rdb, backupSvc, nil)

	stored, err := reporter.GenerateAndDispatch(ctx, telemetry.ReportTriggerCLI, false)
	if err != nil {
		return err
	}
	if *format == "json" {
		return printJSON(stored)
	}
	fmt.Print(stored.SummaryMarkdown)
	return nil
}

func printJSON(v any) error {
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}
