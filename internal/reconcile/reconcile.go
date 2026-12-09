// Package reconcile joins the leaf packages into the one behaviour the CLI
// exercises: reconcile a repository and ref into a live deployment.
//
// It is the first layer that knows about config shape. Everything below it
// takes plain structs; everything above it (cmd/taildeploy) only supplies the
// configuration, the store, the allocator, and the two injectable seams
// (units.Manager and nodes.Manager). That is what lets this layer be driven
// entirely by fakes in tests — no systemd and no tailnet are needed.
//
// The startup order is load-bearing (docs/03-runtime.md) and is reproduced
// here with the build in front, so a failed build never leaves a half-started
// deployment:
//
//	resolve repo → derive name → reuse existing URL if the node is
//	active → resolve the commit → build if absent → allocate the
//	port block → start the node and read its URL → write starting → start the
//	app → probe readiness → write live.
package reconcile

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/drewlyton/taildeploy/internal/build"
	"github.com/drewlyton/taildeploy/internal/config"
	"github.com/drewlyton/taildeploy/internal/git"
	"github.com/drewlyton/taildeploy/internal/naming"
	"github.com/drewlyton/taildeploy/internal/nodes"
	"github.com/drewlyton/taildeploy/internal/ports"
	"github.com/drewlyton/taildeploy/internal/repos"
	"github.com/drewlyton/taildeploy/internal/spec"
	"github.com/drewlyton/taildeploy/internal/store"
	"github.com/drewlyton/taildeploy/internal/units"
)

// errConcurrentStop reports that a down landed while an up was in flight and
// won: the record became stopped (terminal) while this up was building it, and
// a deliberate stop is never revived (docs/07 invariant 2).
var errConcurrentStop = errors.New("reconcile: deployment was stopped by a concurrent down")

// Options is everything the orchestrator needs besides the repository itself.
// Units and Nodes are the injectable seams; Config is the only place this
// package accepts anything config-shaped, and Repos is the repos.json lookup
// used when a record does not carry its own URL.
type Options struct {
	Config    *config.Config
	Store     *store.Store
	Ports     *ports.Allocator
	Repos     *repos.Store
	Units     units.Manager
	Nodes     nodes.Manager
	BuildsDir string
	Logf      func(format string, a ...any)
	// Now is the clock the TTL logic reads. It defaults to time.Now; tests pin
	// it so an expiry is deterministic.
	Now func() time.Time

	// OnTransition, when non-nil, is called exactly once after every
	// successful state write with the record that was written. The API wires
	// it to its event hub; reconcile itself knows nothing about events.
	OnTransition func(d store.Deployment)
}

// Orchestrator turns a repo, ref, and name into a live deployment and back
// into a stopped one. The zero value is not usable; obtain one with New.
type Orchestrator struct {
	cfg          *config.Config
	store        *store.Store
	ports        *ports.Allocator
	repos        *repos.Store
	units        units.Manager
	nodes        nodes.Manager
	buildsDir    string
	logf         func(format string, a ...any)
	onTransition func(d store.Deployment)
	now          func() time.Time

	// buildMu serializes builds across every deployment: docs/07's "one build
	// at a time", so a push storm that moves many refs on one poll tick cannot
	// saturate the box. It covers the build only, not the swap.
	buildMu sync.Mutex

	// readinessTimeout is how long Up waits for the application to answer on
	// its port. It is a field so tests can pin the "still running but never
	// listens" case without waiting the real 30s; production always uses the
	// default.
	readinessTimeout time.Duration
}

// defaultReadinessTimeout is how long Up waits for a freshly started
// application to answer before recording failure.
const defaultReadinessTimeout = 30 * time.Second

// startupJournalLines and startupJournalLineMax bound the journal tail carried
// in a startup-failure message: a handful of lines, each truncated, so a chatty
// application cannot blow up the record.
const (
	startupJournalLines   = 10
	startupJournalLineMax = 500
)

// New builds an Orchestrator. BuildsDir defaults to <StateDir>/builds and Logf
// defaults to a no-op, so tests never need to supply them.
func New(o Options) *Orchestrator {
	buildsDir := o.BuildsDir
	if buildsDir == "" {
		buildsDir = filepath.Join(o.Config.StateDir, "builds")
	}
	logf := o.Logf
	if logf == nil {
		logf = func(string, ...any) {}
	}
	now := o.Now
	if now == nil {
		now = time.Now
	}
	return &Orchestrator{
		cfg:              o.Config,
		store:            o.Store,
		ports:            o.Ports,
		repos:            o.Repos,
		units:            o.Units,
		nodes:            o.Nodes,
		buildsDir:        buildsDir,
		logf:             logf,
		onTransition:     o.OnTransition,
		now:              now,
		readinessTimeout: defaultReadinessTimeout,
	}
}

// Up resolves repoName and ref, builds the commit if it is not already built,
// and brings up the application behind a tssp node, returning the live
// deployment record. name may be empty, in which case naming.NodeName derives
// it. repoName is resolved against repos.json; a create must name a known repo.
func (o *Orchestrator) Up(ctx context.Context, repoName, ref, name string) (store.Deployment, error) {
	repo, ok := o.repos.Get(repoName)
	if !ok {
		return store.Deployment{}, fmt.Errorf("reconcile: unknown repo %q", repoName)
	}
	return o.up(ctx, repo, ref, name, upRequest{})
}

// upRequest controls one "make it live" operation. The zero value is a normal
// create or converge: rebuild only when the release is missing, and never leave
// a stopped record. forceBuild is set by Redeploy.
//
// reviveFrom anchors a deliberate revival to a specific stopped record: when it
// is non-zero, a stopped record may be left only if its UpdatedAt still equals
// it, so a stop that lands *after* the caller observed the record still wins.
// Resume sets it from the record it read (or the reservation the API wrote);
// every other caller leaves it zero and can never leave a stop.
type upRequest struct {
	forceBuild bool
	reviveFrom time.Time
}

