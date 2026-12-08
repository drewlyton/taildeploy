package units

import (
	"context"
	"errors"
	"io"
	"reflect"
	"strings"
	"testing"
)

// fakeManager implements every method of Manager. It exists only to pin the
// seam's shape: a fake that forgot Restart or Follow would not compile against
// Manager.
type fakeManager struct{}

var _ Manager = (*fakeManager)(nil)

func (fakeManager) RunNode(context.Context, NodeSpec) error { return nil }
func (fakeManager) RunApp(context.Context, AppSpec) error   { return nil }
func (fakeManager) Stop(context.Context, string) error      { return nil }
func (fakeManager) Restart(context.Context, string) error   { return nil }
func (fakeManager) Active(context.Context, string) (bool, error) {
	return false, nil
}
func (fakeManager) Journal(context.Context, string, int) ([]string, error) {
	return nil, nil
}
func (fakeManager) JournalUnit(context.Context, string, int) ([]string, error) {
	return nil, nil
}
func (fakeManager) Follow(context.Context, string, int, func(string) error) error {
	return nil
}
func (fakeManager) Listeners(context.Context, string) ([]int, error) { return nil, nil }
func (fakeManager) Remove(context.Context, string) error             { return nil }

func TestFollowArgs(t *testing.T) {
	tests := []struct {
		name         string
		unit         string
		invocationID string
		tail         int
		want         []string
	}{
		{
			name:         "no tail still pins invocation and follow",
			unit:         "myapp-app",
			invocationID: "inv-123",
			tail:         0,
			want:         []string{"--user", "-u", "myapp-app", "-o", "cat", "_SYSTEMD_INVOCATION_ID=inv-123", "-f"},
		},
		{
			name:         "tail adds -n before -f",
			unit:         "myapp-app",
			invocationID: "inv-456",
			tail:         100,
			want:         []string{"--user", "-u", "myapp-app", "-o", "cat", "_SYSTEMD_INVOCATION_ID=inv-456", "-n", "100", "-f"},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := followArgs(tc.unit, tc.invocationID, tc.tail)
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("followArgs(%q, %q, %d) = %v, want %v", tc.unit, tc.invocationID, tc.tail, got, tc.want)
			}
		})
	}
}

// TestJournalArgs pins the one difference between the two journal reads: the
// invocation-scoped Journal always filters by _SYSTEMD_INVOCATION_ID, and the
// by-unit JournalUnit never does. If JournalUnit grew a filter it could no
// longer read a stopped deployment's log; if Journal lost its filter it could
// report a node's stale "ready: " line.
func TestJournalArgs(t *testing.T) {
	tests := []struct {
		name         string
		unit         string
		invocationID string
		tail         int
		want         []string
	}{
		{
			name:         "invocation-scoped with tail",
			unit:         "myapp-app",
			invocationID: "inv-1",
			tail:         50,
			want:         []string{"--user", "-u", "myapp-app", "-o", "cat", "_SYSTEMD_INVOCATION_ID=inv-1", "-n", "50"},
		},
		{
			name:         "by unit, no filter, no tail",
			unit:         "myapp-app",
			invocationID: "",
			tail:         0,
			want:         []string{"--user", "-u", "myapp-app", "-o", "cat"},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := journalArgs(tc.unit, tc.invocationID, tc.tail)
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("journalArgs(%q, %q, %d) = %v, want %v", tc.unit, tc.invocationID, tc.tail, got, tc.want)
			}
		})
	}
}

// id (not running) streams nothing rather than unrelated journal history.
func TestFollowReturnsNilWhenInvocationEmpty(t *testing.T) {
	m := &systemdManager{
		showInvocation: func(context.Context, string) string { return "" },
	}
	sinkCalled := false
	err := m.Follow(context.Background(), "myapp-app", 0, func(string) error {
		sinkCalled = true
		return nil
	})
	if err != nil {
		t.Fatalf("Follow() error = %v, want nil", err)
	}
	if sinkCalled {
		t.Error("sink was called for a unit with no invocation id")
	}
}

func TestStreamLinesSinkShortCircuits(t *testing.T) {
	sentinel := errors.New("stop")
	var got []string
	canceled := false
	err := streamLines(
		context.Background(),
		strings.NewReader("one\ntwo\nthree\n"),
		func() { canceled = true },
		func(line string) error {
			got = append(got, line)
			if line == "two" {
				return sentinel
			}
			return nil
		},
	)
	if err != sentinel {
		t.Fatalf("streamLines() error = %v, want %v", err, sentinel)
	}
	if !canceled {
		t.Error("cancel was not called when the sink failed")
	}
	if want := []string{"one", "two"}; !reflect.DeepEqual(got, want) {
		t.Errorf("sink received %v, want %v", got, want)
	}
}

func TestStreamLinesNaturalEnd(t *testing.T) {
	var got []string
	err := streamLines(
		context.Background(),
		strings.NewReader("a\nb\nc"),
		func() {},
		func(line string) error {
			got = append(got, line)
			return nil
		},
	)
	if err != nil {
		t.Fatalf("streamLines() error = %v, want nil", err)
	}
	if want := []string{"a", "b", "c"}; !reflect.DeepEqual(got, want) {
		t.Errorf("sink received %v, want %v", got, want)
	}
}

func TestStreamLinesReturnsContextError(t *testing.T) {
	ctx, cancelCtx := context.WithCancel(context.Background())
	pr, pw := io.Pipe()
	canceled := false
	done := make(chan error, 1)
	go func() {
		done <- streamLines(ctx, pr, func() {
			canceled = true
			_ = pw.Close() // simulate the child dying and closing its stdout
		}, func(string) error { return nil })
	}()

	cancelCtx()
	err := <-done
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("streamLines() error = %v, want context.Canceled", err)
	}
	if !canceled {
		t.Error("cancel was not called on context cancellation")
	}
}
