// Package naming derives tailnet node names for deployments.
//
// A deployment's node name is its URL, so the name must be stable: the same
// project and ref must always produce the same name, on any machine, so a
// redeploy reuses the existing node, its URL, and its certificate. It must
// also be a valid DNS label, which the tailnet does not enforce for us — it
// only sanitizes and may append a collision counter, which silently changes
// the URL.
package naming

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
)

// MaxLabelLen is the DNS label limit for a node name.
const MaxLabelLen = 63

// hashLen is how many hex characters of the digest disambiguate truncated
// names. Seven is enough to make an accidental collision negligible while
// leaving the readable prefix as long as possible.
const hashLen = 7

// Slug reduces arbitrary input to a DNS-label-safe fragment: lowercase ASCII
// letters and digits, with every run of any other byte collapsed to a single
// hyphen, and no leading or trailing hyphen.
//
// It returns "" for input with no usable characters, which NodeName handles.
func Slug(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	trailingHyphen := false
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
			trailingHyphen = false
		case r >= 'A' && r <= 'Z':
			b.WriteRune(r + ('a' - 'A'))
			trailingHyphen = false
		default:
			// Every other byte - including '.', '_', '/', and '-' - becomes a
			// single hyphen. Runs collapse, and a leading hyphen is never
			// written because nothing has been emitted yet.
			if !trailingHyphen && b.Len() > 0 {
				b.WriteByte('-')
				trailingHyphen = true
			}
		}
	}
	return strings.TrimRight(b.String(), "-")
}

// ValidateName reports why name cannot be a deployment name. A name is the URL
// label, and the node and unit names are derived from it verbatim, so it must
// be a non-empty clean DNS label (Slug(name) == name) and must not be "ui",
// which the daemon's own node unit reserves. deploy and reconcile share it so
// the create path and the orchestrator cannot drift.
func ValidateName(name string) error {
	if name == "" {
		return errors.New("empty")
	}
	if name == "ui" {
		return fmt.Errorf("%q is reserved for the daemon's own node", name)
	}
	if Slug(name) != name {
		return fmt.Errorf("%q is not a clean label (use %q)", name, Slug(name))
	}
	return nil
}

// normalizeRef strips a fully qualified ref prefix so that "main",
// "refs/heads/main", and "refs/tags/main" all produce the same node name.
func normalizeRef(ref string) string {
	ref = strings.TrimSpace(ref)
	for _, prefix := range []string{"refs/heads/", "refs/tags/", "refs/remotes/"} {
		if strings.HasPrefix(ref, prefix) {
			ref = strings.TrimPrefix(ref, prefix)
			break
		}
	}
	return ref
}

// NodeName derives a deterministic tailnet node name from a project and a
// ref.
//
// The common case is "<project>-<ref>" slugged. When that exceeds the DNS label
// limit the tail is replaced by a digest of the original inputs, so two long
// refs sharing a prefix still get distinct, stable names rather than one
// silently suffixed by the control server.
func NodeName(project, ref string) string {
	parts := make([]string, 0, 2)
	if r := Slug(project); r != "" {
		parts = append(parts, r)
	}
	if r := Slug(normalizeRef(ref)); r != "" {
		parts = append(parts, r)
	}
	name := strings.Trim(strings.Join(parts, "-"), "-")
	if name == "" {
		name = "taildeploy"
	}
	if len(name) <= MaxLabelLen {
		return name
	}
	prefix := strings.TrimRight(name[:MaxLabelLen-hashLen-1], "-")
	if prefix == "" {
		prefix = "taildeploy"
	}
	return prefix + "-" + digest(project, ref)
}

// digest is a stable short hash of the raw inputs. It is computed from the
// unslugged values so two refs that slug identically still separate.
func digest(project, ref string) string {
	sum := sha256.Sum256([]byte(project + "\x00" + normalizeRef(ref)))
	return hex.EncodeToString(sum[:])[:hashLen]
}