// repoFor returns the repo a record belongs to. The record's own URL wins, so
// a repo removed from repos.json can still be built and redeployed; repos.json
// is consulted only for a record that predates the persisted URL.
func (o *Orchestrator) repoFor(d store.Deployment) (repos.Repo, bool) {
	if d.RepoURL != "" {
		return repos.Repo{Name: d.Repo, URL: d.RepoURL}, true
	}
	if o.repos == nil {
		return repos.Repo{}, false
	}
	return o.repos.Get(d.Repo)
}

// up is the one code path that makes a deployment live: it resolves the name,
// builds the commit (freshly, or in place over an existing .built marker when
// forceBuild is set), starts the node, and brings the application up behind it.
//
// A record found already stopped is never revived: a deliberate stop must win
// even if it lands in the window between a caller's decision and this call, so
// a stop is never treated as an invitation to redeploy (docs/07 invariant 2).
// `Resume` is the one caller that sets req.revive, and it is the deliberate
// revival: a converge, a poll, and a recovery all leave a stop alone.
func (o *Orchestrator) up(ctx context.Context, repo repos.Repo, ref, name string, req upRequest) (store.Deployment, error) {
	name, err := o.resolveName(repo, ref, name)
	if err != nil {
		return store.Deployment{}, err
	}

	// Step 2: if a record exists, its build and run — captured at creation, from
	// repos.json and the request — are authoritative, and the repo's values are
	// only a fallback for a record that predates them. Its port block and node
	// state dir are reused on principle (both are derived from name), and its
	// stored URL is reused when the node is still active. The URL is only ever
	// read, never recomputed.
	prev, prevErr := o.store.Get(name)
	var existing *store.Deployment
	switch {
	case prevErr == nil:
		existing = &prev
	case errors.Is(prevErr, store.ErrNotFound):
		existing = nil
	default:
		return store.Deployment{}, fmt.Errorf("reconcile: read deployment %q: %w", name, prevErr)
	}

	effBuild, effRun, ephemeral := effective(repo, o.cfg.Defaults.Build, o.cfg.Defaults.Run, existing)

	// Step 3: resolve the ref against the remote. There is no local mirror:
	// Resolve is a plain ls-remote, and the exact ref it matched is carried
	// forward so the build can fetch precisely that one.
	o.logf("reconcile: %s: resolving %s for %s", name, ref, repo.URL)
	remote := git.Remote{URL: repo.URL}
	desired, err := remote.Resolve(ctx, ref)
	if err != nil {
		// A record that is being brought up — a create, a redeploy, a resume —
		// is honestly failed rather than left stuck "building". A live or failed
		// record keeps its state: a transient remote error must not degrade a
		// working deployment, and the poll retries it.
		if existing != nil && (existing.State == store.StateLive || existing.State == store.StateFailed) {
			return store.Deployment{}, err
		}
		commit := ""
		if existing != nil {
			commit = existing.Commit
		}
		return store.Deployment{}, o.markFailed(ctx, name, repo, ref, commit, nil, existing != nil, err)
	}
	if desired.SHA == "" {
		return store.Deployment{}, fmt.Errorf("reconcile: repo %q ref %q resolved to an empty commit", repo.Name, ref)
	}
	// commit keys the release directory; built is the sha the record says was
	// built. They differ only when the ref moved between Resolve and the fetch,
	// in which case the fetch wins and the record carries what was really
	// checked out (docs/09 "Fetch one ref, shallow; no mirror").
	commit := desired.SHA
	built := commit

	// Step 4: build before swap. A build failure marks the deployment failed
	// and returns — nothing is started, and any running release is left alone.
	//
	// A fresh or forced build streams its output to
	// <buildsDir>/<repo>/<commit>/build.log (created or truncated), which the
	// API tails. When an existing .built marker is reused the file is left
	// untouched.
	marker := build.Exists(o.buildsDir, repo.Name, commit)
	if !marker || req.forceBuild {
		o.logf("reconcile: %s: building %s@%s", name, repo.Name, commit)
		srcDir := filepath.Join(o.buildsDir, repo.Name, commit, "src")
		// One build at a time across every deployment: a push storm that moves
		// many refs on one poll tick must not saturate the box. The lock covers
		// the build; the swap below is not serialized by it. buildRelease
		// re-checks the marker under the lock, so two deployments of the same
		// repo and commit do not both materialize and build.
		var actual string
		buildErr := func() error {
			o.buildMu.Lock()
			defer o.buildMu.Unlock()
			var err error
			actual, err = o.buildRelease(ctx, repo.URL, repo.Name, ref, desired, srcDir, effBuild, marker, req.forceBuild)
			return err
		}()
		if buildErr != nil {
			return store.Deployment{}, o.markFailed(ctx, name, repo, ref, commit, nil, existing != nil, buildErr)
		}
		built = actual
	}

	// The release's build time, read from its meta.json rather than taken from
	// the clock: this call may have built it, or may have reused a release an
	// earlier deployment built. Reading it keeps a reused release's timestamp
	// honest instead of resetting it on every swap.
	builtAt := time.Now()
	if meta, ok := build.MetaFor(o.buildsDir, repo.Name, built); ok && !meta.FinishedAt.IsZero() {
		builtAt = meta.FinishedAt
	}

	// Step 5: allocate or reuse the stable port block.
	block, err := o.ports.Block(name, effRun.Ports)
	if err != nil {
		return store.Deployment{}, err
	}
	if len(block) == 0 {
		return store.Deployment{}, fmt.Errorf("reconcile: port block for %q is empty", name)
	}

	// Step 6: start the node only when it is not already active with a known
	// stored URL. Read the URL (and applied tags) back, never predict them.
	//
	// nodeStarted marks that this call put a node unit in motion, so a later
	// failure tears it down again. A node that was already serving a release is
	// left alone.
	spec := o.nodeSpec(name, block[0], ephemeral)
	url := ""
	nodeStarted := false
	// appliedTags are the tags the node reported: from Up when this call
	// started it, or read back from the running node's journal when it was
	// reused. They are what the record keeps when no tag is configured.
	var appliedTags []string
	if existing != nil && existing.URL != "" {
		if active, aerr := o.nodes.Active(ctx, spec); aerr == nil && active {
			url = existing.URL
			if tags, terr := o.nodes.Tags(ctx, spec); terr == nil {
				appliedTags = tags
			}
			o.logf("reconcile: %s: reusing active node URL %s", name, url)
		}
	}
	if url == "" {
		nodeStarted = true
		ready, err := o.nodes.Up(ctx, spec)
		if err != nil {
			return store.Deployment{}, o.fail(ctx, name, spec, nodeStarted, repo, ref, built, block, existing != nil, err)
		}
		if err := nodes.CheckTag(o.cfg.Tag, ready.Tags); err != nil {
			return store.Deployment{}, o.fail(ctx, name, spec, nodeStarted, repo, ref, built, block, existing != nil, err)
		}
		if ready.URL == "" {
			err := fmt.Errorf("reconcile: node %q reported an empty URL", name)
			return store.Deployment{}, o.fail(ctx, name, spec, nodeStarted, repo, ref, built, block, existing != nil, err)
		}
		url = ready.URL
		appliedTags = ready.Tags
	}

	// Step 7: write starting. On a fresh deployment there is no record, so it
	// is created; otherwise the record is updated in place (force because an
	// explicit `up` redeploys over failed/stopped, which is what makes
	// down-then-up reuse work).
	now := o.now()
	// A record that is stopped when the write runs is a concurrent down that won
	// the race: a deliberate stop is authoritative and never reversed by an
	// in-flight build (docs/07 invariant 2). Resume may leave the one stopped
	// record it observed (identified by UpdatedAt), but a stop that landed since
	// that observation is a different version and wins.
	setStarting := func(cur *store.Deployment) error {
		if cur.State == store.StateStopped && (req.reviveFrom.IsZero() || !cur.UpdatedAt.Equal(req.reviveFrom)) {
			return errConcurrentStop
		}
		cur.Repo = repo.Name
		cur.RepoURL = repo.URL
		cur.Ref = ref
		cur.Commit = built
		cur.State = store.StateStarting
		cur.Build = effBuild
		cur.Run = effRun
		cur.Ephemeral = ephemeral
		cur.URL = url
		cur.Ports = block
		cur.Tag = recordTag(o.cfg.Tag, appliedTags, cur.Tag)
		cur.Error = ""
		cur.UpdatedAt = now
		// A temporary deployment gets a fresh window only when this start is
		// deliberate — a resume, or a manual redeploy — and its deadline has
		// already passed. An automatic poll rebuild does not extend the
		// deadline, so a build that crosses it is reaped on the next tick rather
		// than silently renewed.
		deliberate := !req.reviveFrom.IsZero() || req.forceBuild
		if cur.Temporary && deliberate && (cur.ExpiresAt.IsZero() || !cur.ExpiresAt.After(now)) {
			days := cur.TTLDays
			if days <= 0 {
				days = store.DefaultTTLDays
			}
			cur.ExpiresAt = now.AddDate(0, 0, days)
		}
		return nil
	}
	// force permits leaving a state this Up found terminal (retrying a failed
	// record); the in-fn guard above is what keeps a concurrent down
	// authoritative even against that force.
	force := existing != nil && existing.State.Terminal()
	if existing == nil {
		d := store.Deployment{Name: name, CreatedAt: now}
		if err := setStarting(&d); err != nil {
			return store.Deployment{}, err
		}
		if err := o.store.Put(d); err != nil {
			return store.Deployment{}, fmt.Errorf("reconcile: create deployment %q: %w", name, err)
		}
		o.emit(d)
	} else {
		starting, err := o.store.Update(name, force, setStarting)
		if err != nil {
			if errors.Is(err, errConcurrentStop) {
				// A concurrent down won the race. Tear down only what this call
				// started (the node) and leave the record stopped: a deliberate stop
				// is not relabelled a failure.
				if nodeStarted {
					_ = o.nodes.Down(ctx, spec)
				}
				return store.Deployment{}, fmt.Errorf("deployment %q: %w", name, errConcurrentStop)
			}
			return store.Deployment{}, o.fail(ctx, name, spec, nodeStarted, repo, ref, built, block, existing != nil, fmt.Errorf("write %q starting: %w", name, err))
		}
		o.emit(starting)
	}

	// Step 8: start the application on the same ports, with the node's URL in
	// its environment.
	if err := o.runApp(ctx, repo, effRun, name, commit, block, url); err != nil {
		return store.Deployment{}, o.fail(ctx, name, spec, nodeStarted, repo, ref, built, block, existing != nil, err)
	}

	// Step 9: probe readiness. A failure from here tears the deployment down
	// again and marks it failed. If the application unit stops during startup,
	// stop waiting at once: a process that is gone will never answer, and
	// polling out the timeout would report only the connection-refused symptom.
	// Capture the unit's journal before fail() tears it down — that is the one
	// moment its cause is guaranteed to be readable — and record that instead.
	appUnit := units.AppUnitName(name)
	probeErr := units.ProbeWhile(ctx, block[0], effRun.Health, o.readinessTimeout, func(pctx context.Context) (bool, error) {
		return o.units.Active(pctx, appUnit)
	})
	if probeErr != nil {
		if errors.Is(probeErr, units.ErrUnitNotRunning) {
			probeErr = o.appStartupFailure(ctx, appUnit, probeErr)
		}
		return store.Deployment{}, o.fail(ctx, name, spec, nodeStarted, repo, ref, built, block, existing != nil, probeErr)
	}

	// Step 9b: the application has answered, so its listening sockets have
	// settled. A socket inside another deployment's block, or one outside this
	// deployment's block and outside the kernel's ephemeral range, is never
	// legitimate — nothing could have allocated it — so the deployment fails.
	// Any other outside socket, an OS-assigned ephemeral port in particular, is
	// normal for many applications and is only logged.
	if err := o.assertListenersInBlock(ctx, name, appUnit, block); err != nil {
		return store.Deployment{}, o.fail(ctx, name, spec, nodeStarted, repo, ref, built, block, existing != nil, err)
	}

	// Step 10: live.
	liveNow := time.Now()
	live, err := o.store.Update(name, false, func(cur *store.Deployment) error {
		cur.State = store.StateLive
		cur.Error = ""
		cur.UpdatedAt = liveNow
		cur.BuiltAt = builtAt
		return nil
	})
	if err != nil {
		return store.Deployment{}, o.fail(ctx, name, spec, nodeStarted, repo, ref, built, block, existing != nil, err)
	}
	o.emit(live)
	o.logf("reconcile: %s: live at %s", name, live.URL)
	return live, nil
}

