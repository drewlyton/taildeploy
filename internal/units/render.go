package units

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
)

// argVar matches a ${NAME} placeholder in a command argument.
var argVar = regexp.MustCompile(`\$\{([^}]*)\}`)

// envKey is a legal systemd Environment= variable name: a letter or underscore
// followed by letters, digits, or underscores. systemd itself refuses anything
// else ("Variable names cannot be empty or start with a digit"), and a name it
// refuses is a unit that never loads, so the rule is checked here rather than
// left to systemd.
var envKey = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// ValidEnvKey reports whether key can be a systemd Environment= variable name.
func ValidEnvKey(key string) bool { return envKey.MatchString(key) }

// EscapeEnvironmentValue escapes v so it can be written as the value of a
// systemd Environment= assignment, per systemd.syntax(7) and systemd.exec(5):
//
//   - `"` and `\` are escaped with a backslash;
//   - `%` is doubled, because Environment= performs specifier expansion, so a
//     bare `%` would be consumed as (or fail to resolve as) a specifier;
//   - a control character (newline, carriage return, tab, DEL, ...) is refused:
//     systemd rejects non-printable characters in Environment=, and a newline
//     has no representation inside a unit file line at all.
//
// The caller wraps the result in double quotes; a value carrying whitespace is
// only a single assignment inside quotes.
func EscapeEnvironmentValue(v string) (string, error) {
	for i := 0; i < len(v); i++ {
		if v[i] < 0x20 || v[i] == 0x7f {
			return "", fmt.Errorf("control character 0x%02x cannot appear in an Environment= value (systemd rejects non-printable values, and a newline cannot be written in a unit line at all)", v[i])
		}
	}
	var b strings.Builder
	b.Grow(len(v) + 2)
	for i := 0; i < len(v); i++ {
		switch v[i] {
		case '"', '\\':
			b.WriteByte('\\')
			b.WriteByte(v[i])
		case '%':
			b.WriteString("%%")
		default:
			b.WriteByte(v[i])
		}
	}
	return b.String(), nil
}

// ValidateEnv rejects the first environment entry an Environment= line could
// not carry: a key that is not a legal variable name, or a value with a control
// character. Keys are visited in lexical order so the error is deterministic.
// It lets a create fail with a 422 before a build instead of leaving a unit
// that systemd refuses to load.
func ValidateEnv(env map[string]string) error {
	for _, k := range sortedKeys(env) {
		if !ValidEnvKey(k) {
			return fmt.Errorf("%q is not a legal environment variable name ([A-Za-z_][A-Za-z0-9_]*)", k)
		}
		if _, err := EscapeEnvironmentValue(env[k]); err != nil {
			return fmt.Errorf("value for %q: %w", k, err)
		}
	}
	return nil
}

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
