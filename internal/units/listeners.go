package units

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// defaultProcRoot and defaultCgroupRoot are where Listeners reads process and
// cgroup state. Almost every Linux box puts them there; the fields on
// systemdManager exist so tests can point them at a temporary tree.
const (
	defaultProcRoot   = "/proc"
	defaultCgroupRoot = "/sys/fs/cgroup"
)

// Listeners returns the TCP ports the unit's processes have in the LISTEN
// state, newest data on every call. Discovery goes through the unit's cgroup,
// not MainPID alone: systemd puts every process of a unit in the unit's cgroup
// and a child inherits it, so a helper the application spawns counts as part of
// the unit.
//
// Attribution is per socket inode, not per network namespace. /proc/<pid>/net/
// tcp lists the sockets of a namespace, so every unit sharing the host's
// namespace appears in it; a socket is credited to this unit only when one of
// its processes holds the matching socket:[inode] descriptor open. That is what
// keeps one deployment's listeners from being read as another's.
//
// An empty slice with a nil error means the unit holds no listening socket, or
// none could be attributed (for example the unit's cgroup could not be read);
// it is not an error. A non-nil error means the systemctl read that names the
// unit's cgroup failed.
func (m *systemdManager) Listeners(ctx context.Context, unit string) ([]int, error) {
	mainPID, cgroup, err := m.unitCgroup(ctx, unit)
	if err != nil {
		return nil, err
	}
	pids := cgroupPIDs(m.cgroup(), cgroup, mainPID)
	inodes := socketInodes(m.proc(), pids)
	if len(inodes) == 0 {
		return nil, nil
	}
	return listeningPorts(m.proc(), pids, inodes), nil
}

func (m *systemdManager) proc() string {
	if m.procRoot != "" {
		return m.procRoot
	}
	return defaultProcRoot
}

func (m *systemdManager) cgroup() string {
	if m.cgroupRoot != "" {
		return m.cgroupRoot
	}
	return defaultCgroupRoot
}

// unitCgroup reads a unit's MainPID and ControlGroup. The override exists so
// Listeners can be tested without systemd.
func (m *systemdManager) unitCgroup(ctx context.Context, unit string) (int, string, error) {
	if m.showCgroup != nil {
		return m.showCgroup(ctx, unit)
	}
	out, err := exec.CommandContext(ctx, "systemctl", "--user", "show", unit, "-p", "MainPID", "-p", "ControlGroup").Output()
	if err != nil {
		return 0, "", fmt.Errorf("units: systemctl show %s: %w", unit, err)
	}
	mainPID, cgroup := parseUnitShow(string(out))
	return mainPID, cgroup, nil
}

// parseUnitShow pulls MainPID and ControlGroup out of `systemctl show -p`
// output. A missing property is the zero value; MainPID is 0 when the unit is
// not running.
func parseUnitShow(out string) (mainPID int, cgroup string) {
	for _, line := range strings.Split(out, "\n") {
		k, v, ok := strings.Cut(strings.TrimSpace(line), "=")
		if !ok {
			continue
		}
		switch k {
		case "MainPID":
			if n, err := strconv.Atoi(strings.TrimSpace(v)); err == nil {
				mainPID = n
			}
		case "ControlGroup":
			cgroup = strings.TrimSpace(v)
		}
	}
	return mainPID, cgroup
}

// cgroupPIDs lists the PIDs in the unit's cgroup, falling back to mainPID when
// the cgroup file cannot be read. A process that exited between listing its
// cgroup and reading its descriptors is simply absent from the result.
func cgroupPIDs(root, cgroup string, mainPID int) []int {
	if cgroup != "" {
		if b, err := os.ReadFile(filepath.Join(root, cgroup, "cgroup.procs")); err == nil {
			if pids := parsePIDs(string(b)); len(pids) > 0 {
				return pids
			}
		}
	}
	if mainPID > 0 {
		return []int{mainPID}
	}
	return nil
}

// parsePIDs reads one PID per line (cgroup.procs's format).
func parsePIDs(s string) []int {
	var pids []int
	for _, line := range strings.Split(s, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if n, err := strconv.Atoi(line); err == nil && n > 0 {
			pids = append(pids, n)
		}
	}
	return pids
}

// socketInodes returns the set of socket inodes held open by any of pids, read
// from their file descriptors. A descriptor whose target is socket:[<inode>] is
// a socket; everything else is ignored.
func socketInodes(procRoot string, pids []int) map[string]bool {
	inodes := map[string]bool{}
	for _, pid := range pids {
		fdDir := filepath.Join(procRoot, strconv.Itoa(pid), "fd")
		ents, err := os.ReadDir(fdDir)
		if err != nil {
			continue // the process exited, or its fds are not readable
		}
		for _, e := range ents {
			target, err := os.Readlink(filepath.Join(fdDir, e.Name()))
			if err != nil {
				continue
			}
			if inode, ok := socketInode(target); ok {
				inodes[inode] = true
			}
		}
	}
	return inodes
}

// socketInode parses the target of a socket file descriptor, "socket:[12345]".
func socketInode(target string) (string, bool) {
	const prefix, suffix = "socket:[", "]"
	if !strings.HasPrefix(target, prefix) || !strings.HasSuffix(target, suffix) {
		return "", false
	}
	return target[len(prefix) : len(target)-len(suffix)], true
}

// listenEntry is one LISTEN line from a /proc/<pid>/net/tcp{,6} table.
type listenEntry struct {
	port  int
	inode string
}

// listeningPorts returns the local ports of the LISTEN sockets among inodes,
// read from each pid's network namespace tables. It is deduplicated and sorted.
// Only LISTEN (state 0A) counts: a connected outbound socket, and the client
// half of the readiness probe, are not ports the application bound.
func listeningPorts(procRoot string, pids []int, inodes map[string]bool) []int {
	seen := map[int]bool{}
	var ports []int
	for _, pid := range pids {
		for _, table := range []string{"tcp", "tcp6"} {
			f, err := os.Open(filepath.Join(procRoot, strconv.Itoa(pid), "net", table))
			if err != nil {
				continue
			}
			for _, e := range parseListenEntries(f) {
				if !inodes[e.inode] || seen[e.port] {
					continue
				}
				seen[e.port] = true
				ports = append(ports, e.port)
			}
			_ = f.Close()
		}
	}
	sort.Ints(ports)
	return ports
}

// parseListenEntries parses the LISTEN rows of a /proc/net/tcp table. The local
// address is HEXIP:HEXPORT and the inode is the tenth field; rows that do not
// match that shape are skipped rather than guessed at.
func parseListenEntries(r io.Reader) []listenEntry {
	var out []listenEntry
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64*1024), 1<<20)
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) < 10 || f[0] == "sl" {
			continue
		}
		if f[3] != "0A" { // TCP_LISTEN
			continue
		}
		i := strings.LastIndex(f[1], ":")
		if i < 0 {
			continue
		}
		port, err := strconv.ParseInt(f[1][i+1:], 16, 32)
		if err != nil {
			continue
		}
		out = append(out, listenEntry{port: int(port), inode: f[9]})
	}
	return out
}