// recordTag is the tag a deployment record keeps. A configured tag is the
// operator's declared intent and CheckTag has already proved the node carries
// it. With none configured, the tags the node actually reported are kept, so a
// key that carries a tag is shown honestly rather than as an empty field
// (docs/00, "the record stores the configured tag"). fallback is the record's
// current value, preserved when neither is known — a reused node the read could
// not reach, or a failure before the node started.
func recordTag(configured string, applied []string, fallback string) string {
	if configured != "" {
		return configured
	}
	if len(applied) > 0 {
		return strings.Join(applied, ",")
	}
	return fallback
}

// Down stops the application unit then the node unit and writes stopped. The
// record, the port block, and the node state dir are all kept, so a later Up
// reuses the URL. Down on a missing record is store.ErrNotFound; Down on an
// already-stopped record succeeds.
func (o *Orchestrator) Down(ctx context.Context, name string) error {
	rec, err := o.store.Get(name)
	if err != nil {
		return fmt.Errorf("reconcile: down %q: %w", name, err)
	}
	if rec.State == store.StateStopped {
		return nil
	}

	if err := o.units.Stop(ctx, units.AppUnitName(name)); err != nil {
		return fmt.Errorf("reconcile: stop app for %q: %w", name, err)
	}
	if err := o.nodes.Down(ctx, nodes.Spec{Deployment: name, Name: name}); err != nil {
		return fmt.Errorf("reconcile: stop node for %q: %w", name, err)
	}

	stopped, err := o.store.Update(name, false, func(cur *store.Deployment) error {
		cur.State = store.StateStopped
		cur.Error = ""
		cur.UpdatedAt = time.Now()
		return nil
	})
	if err != nil {
		return fmt.Errorf("reconcile: write %q stopped: %w", name, err)
	}
	o.emit(stopped)
	return nil
}

