// Command taildeploy builds a project's source at a ref and publishes it as a node
// on a tailnet. Phase 1 ships the on-demand commands: build, up, down, resume,
// ls, and open.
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
	"syscall"
	"time"

	"github.com/drewlyton/taildeploy/internal/build"
	"github.com/drewlyton/taildeploy/internal/config"
	"github.com/drewlyton/taildeploy/internal/deploy"
	"github.com/drewlyton/taildeploy/internal/git"
	"github.com/drewlyton/taildeploy/internal/nodes"
	"github.com/drewlyton/taildeploy/internal/ports"
	"github.com/drewlyton/taildeploy/internal/projects"
	"github.com/drewlyton/taildeploy/internal/reconcile"
	"github.com/drewlyton/taildeploy/internal/store"
	"github.com/drewlyton/taildeploy/internal/units"
)

const usageText = `usage: taildeploy [-config path] <command> [args]

commands:
  build <project> <ref> <dir>    fetch and build a release at <dir>; print its path
  up <project> [branch] [--name N] [--temporary|--no-temporary] [--days N]
                              build and deploy; print the public URL
  down <name>                 stop a deployment; its node name is kept
  resume <name>               bring a stopped deployment back up (same URL)
  ls                          list deployments (NAME STATE URL)
  open <name>                 print a deployment's stored URL
  project add <name> <url>    add a project to <state_dir>/projects.json
  project ls                  list projects (NAME URL)
  project rm <name>           remove a project
  service install             write and enable the daemon's systemd user unit
  service uninstall           stop, disable, and remove that unit
  serve                       run the daemon: API + UI on its own node

A deployment's lifetime comes from its project's defaults or the request.
--temporary and --days override the project; --no-temporary overrides a project
that defaults to temporary. --days sets the lifetime in days (default 7). A
temporary deployment is stopped when it expires and is not brought back after a
reboot. Only a non-temporary deployment is recovered on boot.

The config path is taken from -config, else $TAILDEPLOY_CONFIG, else
./taildeploy.toml. The config holds host settings only; projects live in
<state_dir>/projects.json and are managed with the project command.
`

