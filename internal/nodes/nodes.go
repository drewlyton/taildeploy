// Package nodes owns the lifecycle of a deployment's tssp node.
//
// A node is the only place a deployment's public URL is known. This package
// starts the node's systemd unit, reads the "ready: " and "tags: " lines back
// from its journal once, and never predicts the URL: it is only ever read and
// handed back. It is a thin layer over internal/units so the whole lifecycle
// can be tested with a fake.
package nodes

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"

	"github.com/drewlyton/taildeploy/internal/units"
)

// Spec describes the tssp node for one deployment.
type Spec struct {
	Deployment, Name           string
	Port                       int
	StateDir, AuthKeyFile, Tag string
	Identity, Ephemeral        bool
}

// Ready is what the node reported: its public URL and the tags control applied.
type Ready struct {
	URL  string
	Tags []string
}

// ErrNotReady reports that the node unit never printed a ready line within the
// polling timeout.
var ErrNotReady = errors.New("node did not report ready")

// ErrTagMismatch reports that control applied tags that do not include the
// configured one.
var ErrTagMismatch = errors.New("applied tags do not include the configured tag")

// Manager owns the lifecycle of a deployment's node.
type Manager interface {
	Up(ctx context.Context, s Spec) (Ready, error)
	Down(ctx context.Context, s Spec) error
	Active(ctx context.Context, s Spec) (bool, error)
	// Tags reads the tags the node reported in its current invocation's
	// journal. It is for a node that is already running (Up returns the tags
	// for one it has just started). The read is invocation-scoped, so it never
	// returns a previous run's tags, and a node that has not logged a ready
	// line in this invocation yields none.
	Tags(ctx context.Context, s Spec) ([]string, error)
}

const (
	pollInterval   = time.Second
	journalLines   = 100
	defaultTimeout = 30 * time.Second
)

type manager struct {
	units   units.Manager
	timeout time.Duration
}

// New wraps a units.Manager with node lifecycle: start the node unit, then
// read the ready line and applied tags back from its journal. A zero timeout
// means the default 30s.
func New(m units.Manager, timeout time.Duration) Manager {
	return &manager{units: m, timeout: timeout}
}

func (s Spec) nodeSpec() units.NodeSpec {
	return units.NodeSpec{
		Deployment:  s.Deployment,
		Name:        s.Name,
		Port:        s.Port,
		StateDir:    s.StateDir,
		AuthKeyFile: s.AuthKeyFile,
		Tag:         s.Tag,
		Identity:    s.Identity,
		Ephemeral:   s.Ephemeral,
	}
}

// Up starts the node unit, then reads the journal once a second until a line
// beginning "ready: " appears, and returns the URL and applied tags from it.
// If the node never reports ready within the timeout it returns ErrNotReady and
// leaves the node running — stopping it is the caller's job. The URL is never
// computed, only read.
func (m *manager) Up(ctx context.Context, s Spec) (Ready, error) {
	node := s.nodeSpec()
	if err := m.units.RunNode(ctx, node); err != nil {
		return Ready{}, err
	}

	timeout := m.timeout
	if timeout <= 0 {
		timeout = defaultTimeout
	}
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	ticker := time.NewTicker(pollInterval)
	defer ticker.Stop()

	unit := node.UnitName()
	for {
		lines, err := m.units.Journal(ctx, unit, journalLines)
		if err == nil {
			if ready, perr := ParseReady(lines); perr == nil {
				return ready, nil
			}
		}

		select {
		case <-ctx.Done():
			return Ready{}, ctx.Err()
		case <-ticker.C:
		case <-deadline.C:
			return Ready{}, ErrNotReady
		}
	}
}

// Down stops the node unit.
func (m *manager) Down(ctx context.Context, s Spec) error {
	return m.units.Stop(ctx, s.nodeSpec().UnitName())
}

// Active reports whether the node unit is currently active.
func (m *manager) Active(ctx context.Context, s Spec) (bool, error) {
	return m.units.Active(ctx, s.nodeSpec().UnitName())
}

// Tags reads the tags the node reported in its current invocation's journal.
// It is the read for a node that is already serving: a node started by Up has
// its tags returned there, but one this call reused only has them in its
// journal.
func (m *manager) Tags(ctx context.Context, s Spec) ([]string, error) {
	lines, err := m.units.Journal(ctx, s.nodeSpec().UnitName(), journalLines)
	if err != nil {
		return nil, err
	}
	return ParseTags(lines), nil
}

// ParseReady extracts the URL and applied tags from journal lines. The line
// beginning "ready: " carries the URL; the line beginning "tags: " carries the
// tags, split on commas and whitespace. Every other line is ignored. It
// returns ErrNotReady when there is no ready line, because tags alone do not
// make a node reachable.
func ParseReady(lines []string) (Ready, error) {
	var r Ready
	found := false
	for _, line := range lines {
		if u, ok := strings.CutPrefix(line, "ready: "); ok {
			if u = strings.TrimSpace(u); u != "" {
				r.URL = u
				found = true
			}
		}
	}
	if !found {
		return Ready{}, ErrNotReady
	}
	r.Tags = ParseTags(lines)
	return r, nil
}

// ParseTags returns the tags from a node's journal lines, or nil when there is
// no tags line. It is ParseReady's tags half, for a node that is already
// running and so has no new ready line to wait for.
func ParseTags(lines []string) []string {
	for _, line := range lines {
		if tags, ok := strings.CutPrefix(line, "tags: "); ok {
			if split := splitTags(tags); len(split) > 0 {
				return split
			}
			return nil
		}
	}
	return nil
}

// splitTags splits a tags line on commas and whitespace: "a,b c" -> [a b c].
// tssp prints "tags:  a, b" (two spaces, comma-space), which this handles too.
func splitTags(s string) []string {
	return strings.FieldsFunc(s, func(r rune) bool {
		return r == ',' || unicode.IsSpace(r)
	})
}

// CheckTag verifies that control applied the configured ACL tag. Control
// drops a refused tag silently, so a mismatch must be surfaced rather than
// leaving an unreachable deployment looking healthy.
func CheckTag(configured string, applied []string) error {
	if configured == "" {
		return nil
	}
	for _, t := range applied {
		if t == configured {
			return nil
		}
	}
	return fmt.Errorf("%w: %q", ErrTagMismatch, configured)
}
