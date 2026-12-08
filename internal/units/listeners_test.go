package units

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
)

func TestParseUnitShow(t *testing.T) {
	tests := []struct {
		name    string
		out     string
		wantPID int
		wantCg  string
	}{
		{"running", "MainPID=571017\nControlGroup=/user.slice/user-1000.slice/user@1000.service/app.slice/taildeploy-a-app.service\n", 571017, "/user.slice/user-1000.slice/user@1000.service/app.slice/taildeploy-a-app.service"},
		{"not running", "MainPID=0\nControlGroup=\n", 0, ""},
		{"reversed order", "ControlGroup=/x/y.service\nMainPID=42\n", 42, "/x/y.service"},
		{"garbage lines ignored", "MainPID=notanumber\nControlGroup=/z\n", 0, "/z"},
		{"empty", "", 0, ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			pid, cg := parseUnitShow(tc.out)
			if pid != tc.wantPID || cg != tc.wantCg {
				t.Errorf("parseUnitShow(%q) = (%d, %q), want (%d, %q)", tc.out, pid, cg, tc.wantPID, tc.wantCg)
			}
		})
	}
}

func TestParsePIDs(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want []int
	}{
		{"one per line", "100\n101\n102\n", []int{100, 101, 102}},
		{"blank lines", "100\n\n101\n", []int{100, 101}},
		{"garbage ignored", "100\nnotapid\n0\n-5\n", []int{100}},
		{"empty", "", nil},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := parsePIDs(tc.in); !reflect.DeepEqual(got, tc.want) {
				t.Errorf("parsePIDs(%q) = %v, want %v", tc.in, got, tc.want)
			}
		})
	}
}

func TestSocketInode(t *testing.T) {
	tests := []struct {
		target string
		want   string
		ok     bool
	}{
		{"socket:[3903205]", "3903205", true},
		{"pipe:[123]", "", false},
		{"/tmp/file", "", false},
		{"socket:[", "", false},
	}
	for _, tc := range tests {
		got, ok := socketInode(tc.target)
		if got != tc.want || ok != tc.ok {
			t.Errorf("socketInode(%q) = (%q, %v), want (%q, %v)", tc.target, got, ok, tc.want, tc.ok)
		}
	}
}

func TestParseListenEntries(t *testing.T) {
	// The real /proc/net/tcp table shape: only state 0A (LISTEN) rows count,
	// the local port is hex after the colon in field 1, the inode is field 9.
	table := "  sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode\n" +
		"   0: 0100007F:4E20 00000000:0000 0A 00000000:00000000 00:00000000 00000000  1000        0 111 2 0000000000000000 100 0 0 10 0\n" +
		"   1: 0100007F:D903 00000000:0000 01 00000000:00000000 00:00000000 00000000  1000        0 444 2 0000000000000000 100 0 0 10 0\n" +
		"   2: 0100007F:7B72 00000000:0000 0A 00000000:00000000 00:00000000 00000000  1000        0 999 2 0000000000000000 100 0 0 10 0\n"
	got := parseListenEntries(strings.NewReader(table))
	want := []listenEntry{{port: 20000, inode: "111"}, {port: 31602, inode: "999"}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("parseListenEntries = %+v, want %+v", got, want)
	}
}

// TestListeners pins the attribution rule: only sockets held open by a process
// in the unit's cgroup count, and children in that cgroup count too. A LISTEN
// socket in the shared network namespace that no unit process holds (another
// deployment, tssp) must not be credited to this unit.
func TestListeners(t *testing.T) {
	proc := t.TempDir()
	cgRoot := t.TempDir()

	cg := "/user.slice/user-1000.slice/app.slice/taildeploy-x-app.service"
	if err := os.MkdirAll(filepath.Join(cgRoot, cg), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(cgRoot, cg, "cgroup.procs"), "100\n101\n")

	// pid 100: a listening socket (inode 111), a second one (222), and a pipe.
	symlinkFD(t, proc, 100, "3", "socket:[111]")
	symlinkFD(t, proc, 100, "4", "socket:[222]")
	symlinkFD(t, proc, 100, "9", "pipe:[7]")
	writeFile(t, filepath.Join(proc, "100", "net", "tcp"),
		"  sl  local_address rem_address   st\n"+
			"   0: 0100007F:4E20 00000000:0000 0A 00000000:00000000 00:00000000 00000000 1000 0 111\n"+
			"   1: 0100007F:4E21 00000000:0000 0A 00000000:00000000 00:00000000 00000000 1000 0 222\n"+
			"   2: 0100007F:D903 00000000:0000 01 00000000:00000000 00:00000000 00000000 1000 0 444\n"+
			"   3: 0100007F:7B72 00000000:0000 0A 00000000:00000000 00:00000000 00000000 1000 0 999\n")
	writeFile(t, filepath.Join(proc, "100", "net", "tcp6"), "  sl  local_address\n")

	// pid 101 is a child in the same cgroup, listening on IPv6.
	symlinkFD(t, proc, 101, "5", "socket:[333]")
	writeFile(t, filepath.Join(proc, "101", "net", "tcp"), "  sl  local_address\n")
	writeFile(t, filepath.Join(proc, "101", "net", "tcp6"),
		"   0: 00000000000000000000000000000000:5DC0 00000000000000000000000000000000:0000 0A 00000000:00000000 00:00000000 00000000 1000 0 333\n")

	m := &systemdManager{
		showCgroup: func(context.Context, string) (int, string, error) { return 100, cg, nil },
		procRoot:   proc,
		cgroupRoot: cgRoot,
	}
	got, err := m.Listeners(context.Background(), "taildeploy-x-app")
	if err != nil {
		t.Fatalf("Listeners: %v", err)
	}
	want := []int{20000, 20001, 24000}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Listeners = %v, want %v (only cgroup-held LISTEN sockets; 31602 is foreign, 55555 is not LISTEN)", got, want)
	}
}

func TestCgroupPIDsFallBackToMainPID(t *testing.T) {
	root := t.TempDir()
	// No cgroup.procs anywhere: fall back to MainPID.
	if got := cgroupPIDs(root, "/missing.service", 42); !reflect.DeepEqual(got, []int{42}) {
		t.Errorf("cgroupPIDs fallback = %v, want [42]", got)
	}
	// No cgroup and no MainPID: nothing to read.
	if got := cgroupPIDs(root, "", 0); got != nil {
		t.Errorf("cgroupPIDs empty = %v, want nil", got)
	}
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func symlinkFD(t *testing.T, procRoot string, pid int, fd, target string) {
	t.Helper()
	dir := filepath.Join(procRoot, strconv.Itoa(pid), "fd")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(dir, fd)); err != nil {
		t.Fatal(err)
	}
}