func main() {
	// The daemon and the CLI own the state tree, and the daemon runs the
	// toolchain that fills it. systemd's user manager starts a unit with umask
	// 0002, so without this a daemon installed as one makes its own state
	// directories 0775 and so does every child it runs: `git clone` creates a
	// checkout's leading directories 0777 &^ umask, node_modules likewise. A
	// directory another account can write is not a home for state — and a
	// build's TMPDIR lives under it, which is a failure mode with nothing in it
	// about permissions (see fsutil.MkdirAll). Ask for the mode explicitly
	// rather than inherit whatever started this process.
	syscall.Umask(0o022)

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
	case "resume":
		return runResume(cmd, stdout)
	case "ls":
		return runLs(cmd, stdout)
	case "open":
		return runOpen(cmd, stdout)
	case "project":
		return runProject(cmd, stdout)
	case "service":
		return runService(cmd, stdout)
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

// newManagers wires the real systemd- and tailnet-backed seams. serve builds
// them once and reuses the node manager for its own UI node, so the two must
// come from the same place.
func newManagers() (units.Manager, nodes.Manager) {
	um := units.NewSystemd()
	return um, nodes.New(um, nodeReadyTimeout)
}

// nodeReadyTimeout is how long a node unit is given to report its "ready: "
// line before the start is failed.
const nodeReadyTimeout = 30 * time.Second

// orchestratorWith assembles the reconciler from its seams. onTransition is
// nil for the one-shot CLI (nothing subscribes) and the event hub for serve.
func orchestratorWith(cfg *config.Config, st *store.Store, pa *ports.Allocator, rs *projects.Store, um units.Manager, nm nodes.Manager, onTransition func(store.Deployment)) *reconcile.Orchestrator {
	return reconcile.New(reconcile.Options{
		Config:       cfg,
		Store:        st,
		Ports:        pa,
		Projects:     rs,
		Units:        um,
		Nodes:        nm,
		Logf:         log.Printf,
		OnTransition: onTransition,
	})
}

// newOrchestrator builds the reconciler with fresh real seams for a one-shot
// CLI command. The seam exists so cmd tests never touch systemd.
func newOrchestrator(cfg *config.Config, rs *projects.Store, st *store.Store, pa *ports.Allocator) *reconcile.Orchestrator {
	um, nm := newManagers()
	return orchestratorWith(cfg, st, pa, rs, um, nm, nil)
}

// runBuild is the Phase 0 exit criterion: fetch, checkout, and build, then
// print the release directory.
func runBuild(cmd *command, stdout, stderr io.Writer) error {
	ctx := context.Background()
	cfg, err := loadConfig(cmd.configPath)
	if err != nil {
		return err
	}
	rs, err := projects.Open(cfg.StateDir)
	if err != nil {
		return err
	}
	project, ok := rs.Get(cmd.project)
	if !ok {
		return fmt.Errorf("unknown project %q", cmd.project)
	}

	// Resolve the ref against the remote and materialize it. There is no
	// mirror: the fetch is exactly this one ref, depth 1, into cmd.dir.
	remote := git.Remote{URL: project.URL}
	resolved, err := remote.Resolve(ctx, cmd.ref)
	if err != nil {
		return err
	}
	sha, err := git.Materialize(ctx, project.URL, resolved.Ref, cmd.dir)
	if err != nil {
		return err
	}

	effBuild := project.EffectiveBuild()
	res, err := build.Run(ctx, "", project.Name, sha, build.Spec{
		Root:    cmd.dir,
		Dir:     cmd.dir,
		Ref:     cmd.ref,
		Before:  effBuild.Before,
		Command: effBuild.Command,
		Log:     stderr,
	}, false)
	if err != nil {
		return err
	}

	fmt.Fprintln(stdout, res.Dir)
	return nil
}

// runUp deploys and prints the public URL on stdout. It goes through the one
// creation receiver (deploy.Create) as the API does, so the record carries its
// project URL and effective build/run and the reconciler reads them back rather
// than resolving the project again.
func runUp(cmd *command, stdout io.Writer) error {
	ctx := context.Background()
	cfg, err := loadConfig(cmd.configPath)
	if err != nil {
		return err
	}
	if err := defaultPreflight().verify(cfg); err != nil {
		return err
	}

	st, pa, rs, err := openState(cfg)
	if err != nil {
		return err
	}
	rec, err := deploy.New(cfg, rs, st, pa, time.Now).Create(ctx, deploy.Request{
		Project:   cmd.project,
		Branch:    cmd.ref,
		Name:      cmd.name,
		Temporary: cmd.temporaryOverride(),
		TTLDays:   cmd.days,
	})
	if err != nil {
		return err
	}
	d, err := newOrchestrator(cfg, rs, st, pa).Up(ctx, rec.Project, rec.Ref, rec.Name)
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
	st, pa, rs, err := openState(cfg)
	if err != nil {
		return err
	}
	if err := newOrchestrator(cfg, rs, st, pa).Down(ctx, cmd.name); err != nil {
		return err
	}
	fmt.Fprintf(stdout, "stopped %s; the node is not logged out, so control holds its name until it reaps the offline node\n", cmd.name)
	return nil
}

// runResume brings a deliberately stopped deployment back up, reusing its
// stored node, URL, and port block. It is the explicit revival the API's
// resume endpoint and the UI's Resume button perform: BeginResume claims the
// stopped record (the one write that may leave stopped) and Resume converges
// it, printing the public URL.
func runResume(cmd *command, stdout io.Writer) error {
	ctx := context.Background()
	cfg, err := loadConfig(cmd.configPath)
	if err != nil {
		return err
	}
	// Starting the node again needs tssp and Linger, exactly as up does.
	if err := defaultPreflight().verify(cfg); err != nil {
		return err
	}
	st, pa, rs, err := openState(cfg)
	if err != nil {
		return err
	}
	orch := newOrchestrator(cfg, rs, st, pa)
	if _, err := orch.BeginResume(cmd.name); err != nil {
		if errors.Is(err, reconcile.ErrNotStopped) {
			return fmt.Errorf("%s is not stopped; only a stopped deployment can be resumed", cmd.name)
		}
		return err
	}
	d, err := orch.Resume(ctx, cmd.name)
	if err != nil {
		return err
	}
	fmt.Fprintln(stdout, d.URL)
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
	rs, err := projects.Open(cfg.StateDir)
	if err != nil {
		return err
	}
	d, err := newOrchestrator(cfg, rs, st, nil).Status(ctx, cmd.name)
	if err != nil {
		return err
	}
	fmt.Fprintln(stdout, d.URL)
	return nil
}

// openState opens the store, the port allocator, and the project list from the
// config's state directory.
func openState(cfg *config.Config) (*store.Store, *ports.Allocator, *projects.Store, error) {
	st, err := store.Open(filepath.Join(cfg.StateDir, "deployments"))
	if err != nil {
		return nil, nil, nil, err
	}
	pa, err := ports.Open(cfg.StateDir)
	if err != nil {
		return nil, nil, nil, err
	}
	rs, err := projects.Open(cfg.StateDir)
	if err != nil {
		return nil, nil, nil, err
	}
	return st, pa, rs, nil
}

// runProject manages <state_dir>/projects.json: `project add <name> <url>`, `project ls`,
// and `project rm <name>`. Per-project build/run overrides are edited in the file.
func runProject(cmd *command, stdout io.Writer) error {
	cfg, err := loadConfig(cmd.configPath)
	if err != nil {
		return err
	}
	rs, err := projects.Open(cfg.StateDir)
	if err != nil {
		return err
	}

	switch cmd.projectSub {
	case "add":
		if err := rs.Add(projects.Project{Name: cmd.projectName, URL: cmd.repoURL}); err != nil {
			return err
		}
		fmt.Fprintf(stdout, "added %s\n", cmd.projectName)
	case "ls":
		list, err := rs.List()
		if err != nil {
			return err
		}
		for _, r := range list {
			fmt.Fprintf(stdout, "%s\t%s\n", r.Name, r.URL)
		}
	case "rm":
		if err := rs.Remove(cmd.projectName); err != nil {
			return err
		}
		fmt.Fprintf(stdout, "removed %s\n", cmd.projectName)
	default:
		return fmt.Errorf("unknown project subcommand %q", cmd.projectSub)
	}
	return nil
}
