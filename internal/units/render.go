package units

import (
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
)

// nodeBinary is the tssp executable as it appears in a rendered persistent
// unit. The transient manager resolves the real absolute path with
// exec.LookPath; the persistent template uses the bare name, which systemd's
// user manager resolves against its compiled-in PATH (/usr/local/bin et al.).
const nodeBinary = "tssp"

// argVar matches a ${NAME} placeholder in a command argument.
var argVar = regexp.MustCompile(`\$\{([^}]*)\}`)

// systemdNodeArgs returns the tssp argv for a deployment's node, exactly the
// flags the spike harness proves work (hack/spike/run-node.sh). It is pure so
// tests can pin it; the real manager prepends the resolved tssp path.
//
// --authkey-file is the only way the key is ever passed: never --authkey.
// --ephemeral is passed explicitly in both directions: tssp defaults it to
// true, so omitting the flag would make a persistent deployment ephemeral.
func systemdNodeArgs(s NodeSpec) []string {
	args := []string{
		"--serve", fmt.Sprintf("127.0.0.1:%d", s.Port),
		"--hostname", s.Name,
		"--state-dir", s.StateDir,
		"--authkey-file", s.AuthKeyFile,
		"--https", "auto",
	}
	if s.Tag != "" {
		args = append(args, "--tag", s.Tag)
	}
	if s.Identity {
		args = append(args, "--identity")
	}
	if s.Ephemeral {
		args = append(args, "--ephemeral")
	} else {
		args = append(args, "--ephemeral=false")
	}
	return args
}

// systemdAppArgs returns the application argv with ${PORTn}, ${PORT}, ${DATA},
// ${PUBLIC_URL}, ${RELEASE}, and ${SRC} replaced by their literal values.
// run.command is an argv array, never a shell string: no shell sits between
// systemd and the process.
func systemdAppArgs(s AppSpec) []string {
	return ExpandArgs(s.Args, s.Env)
}

// ExpandArgs replaces ${NAME} placeholders in each argument with the value
// from vars. Only keys present in vars are substituted; anything else is left
// untouched so a literal "${FOO}" the application understands survives.
func ExpandArgs(args []string, vars map[string]string) []string {
	out := make([]string, len(args))
	for i, a := range args {
		out[i] = argVar.ReplaceAllStringFunc(a, func(m string) string {
			key := m[2 : len(m)-1]
			if v, ok := vars[key]; ok {
				return v
			}
			return m
		})
	}
	return out
}

// Quote escapes a single argument for an ExecStart= line per systemd's rules:
// an argument containing whitespace, a quote, or a backslash is wrapped in
// double quotes, and any " or \ inside it is escaped with a backslash.
func Quote(arg string) string {
	if !strings.ContainsAny(arg, " \t\r\n\v\f\"\\") {
		return arg
	}
	var b strings.Builder
	b.Grow(len(arg) + 2)
	b.WriteByte('"')
	for i := 0; i < len(arg); i++ {
		if arg[i] == '"' || arg[i] == '\\' {
			b.WriteByte('\\')
		}
		b.WriteByte(arg[i])
	}
	b.WriteByte('"')
	return b.String()
}

// renderExecStart renders an argv as an ExecStart= line with systemd line
// continuations. A flag token is kept on the same line as the value that
// follows it (when that token does not itself start with "-"); every other
// argument gets its own line. The grouping is cosmetic: systemd parses the
// continuation back into the same argv.
func renderExecStart(argv []string) string {
	var lines []string
	for i := 0; i < len(argv); i++ {
		a := argv[i]
		if strings.HasPrefix(a, "-") && i+1 < len(argv) && !strings.HasPrefix(argv[i+1], "-") {
			lines = append(lines, Quote(a)+" "+Quote(argv[i+1]))
			i++
		} else {
			lines = append(lines, Quote(a))
		}
	}
	return "ExecStart=" + strings.Join(lines, " \\\n  ")
}

// RenderNodeUnit renders the persistent systemd unit file body for a node.
// Phase 1 starts nodes with systemd-run; this is the template the persistent
// path will write when it lands, pinned by a golden test.
func RenderNodeUnit(s NodeSpec) (string, error) {
	if s.Name == "" {
		return "", errors.New("units: node hostname is required")
	}
	argv := append([]string{nodeBinary}, systemdNodeArgs(s)...)

	var b strings.Builder
	b.WriteString("[Unit]\n")
	fmt.Fprintf(&b, "Description=taildeploy node %s\n", s.Deployment)
	b.WriteString("\n[Service]\n")
	b.WriteString("Type=simple\n")
	b.WriteString("Restart=on-failure\n")
	b.WriteString("RestartSec=2\n")
	b.WriteString(renderExecStart(argv))
	b.WriteString("\n")
	return b.String(), nil
}

// RenderAppUnit renders the persistent systemd unit file body for a process
// application. run.command is expanded to a literal argv and every Env entry
// is exported, so the process gets its ports, DATA directory, and public URL
// with no shell in between.
func RenderAppUnit(s AppSpec) (string, error) {
	if len(s.Args) == 0 {
		return "", errors.New("units: app has no command")
	}

	var b strings.Builder
	b.WriteString("[Unit]\n")
	fmt.Fprintf(&b, "Description=taildeploy app %s\n", s.Deployment)
	b.WriteString("\n[Service]\n")
	b.WriteString("Type=simple\n")
	if s.WorkingDir != "" {
		fmt.Fprintf(&b, "WorkingDirectory=%s\n", s.WorkingDir)
	}
	if s.EnvFile != "" {
		fmt.Fprintf(&b, "EnvironmentFile=-%s\n", s.EnvFile)
	}
	for _, k := range sortedKeys(s.Env) {
		fmt.Fprintf(&b, "Environment=%s=%s\n", k, s.Env[k])
	}
	b.WriteString(renderExecStart(systemdAppArgs(s)))
	b.WriteString("\n")
	if s.MemoryMax != "" {
		fmt.Fprintf(&b, "MemoryMax=%s\n", s.MemoryMax)
	}
	if s.CPUQuota != "" {
		fmt.Fprintf(&b, "CPUQuota=%s\n", s.CPUQuota)
	}
	if s.TasksMax > 0 {
		fmt.Fprintf(&b, "TasksMax=%d\n", s.TasksMax)
	}
	b.WriteString("Restart=on-failure\n")
	b.WriteString("RestartSec=2\n")
	return b.String(), nil
}

// sortedKeys returns the keys of m in lexical order, so rendered units are
// deterministic rather than depending on map iteration order.
func sortedKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
