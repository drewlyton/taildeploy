// Command taildeploy builds a repository at a ref and publishes it as a node
// on a tailnet. Phase 1 ships the on-demand commands: build, up, down, ls, and
// open.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"time"

	"github.com/drewlyton/taildeploy/internal/build"
	"github.com/drewlyton/taildeploy/internal/config"
	"github.com/drewlyton/taildeploy/internal/deploy"
	"github.com/drewlyton/taildeploy/internal/git"
	"github.com/drewlyton/taildeploy/internal/nodes"
	"github.com/drewlyton/taildeploy/internal/ports"
	"github.com/drewlyton/taildeploy/internal/reconcile"
	"github.com/drewlyton/taildeploy/internal/store"
	"github.com/drewlyton/taildeploy/internal/units"
)

const usageText = `usage: taildeploy [-config path] <command> [args]

commands:
  build <repo> <ref> <dir>    fetch and build a release at <dir>; print its path
  up <repo> [branch] [--name N]  build and deploy; print the public URL
  down <name>                 stop a deployment; its node name is kept
  ls                          list deployments (NAME STATE URL)
  open <name>                 print a deployment's stored URL
  serve                       run the daemon: API + UI on its own node

The config path is taken from -config, else $TAILDEPLOY_CONFIG, else
./taildeploy.toml.
`

func main() {
	if err := run(os.Args[1:], os.Stdout, os.Stderr); err != nil {
		fmt.Fprintf(os.Stderr, "taildeploy: %v\n", err)
		os.Exit(1)
	}
}

func run(args []string, stdout, stderr io.Writer) error {
	cmd, err := parseArgs(args, os.Getenv)
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			fmt.Fprint(stdout, usageText)
			return nil
		}
		fmt.Fprintf(stderr, "%v\n\n%s", err, usageText)
		return err
	}

	switch cmd.verb {
	case "build":
		return runBuild(cmd, stdout, stderr)
	case "up":
		return runUp(cmd, stdout)
	case "down":
		return runDown(cmd, stdout)
	case "ls":
		return runLs(cmd, stdout)
	case "open":
		return runOpen(cmd, stdout)
	case "serve":
		return runServe(cmd, stdout, stderr)
	default:
		return fmt.Errorf("unknown command %q", cmd.verb)
	}
}

// loadConfig loads and validates the config; every command needs it.
func loadConfig(path string) (*config.Config, error) {
	cfg, err := config.Load(path)
	if err != nil {
		return nil, fmt.Errorf("config %s: %w", path, err)
	}
	return cfg, nil
}

// newOrchestrator wires the real systemd- and tailnet-backed managers into the
// reconciler. The seam exists so cmd tests never touch systemd.
func newOrchestrator(cfg *config.Config, st *store.Store, pa *ports.Allocator) *reconcile.Orchestrator {
	um := units.NewSystemd()
	return reconcile.New(reconcile.Options{
		Config:    cfg,
		Store:     st,
		Ports:     pa,
		Units:     um,
		Nodes:     nodes.New(um, 30*time.Second),
		BuildsDir: filepath.Join(cfg.StateDir, "builds"),
		Logf:      log.Printf,
	})
}

// runBuild is the Phase 0 exit criterion: fetch, checkout, and build, then
// print the release directory.
func runBuild(cmd *command, stdout, stderr io.Writer) error {
	ctx := context.Background()
	cfg, err := loadConfig(cmd.configPath)
	if err != nil {
		return err
	}
	repo, ok := cfg.Repo(cmd.repo)
	if !ok {
		return fmt.Errorf("unknown repo %q", cmd.repo)
	}

	// Resolve the ref against the remote and materialize it. There is no
	// mirror: the fetch is exactly this one ref, depth 1, into cmd.dir.
	mirror := git.Mirror{URL: repo.URL}
	resolved, err := mirror.Resolve(ctx, cmd.ref)
	if err != nil {
		return err
	}
	sha, err := git.Materialize(ctx, repo.URL, resolved.Ref, cmd.dir)
	if err != nil {
		return err
	}

	res, err := build.Run(ctx, "", repo.Name, sha, build.Spec{
		Root:    cmd.dir,
		Dir:     cmd.dir,
		Ref:     cmd.ref,
		Before:  repo.Build.Before,
		Command: repo.Build.Command,
		Log:     stderr,
	}, false)
	if err != nil {
		return err
	}

	fmt.Fprintln(stdout, res.Dir)
	return nil
}

// runUp deploys and prints the public URL on stdout. It goes through the one
// creation receiver (deploy.Create) as the API does, so the record carries the
// request's build/run and the reconciler reads it back rather than the config.
func runUp(cmd *command, stdout io.Writer) error {
	ctx := context.Background()
	cfg, err := loadConfig(cmd.configPath)
	if err != nil {
		return err
	}
	if err := defaultPreflight().verify(cfg); err != nil {
		return err
	}

	st, pa, err := openState(cfg)
	if err != nil {
		return err
	}
	rec, err := deploy.New(cfg, st, pa, time.Now).Create(ctx, deploy.Request{
		Repo:   cmd.repo,
		Branch: cmd.ref,
		Name:   cmd.name,
	})
	if err != nil {
		return err
	}
	d, err := newOrchestrator(cfg, st, pa).Up(ctx, rec.Repo, rec.Ref, rec.Name)
	if err != nil {
		return err
	}
	fmt.Fprintln(stdout, d.URL)
	return nil
}

// runDown stops a deployment and prints the node-name reaping note.
func runDown(cmd *command, stdout io.Writer) error {
	ctx := context.Background()
	cfg, err := loadConfig(cmd.configPath)
	if err != nil {
		return err
	}
	// Down deliberately runs no preflight. Stopping units needs systemd, not
	// tssp or Linger: an operator whose tssp is gone must still be able to take
	// a deployment away.
	st, pa, err := openState(cfg)
	if err != nil {
		return err
	}
	if err := newOrchestrator(cfg, st, pa).Down(ctx, cmd.name); err != nil {
		return err
	}
	fmt.Fprintf(stdout, "stopped %s; the node is not logged out, so control holds its name until it reaps the offline node\n", cmd.name)
	return nil
}

func runLs(cmd *command, stdout io.Writer) error {
	cfg, err := loadConfig(cmd.configPath)
	if err != nil {
		return err
	}
	st, err := store.Open(filepath.Join(cfg.StateDir, "deployments"))
	if err != nil {
		return err
	}
	deployments, err := st.List()
	if err != nil {
		return err
	}
	for _, d := range deployments {
		fmt.Fprintf(stdout, "%s\t%s\t%s\n", d.Name, d.State, d.URL)
	}
	return nil
}

func runOpen(cmd *command, stdout io.Writer) error {
	ctx := context.Background()
	cfg, err := loadConfig(cmd.configPath)
	if err != nil {
		return err
	}
	st, err := store.Open(filepath.Join(cfg.StateDir, "deployments"))
	if err != nil {
		return err
	}
	d, err := newOrchestrator(cfg, st, nil).Status(ctx, cmd.name)
	if err != nil {
		return err
	}
	fmt.Fprintln(stdout, d.URL)
	return nil
}

// openState opens the store and the port allocator from the config's state
// directory.
func openState(cfg *config.Config) (*store.Store, *ports.Allocator, error) {
	st, err := store.Open(filepath.Join(cfg.StateDir, "deployments"))
	if err != nil {
		return nil, nil, err
	}
	pa, err := ports.Open(cfg.StateDir)
	if err != nil {
		return nil, nil, err
	}
	return st, pa, nil
}