// Status returns the stored record for name.
func (o *Orchestrator) Status(ctx context.Context, name string) (store.Deployment, error) {
	d, err := o.store.Get(name)
	if err != nil {
		return store.Deployment{}, fmt.Errorf("reconcile: status %q: %w", name, err)
	}
	return d, nil
}

// Restart restarts a live process deployment's application unit. It never
// writes state and never emits a transition: the deployment stays live and the
// record is returned unchanged.
func (o *Orchestrator) Restart(ctx context.Context, name string) (store.Deployment, error) {
	rec, err := o.store.Get(name)
	if err != nil {
		return store.Deployment{}, fmt.Errorf("reconcile: restart %q: %w", name, err)
	}
	if rec.State != store.StateLive {
		return store.Deployment{}, fmt.Errorf("reconcile: restart %q: state %q is not %q", name, rec.State, store.StateLive)
	}
	unit := units.AppUnitName(name)
	if err := o.units.Restart(ctx, unit); err != nil {
		return store.Deployment{}, fmt.Errorf("reconcile: restart app for %q: %w", name, err)
	}
	return rec, nil
}

// Redeploy rebuilds the current commit in place and swaps the application,
// reusing the node and its URL. It refuses a deployment that does not exist or
// is stopped. The building state is legal here because the API sets it to
// building before dispatching the async job; the API's handler atomically
// guards the conflicting states (building/starting/stopped) with a 409 before it
// ever sets building, so a stopped record never reaches this.
func (o *Orchestrator) Redeploy(ctx context.Context, name string) (store.Deployment, error) {
	rec, err := o.store.Get(name)
	if err != nil {
		return store.Deployment{}, fmt.Errorf("reconcile: redeploy %q: %w", name, err)
	}
	if rec.State == store.StateStopped {
		return store.Deployment{}, fmt.Errorf("reconcile: redeploy %q: state %q is not redeployable", name, rec.State)
	}
	repo, ok := o.repoFor(rec)
	if !ok {
		return store.Deployment{}, fmt.Errorf("reconcile: redeploy %q: unknown repo %q and no recorded URL", name, rec.Repo)
	}
	return o.up(ctx, repo, rec.Ref, name, upRequest{forceBuild: true})
}

// Resume brings a stopped deployment back up through the same "make it live"
// path creation and redeploy use, reusing the record, the port block, and the
// node state directory so the URL is unchanged. It is the one deliberate path
// that leaves stopped: Down, the poll, and recovery still never revive a stop
// (docs/07 invariant 2). A temporary deployment that resumes after its expiry
// gets a fresh window from its recorded TTLDays.
//
// The revival is anchored to the exact record this call read (its UpdatedAt),
// so a stop that lands afterwards is a different version and wins.
func (o *Orchestrator) Resume(ctx context.Context, name string) (store.Deployment, error) {
	rec, err := o.store.Get(name)
	if err != nil {
		return store.Deployment{}, fmt.Errorf("reconcile: resume %q: %w", name, err)
	}
	return o.resume(ctx, name, rec, rec.UpdatedAt)
}

// ResumeReserved is Resume for a caller that has already reserved the building
// state (the API's resume handler): reservedAt is the UpdatedAt that reservation
// wrote, so only that version may be revived and a stop landing after it still
// wins. It re-reads the record for the repo and ref to use, then hands the
// reservation token to up.
func (o *Orchestrator) ResumeReserved(ctx context.Context, name string, reservedAt time.Time) (store.Deployment, error) {
	rec, err := o.store.Get(name)
	if err != nil {
		return store.Deployment{}, fmt.Errorf("reconcile: resume %q: %w", name, err)
	}
	return o.resume(ctx, name, rec, reservedAt)
}

