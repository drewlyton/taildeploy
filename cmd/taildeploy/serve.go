package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/drewlyton/taildeploy/internal/api"
	"github.com/drewlyton/taildeploy/internal/config"
	"github.com/drewlyton/taildeploy/internal/events"
	"github.com/drewlyton/taildeploy/internal/jobs"
	"github.com/drewlyton/taildeploy/internal/nodes"
	"github.com/drewlyton/taildeploy/internal/reconcile"
	"github.com/drewlyton/taildeploy/internal/store"
	"github.com/drewlyton/taildeploy/internal/web"
)

// uiNodeSpec assembles the daemon's own node description from config
// (docs/12 §3). The daemon's node obeys the same rule as every deployment: it
// is a tssp unit fronting the loopback port the daemon listens on, started
// through internal/nodes — there is no second node path.
func uiNodeSpec(cfg *config.Config) nodes.Spec {
	return nodes.Spec{
		Deployment:  "ui",
		Name:        cfg.UIName,
		Port:        cfg.HTTPPort,
		StateDir:    filepath.Join(cfg.StateDir, "nodes", "ui"),
		AuthKeyFile: cfg.AuthKeyFile,
		Tag:         cfg.Tag,
		Identity:    cfg.Identity,
		Ephemeral:   false,
	}
}

// sweepLoop runs the release garbage collector every interval until ctx is
// done. The collector holds the global build lock, so a tick that lands during
// a build waits for it rather than racing it.
func sweepLoop(ctx context.Context, orch *reconcile.Orchestrator, interval time.Duration) {
	if interval <= 0 {
		interval = time.Hour
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if _, err := orch.SweepReleases(ctx); err != nil {
				log.Printf("taildeploy: gc: %v", err)
			}
		}
	}
}

// buildMux routes /api/* to apiHandler (strip-prefixed) and everything else to
// web.New(). The "/api/" pattern carries a trailing slash so a bare "/api"
// still routes to the API, and web's own APIPrefix guard then never sees API
// paths.
func buildMux(apiHandler http.Handler) http.Handler {
	mux := http.NewServeMux()
	mux.Handle("/api/", http.StripPrefix("/api", apiHandler))
	mux.Handle("/", web.New())
	return mux
}

// runServe runs the daemon: it starts the daemon's own node, serves the API
// and UI, and shuts down gracefully on SIGINT/SIGTERM.
func runServe(cmd *command, stdout, stderr io.Writer) error {
	_ = stderr // runServe reports via its return value; main prints it.
	cfg, err := loadConfig(cmd.configPath)
	if err != nil {
		return err
	}
	// Refuse rather than half-start: the same preflight as up, because a node
	// fronting a daemon is no good without Linger, tssp, and a writable node
	// state dir.
	if err := defaultPreflight().verify(cfg); err != nil {
		return err
	}

	st, pa, rs, err := openState(cfg)
	if err != nil {
		return err
	}

	um, nm := newManagers()

	hub := events.NewHub()
	defer hub.Close()

	orch := orchestratorWith(cfg, st, pa, rs, um, nm, func(d store.Deployment) {
		hub.Transition(d.Name, string(d.State), d.URL, d.Commit, d.UpdatedAt)
	})

	jr := jobs.New()
	apiObj, err := api.New(api.Options{
		Config:   cfg,
		Store:    st,
		Ports:    pa,
		Projects: rs,
		Orch:     orch,
		Units:    um,
		Hub:      hub,
		Jobs:     jr,
		Logf:     log.Printf,
	})
	if err != nil {
		return err
	}

	// Start the daemon's own node FIRST, exactly as a deployment would, and
	// refuse if it fails: a bad or expired auth key must never half-start a
	// daemon. The URL is read from the node and never computed.
	spec := uiNodeSpec(cfg)
	ready, err := nm.Up(context.Background(), spec)
	if err != nil {
		return err
	}
	if err := nodes.CheckTag(cfg.Tag, ready.Tags); err != nil {
		return err
	}
	log.Printf("taildeploy: ui at %s", ready.URL)
	fmt.Fprintf(stdout, "%s\n", ready.URL)

	srv := &http.Server{Addr: cfg.Listen, Handler: buildMux(apiObj.Handler())}

	// Graceful shutdown (docs/12 §6): drain in-flight requests and stop the
	// daemon's own node unit so the tailnet does not hold a stale entry
	// fronting a dead port. Deployments are left alone — they are their own
	// units. On a SIGKILL the UI node keeps running (its own unit) fronting a
	// dead port; graceful shutdown is what stops it.
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(sigCh)

	// Crash recovery (docs/07 invariant 7) runs before the daemon accepts
	// traffic: mark stale in-flight records stopped, and start what should be
	// running, reading project/ref/build/run from the records themselves. It is
	// logged and continues past a single deployment's failure.
	runCtx, cancelRun := context.WithCancel(context.Background())
	defer cancelRun()

	// Reclaim what the previous shutdown leaked — an interrupted build's scratch
	// and half-built releases — before recovery starts new builds that need the
	// space. It is not fatal: a collector that cannot run must not stop the
	// daemon from recovering.
	if cfg.GC.Enabled {
		if _, err := orch.SweepReleases(runCtx); err != nil {
			log.Printf("taildeploy: gc: %v", err)
		}
	}

	log.Printf("taildeploy: recovering deployments")
	if err := orch.Recover(runCtx); err != nil {
		_ = nm.Down(context.Background(), spec)
		return err
	}

	errCh := make(chan error, 1)
	go func() { errCh <- srv.ListenAndServe() }()

	// The poll loop is the reconciler's other half: convergence from what is
	// true, not from events. It shares the API's per-name job runner, so a poll
	// converge and an API action never overlap on one deployment.
	loop := reconcile.NewLoop(reconcile.LoopOptions{
		Store:     st,
		Converger: orch,
		Runner:    jr,
		Interval:  cfg.PollInterval,
		Logf:      log.Printf,
	})
	go loop.Run(runCtx)

	// The garbage collector is box-wide, not per deployment, so it runs on its
	// own slow ticker rather than in the poll loop.
	if cfg.GC.Enabled {
		go sweepLoop(runCtx, orch, cfg.GC.Interval)
	}

	select {
	case <-sigCh:
		// Stop the poll loop before draining so no new converge starts, then
		// close the hub: an idle /api/events or streaming-log client never
		// becomes idle on its own, and closing the hub is what lets the SSE
		// handler fall out of its loop (docs/12 §6). Close is idempotent, so the
		// deferred Close below is harmless.
		cancelRun()
		hub.Close()
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = srv.Shutdown(ctx)
		_ = nm.Down(context.Background(), spec)
		return nil
	case err := <-errCh:
		if !errors.Is(err, http.ErrServerClosed) {
			_ = nm.Down(context.Background(), spec)
			return err
		}
		return nil
	}
}
