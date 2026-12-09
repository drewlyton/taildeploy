package reconcile

import (
	"os"
	"testing"

	"github.com/drewlyton/taildeploy/internal/ports"
)

// TestMain moves this package's port allocations off the shared default so its
// test binary cannot bind the same loopback ports as another package's, which
// `go test ./...` runs in parallel. Every package that binds real ports takes a
// distinct base.
func TestMain(m *testing.M) {
	ports.MinPort = 42000
	os.Exit(m.Run())
}