// resume is the shared body: a stopped (the CLI path) or building (an API
// reservation) record may be resumed, and up may leave exactly the stopped
// version reviveFrom identifies. Anything else — live, starting, failed — is not
// a resume.
func (o *Orchestrator) resume(ctx context.Context, name string, rec store.Deployment, reviveFrom time.Time) (store.Deployment, error) {
	if rec.State != store.StateStopped && rec.State != store.StateBuilding {
		return store.Deployment{}, fmt.Errorf("reconcile: resume %q: state %q is not resumable", name, rec.State)
	}
	repo, ok := o.repoFor(rec)
	if !ok {
		err := fmt.Errorf("reconcile: resume %q: unknown repo %q and no recorded URL", name, rec.Repo)
		return store.Deployment{}, o.markFailed(ctx, name, repos.Repo{Name: rec.Repo}, rec.Ref, rec.Commit, rec.Ports, true, err)
	}
	return o.up(ctx, repo, rec.Ref, name, upRequest{reviveFrom: reviveFrom})
}

// StopExpired stops a temporary deployment whose expiry has passed. It is the
// TTL action the poll loop schedules through the shared per-name slot, so it
// can never run while a build or a swap for the same name is in flight; when it
// finally runs, the record it re-reads is whatever that operation settled on.
//
// It never deletes: the record, the URL, and the port block are kept, exactly
// as an explicit stop leaves them, so the deployment can be resumed.
func (o *Orchestrator) StopExpired(ctx context.Context, name string) error {
	rec, err := o.store.Get(name)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return nil
		}
		return fmt.Errorf("reconcile: expire %q: %w", name, err)
	}
	if !rec.Expired(o.now()) || rec.State == store.StateStopped {
		return nil
	}
	o.logf("reconcile: %s: temporary deployment expired %s; stopping", name, rec.ExpiresAt.UTC().Format(time.RFC3339))
	if err := o.Down(ctx, name); err != nil && !errors.Is(err, store.ErrNotFound) {
		return err
	}
	return nil
}

// Delete tears a deployment down for good: it stops the application and node
// units (best-effort; stopping is idempotent), removes the record, releases the
// port block, and removes the node state directory (best-effort). Builds are
// kept. The API publishes the "removed" event; reconcile does not.
func (o *Orchestrator) Delete(ctx context.Context, name string) error {
	if err := o.units.Stop(ctx, units.AppUnitName(name)); err != nil {
		o.logf("reconcile: delete %q: stop app: %v", name, err)
	}
	if err := o.nodes.Down(ctx, nodes.Spec{Deployment: name, Name: name}); err != nil {
		o.logf("reconcile: delete %q: stop node: %v", name, err)
	}
	if err := o.store.Delete(name); err != nil {
		return fmt.Errorf("reconcile: delete %q: %w", name, err)
	}
	if err := o.ports.Release(name); err != nil {
		return fmt.Errorf("reconcile: release ports for %q: %w", name, err)
	}
	if err := os.RemoveAll(filepath.Join(o.cfg.StateDir, "nodes", name)); err != nil {
		o.logf("reconcile: delete %q: remove node state dir: %v", name, err)
	}
	return nil
}

// emit fires the OnTransition callback, if one was configured, with the record
// that was just written. It is the seam the API uses to publish state changes
// without this package knowing events exists.
func (o *Orchestrator) emit(d store.Deployment) {
	if o.onTransition != nil {
		o.onTransition(d)
	}
}

func (o *Orchestrator) resolveName(repo repos.Repo, ref, name string) (string, error) {
	if name == "" {
		name = naming.NodeName(repo.Name, ref)
	}
	if name == "" {
		return "", fmt.Errorf("reconcile: empty deployment name derived for repo %q ref %q", repo.Name, ref)
	}
	// The name is the URL label, and the node and unit names are derived from it
	// verbatim, so it must be a clean label and not the reserved "ui".
	if err := naming.ValidateName(name); err != nil {
		return "", fmt.Errorf("reconcile: deployment name %v", err)
	}
	return name, nil
}

// effective picks the build/run a deployment will actually use: the record's
// when it carries them (creation wrote them), else the repo's overrides layered
// on the host defaults. A record's ephemeral flag is used as stored; a
// brand-new deployment defaults to ephemeral.
func effective(repo repos.Repo, defBuild spec.Build, defRun spec.Run, rec *store.Deployment) (spec.Build, spec.Run, bool) {
	if rec != nil && hasBuildRun(*rec) {
		return rec.Build, rec.Run, rec.Ephemeral
	}

	ephemeral := true
	if rec != nil {
		ephemeral = rec.Ephemeral
	}
	return repo.EffectiveBuild(defBuild), repo.EffectiveRun(defRun), ephemeral
}

// hasBuildRun reports whether a record carries its own build or run settings.
// A record written by the API or CLI create path always does.
func hasBuildRun(d store.Deployment) bool {
	return len(d.Run.Command) > 0 || len(d.Build.Command) > 0
}

// nodeSpec assembles the node description from config, the allocated port, and
// the deployment's ephemerality. The node state directory is derived from name
// and therefore stable across releases, which is what keeps the URL stable.
func (o *Orchestrator) nodeSpec(name string, port int, ephemeral bool) nodes.Spec {
	return nodes.Spec{
		Deployment:  name,
		Name:        name,
		Port:        port,
		StateDir:    filepath.Join(o.cfg.StateDir, "nodes", name),
		AuthKeyFile: o.cfg.AuthKeyFile,
		Tag:         o.cfg.Tag,
		Identity:    o.cfg.Identity,
		Ephemeral:   ephemeral,
	}
}

// runApp prepares the data directory and environment map, expands run.command
// to a literal argv (no shell), and starts the application unit. The map is the
// placeholder table for run.command: PORTn/PORT, DATA, PUBLIC_URL, RELEASE (the
// release root), SRC (the checkout), and every entry of run.Env (which wins over
// the derived entries). PATH is carried in for the unit's own benefit, not as a
// placeholder.
func (o *Orchestrator) runApp(ctx context.Context, repo repos.Repo, run spec.Run, name, commit string, block []int, url string) error {
	dataDir := filepath.Join(o.cfg.StateDir, "deployments", name, "data")
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		return fmt.Errorf("reconcile: create data dir: %w", err)
	}

	// srcDir is the checkout; releaseDir is its parent, the release root a
	// build's "-o ../x" lands in. They are placeholders because systemd never
	// resolves ExecStart's first token against WorkingDirectory: a command that
	// names the artifact it just built must say where that artifact is.
	srcDir := filepath.Join(o.buildsDir, repo.Name, commit, "src")
	releaseDir := filepath.Join(o.buildsDir, repo.Name, commit)

	env := make(map[string]string, len(block)+len(run.Env)+6)
	for i, p := range block {
		env[fmt.Sprintf("PORT%d", i)] = strconv.Itoa(p)
	}
	env["PORT"] = strconv.Itoa(block[0])
	env["DATA"] = dataDir
	env["PUBLIC_URL"] = url
	env["RELEASE"] = releaseDir
	env["SRC"] = srcDir
	// The systemd user manager starts a unit with a minimal PATH that will not
	// contain the operator's toolchain — node under nvm, a Go toolchain under a
	// home directory, and so on — so `run.command` would resolve different
	// binaries from the build, or none at all. Carry this process's PATH into
	// the unit. A declared run.env value or an env_file can override it.
	if p := os.Getenv("PATH"); p != "" {
		env["PATH"] = p
	}

	// Declared run.env wins over the process-derived entries above: it is the
	// deployment's own configuration, and a same-named entry declared here is
	// what the process and any ${NAME} placeholder in run.command see.
	for k, v := range run.Env {
		env[k] = v
	}

	// A repo no longer carries an env_file: repos.json has name, url, and
	// optional build/run only, so a deployment's secrets file is always the
	// per-deployment default. It is applied by systemd after the environment
	// above, so it still wins at runtime — that is the intent for secrets.
	envFile := filepath.Join(o.cfg.StateDir, "deployments", name, "env")

	return o.units.RunApp(ctx, units.AppSpec{
		Deployment: name,
		WorkingDir: srcDir,
		Args:       units.ExpandArgs(run.Command, env),
		Env:        env,
		EnvFile:    envFile,
		MemoryMax:  o.cfg.MemoryMax,
		CPUQuota:   o.cfg.CPUQuota,
		TasksMax:   o.cfg.TasksMax,
	})
}

// stopApp stops the application unit, best-effort (stopping is idempotent).
func (o *Orchestrator) stopApp(ctx context.Context, name string) {
	_ = o.units.Stop(ctx, units.AppUnitName(name))
}

// appStartupFailure turns "the application unit stopped during startup" into a
// failure that carries the cause: the tail of the application's journal. The
// unit's InvocationID is already gone by the time a --collect transient unit is
// unloaded, so this reads by unit name (JournalUnit), not by invocation; that is
// also why it must run before fail() stops the unit, while the read is still
// guaranteed to be the run that just failed. cause is dropped when a tail is
// available, because the tail is the real story; it is kept as the message when
// the journal has nothing to say.
func (o *Orchestrator) appStartupFailure(ctx context.Context, unit string, cause error) error {
	lines, err := o.units.JournalUnit(ctx, unit, startupJournalLines)
	if err != nil {
		o.logf("reconcile: %s: reading journal after a startup exit: %v", unit, err)
		lines = nil
	}
	if len(lines) == 0 {
		return fmt.Errorf("units: application unit %s exited during startup: %v", unit, cause)
	}
	tail := make([]string, len(lines))
	for i, l := range lines {
		tail[i] = truncateLine(l, startupJournalLineMax)
	}
	return fmt.Errorf("units: application unit %s exited during startup; last %d journal lines:\n%s",
		unit, len(tail), strings.Join(tail, "\n"))
}

// truncateLine caps a journal line at max runes so one runaway line cannot fill
// the deployment record. max <= 0 means no cap.
func truncateLine(s string, max int) string {
	if max <= 0 {
		return s
	}
	runes := []rune(s)
	if len(runes) <= max {
		return s
	}
	return string(runes[:max]) + "… (truncated)"
}

// listenerViolation is one listening port the application may not hold, with
// the reason, ready to be named in a failure message.
type listenerViolation struct {
	port   int
	reason string
}

// assertListenersInBlock fails a deployment that is listening on a port it
// cannot own: one inside another deployment's allocated block (a real
// cross-deployment conflict) or one that is outside its own block and outside
// the kernel's ephemeral range, which no allocator could have handed out (a
// hardcoded port). A port inside the ephemeral range may belong to any process
// on the host, so it is normal for many applications: it is logged and left
// alone rather than failing a healthy deployment.
//
// A read failure is not a deployment failure: if the unit's sockets cannot be
// enumerated, this logs and returns nil. The other deployments' blocks come
// from the same port database the allocator uses, so this sees the live
// allocation rather than a snapshot taken elsewhere.
func (o *Orchestrator) assertListenersInBlock(ctx context.Context, name, unit string, block []int) error {
	listening, err := o.units.Listeners(ctx, unit)
	if err != nil {
		o.logf("reconcile: %s: could not read listening ports; skipping the port-block check: %v", unit, err)
		return nil
	}
	if len(listening) == 0 {
		return nil
	}

	own := make(map[int]bool, len(block))
	for _, p := range block {
		own[p] = true
	}
	if violations := listenerViolations(listening, own, o.otherBlocks(name), kernelEphemeralRange()); len(violations) > 0 {
		return listenerBlockError(unit, block, violations)
	}
	if outside := outsidePorts(listening, own); len(outside) > 0 {
		o.logf("reconcile: %s: listening outside its allocated port block %s (allowed; an OS-assigned ephemeral port is normal): %s",
			unit, portRange(block), joinPorts(outside))
	}
	return nil
}

// otherBlocks returns every deployment's port block except name's, keyed by
// deployment name. The blocks come from the allocator's live database. A nil
// allocator (a hand-built Orchestrator in a test) has no other blocks.
func (o *Orchestrator) otherBlocks(name string) map[string][]int {
	if o.ports == nil {
		return nil
	}
	snapshot := o.ports.Snapshot()
	others := make(map[string][]int, len(snapshot))
	for n, b := range snapshot {
		if n == name {
			continue
		}
		others[n] = b
	}
	return others
}

// listenerViolations returns the listening ports that are unambiguously wrong:
// a port inside another deployment's block, or one that is neither in this
// deployment's block nor in the kernel's ephemeral range. own are the
// deployment's own ports, which are never a violation; a port in own wins over
// any other classification. The result is sorted by port so a message is
// deterministic.
//
// The ephemeral range is the discriminator rather than a floor, because
// applications legitimately listen on OS-assigned ports well above the
// allocator's range (devcontrol's mock servers, for instance). A floor missed
// every hardcoded port above it.
func listenerViolations(listening []int, own map[int]bool, others map[string][]int, eph ephemeralRange) []listenerViolation {
	owner := map[int]string{}
	ownerBlock := map[int][]int{}
	for n, b := range others {
		for _, p := range b {
			owner[p] = n
			ownerBlock[p] = b
		}
	}
	seen := map[int]bool{}
	var out []listenerViolation
	for _, p := range listening {
		if seen[p] || own[p] {
			continue
		}
		seen[p] = true
		if n, ok := owner[p]; ok {
			out = append(out, listenerViolation{p, fmt.Sprintf("inside deployment %q's allocated port block %s", n, portRange(ownerBlock[p]))})
			continue
		}
		if eph.contains(p) {
			// The OS hands these out at random, so a listener here says nothing
			// about the application. outsidePorts has already logged it.
			continue
		}
		out = append(out, listenerViolation{p, fmt.Sprintf("outside this deployment's block and outside the kernel's ephemeral range %s", eph)})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].port < out[j].port })
	return out
}

// ephemeralRange is the kernel's local port range: the ports an unbound socket
// is given. A listener inside it may belong to any process on the host, so it
// is never evidence of a hardcoded port; one outside it, and outside the
// deployment's own block, is a port nothing could have allocated.
type ephemeralRange struct{ Lo, Hi int }

// defaultEphemeralRange is Linux's default, used only when the kernel's own
// range cannot be read or parsed.
var defaultEphemeralRange = ephemeralRange{Lo: 32768, Hi: 60999}

// ephemeralRangePath is a variable so tests can point at a fixture.
var ephemeralRangePath = "/proc/sys/net/ipv4/ip_local_port_range"

func (r ephemeralRange) contains(p int) bool { return p >= r.Lo && p <= r.Hi }

func (r ephemeralRange) String() string { return fmt.Sprintf("%d-%d", r.Lo, r.Hi) }

// kernelEphemeralRange reads the kernel's local port range. A read or parse
// failure is not fatal: the Linux default is assumed, because this check is a
// safety net and must never fail a deployment on its own account.
func kernelEphemeralRange() ephemeralRange {
	data, err := os.ReadFile(ephemeralRangePath)
	if err != nil {
		return defaultEphemeralRange
	}
	return parseEphemeralRange(string(data))
}

// parseEphemeralRange parses "lo hi" from ip_local_port_range, falling back to
// the default when the value is missing or is not two sane port numbers.
func parseEphemeralRange(s string) ephemeralRange {
	f := strings.Fields(s)
	if len(f) != 2 {
		return defaultEphemeralRange
	}
	lo, errLo := strconv.Atoi(f[0])
	hi, errHi := strconv.Atoi(f[1])
	if errLo != nil || errHi != nil || lo < 1 || hi > 65535 || lo > hi {
		return defaultEphemeralRange
	}
	return ephemeralRange{Lo: lo, Hi: hi}
}

// outsidePorts returns the ports that are not in the deployment's own block,
// deduplicated and sorted.
func outsidePorts(listening []int, own map[int]bool) []int {
	seen := map[int]bool{}
	var out []int
	for _, p := range listening {
		if own[p] || seen[p] {
			continue
		}
		seen[p] = true
		out = append(out, p)
	}
	sort.Ints(out)
	return out
}

// portRange renders a contiguous block as "first-last" (the allocator hands out
// contiguous blocks), so a message names the whole block rather than one port.
func portRange(block []int) string {
	if len(block) == 0 {
		return "(none)"
	}
	return fmt.Sprintf("%d-%d", block[0], block[len(block)-1])
}

func joinPorts(listening []int) string {
	parts := make([]string, len(listening))
	for i, p := range listening {
		parts[i] = strconv.Itoa(p)
	}
	return strings.Join(parts, ", ")
}

// listenerBlockError turns the violations into a self-explanatory failure: the
// application unit, every offending socket with its reason, and the rule with
// the deployment's own block for contrast.
func listenerBlockError(unit string, block []int, v []listenerViolation) error {
	if len(v) == 1 {
		return fmt.Errorf("units: application unit %s is listening on port %d, which is %s; a deployment may only bind its own allocated block %s",
			unit, v[0].port, v[0].reason, portRange(block))
	}
	parts := make([]string, len(v))
	for i, x := range v {
		parts[i] = fmt.Sprintf("%d (%s)", x.port, x.reason)
	}
	return fmt.Errorf("units: application unit %s is listening on ports %s; a deployment may only bind its own allocated block %s",
		unit, strings.Join(parts, ", "), portRange(block))
}

// fail tears down whatever this Up started and records the failure. Stopping
// the application is best-effort and idempotent; the node is torn down only
// when this call started it, so a node that was already serving a release is
// left alone. It returns the wrapped cause for the caller to surface.
func (o *Orchestrator) fail(ctx context.Context, name string, nodeSpec nodes.Spec, nodeStarted bool, repo repos.Repo, ref, commit string, block []int, hadRecord bool, cause error) error {
	o.stopApp(ctx, name)
	if nodeStarted {
		if err := o.nodes.Down(ctx, nodeSpec); err != nil {
			o.logf("reconcile: %s: stopping node after failure: %v", name, err)
		}
	}
	return o.markFailed(ctx, name, repo, ref, commit, block, hadRecord, cause)
}

// buildRelease discards any partial tree (when there is no .built marker),
// materializes the resolved ref, and runs the build, streaming output to the
// commit's build.log. It is the section of up guarded by the global build
// lock. It returns the commit that is actually on disk: normally the one
// Resolve predicted, but the fetch's own answer when the ref moved in between.
// A nonzero error leaves no marker, so a later build rediscards and redoes the
// tree.
func (o *Orchestrator) buildRelease(ctx context.Context, url, repoName, ref string, resolved git.Resolved, srcDir string, effBuild spec.Build, marker, forceBuild bool) (string, error) {
	commit := resolved.SHA
	// Re-check under the global lock: another deployment of the same repo at the
	// same commit may have finished building while this call waited for it.
	if !forceBuild && build.Exists(o.buildsDir, repoName, commit) {
		return commit, nil
	}
	actual := commit
	if !marker {
		// Docs/07 invariant 4: the .built marker is the only evidence a release
		// is usable. Without it, a tree left behind by an interrupted build is
		// discarded and redone, never reused. This is what lets recovery re-drive
		// a deployment the daemon died mid-build on: the partial src is removed
		// before the fresh fetch, so the "destination must be empty" rule is
		// satisfied rather than turning a recoverable interruption into a
		// permanent failure.
		if err := os.RemoveAll(srcDir); err != nil {
			return commit, fmt.Errorf("reconcile: discard partial checkout %s: %w", srcDir, err)
		}
		sha, err := git.Materialize(ctx, url, resolved.Ref, srcDir)
		if err != nil {
			return commit, err
		}
		actual = sha
	}

	logPath := filepath.Join(o.buildsDir, repoName, commit, "build.log")
	logFile, err := os.Create(logPath)
	if err != nil {
		return actual, fmt.Errorf("reconcile: open build log %s: %w", logPath, err)
	}
	bspec := build.Spec{
		Root:    filepath.Join(o.buildsDir, repoName, commit),
		Dir:     srcDir,
		Ref:     ref,
		Before:  effBuild.Before,
		Command: effBuild.Command,
		Log:     logFile,
	}
	_, runErr := build.Run(ctx, o.buildsDir, repoName, commit, bspec, forceBuild)
	if closeErr := logFile.Close(); closeErr != nil {
		o.logf("reconcile: %s: closing build log: %v", repoName, closeErr)
	}
	return actual, runErr
}

// markFailed persists state "failed" with cause, merging into an existing
// record (never clobbering its URL) and creating one when none exists. A fail
// write targets a terminal state, so it never needs the force flag. It returns
// an error wrapping cause so callers surface the real failure.
//
// A cancelled context means the daemon is shutting down, not that the
// deployment failed, so nothing is written: the record is left in its prior
// state (live/failed for a poll converge, building/starting for a recovery
// re-drive), so the next poll or the next start re-drives it. Without this, a
// SIGTERM mid-build wrote failed at the new commit and the poll's commit check
// then never retried it.
func (o *Orchestrator) markFailed(ctx context.Context, name string, repo repos.Repo, ref, commit string, block []int, hadRecord bool, cause error) error {
	if ctx.Err() != nil {
		return fmt.Errorf("deployment %q aborted during shutdown: %w", name, cause)
	}
	now := time.Now()
	// wroteFailed records whether setFailed actually flipped the record to
	// failed. It is false when the record was already stopped (a concurrent
	// down won), so no transition event is emitted for a state that did not
	// change.
	wroteFailed := true
	setFailed := func(cur *store.Deployment) error {
		if cur.State == store.StateStopped {
			// A concurrent down won the race. A deliberate stop is not
			// relabelled a failure.
			wroteFailed = false
			return nil
		}
		cur.Repo = repo.Name
		if cur.RepoURL == "" {
			cur.RepoURL = repo.URL
		}
		cur.Ref = ref
		cur.Commit = commit
		cur.State = store.StateFailed
		cur.Error = cause.Error()
		cur.Tag = recordTag(o.cfg.Tag, nil, cur.Tag)
		cur.UpdatedAt = now
		if !hasBuildRun(*cur) {
			// A fresh record (or one from before build/run were stored): fill in
			// the repo's overrides on the host defaults. An existing record keeps
			// the build and run creation wrote.
			cur.Build = repo.EffectiveBuild(o.cfg.Defaults.Build)
			cur.Run = repo.EffectiveRun(o.cfg.Defaults.Run)
		}
		if len(cur.Ports) == 0 && len(block) > 0 {
			cur.Ports = block
		}
		// URL intentionally untouched: never clobber a stored URL.
		return nil
	}

	updated, uerr := o.store.Update(name, false, setFailed)
	if errors.Is(uerr, store.ErrNotFound) {
		if hadRecord {
			// A record existed when this up started and is gone now: a
			// concurrent delete removed it. Never resurrect a deleted record
			// (docs/07 invariant 2 — a later transition must not overwrite a
			// deliberate delete).
			o.logf("reconcile: %s: record was deleted during the operation; not recreating a failed record", name)
			return fmt.Errorf("deployment %q failed: %w (record was concurrently deleted)", name, cause)
		}
		d := store.Deployment{Name: name, CreatedAt: now}
		_ = setFailed(&d)
		if perr := o.store.Put(d); perr != nil {
			o.logf("reconcile: %s: failed to persist failed state: %v", name, perr)
			return fmt.Errorf("deployment %q failed: %w (persisting failed state: %v)", name, cause, perr)
		}
		if wroteFailed {
			o.emit(d)
		}
	} else if uerr != nil {
		o.logf("reconcile: %s: failed to persist failed state: %v", name, uerr)
		return fmt.Errorf("deployment %q failed: %w (persisting failed state: %v)", name, cause, uerr)
	} else if wroteFailed {
		o.emit(updated)
	}

	o.logf("reconcile: %s: failed: %v", name, cause)
	return fmt.Errorf("deployment %q failed: %w", name, cause)
}
