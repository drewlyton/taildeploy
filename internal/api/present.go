package api

import (
	"time"

	"github.com/drewlyton/taildeploy/internal/spec"
	"github.com/drewlyton/taildeploy/internal/store"
)

// deploymentJSON is store.Deployment re-presented for the wire. The field names
// are fixed by docs/05-api.md. Timestamps are strings so a zero BuiltAt can
// serialize as "" (never "0001-01-01T00:00:00Z"), and Ports is forced to an
// empty array when nil so a list is never null.
type deploymentJSON struct {
	Name      string     `json:"name"`
	Project   string     `json:"project"`
	Ref       string     `json:"ref"`
	Commit    string     `json:"commit"`
	Build     spec.Build `json:"build"`
	Run       spec.Run   `json:"run"`
	Ephemeral bool       `json:"ephemeral"`
	Temporary bool       `json:"temporary"`
	TTLDays   int        `json:"ttl_days"`
	ExpiresAt string     `json:"expires_at"`
	State     string     `json:"state"`
	URL       string     `json:"url"`
	Ports     []int      `json:"ports"`
	Tag       string     `json:"tag"`
	Tracked   bool       `json:"tracked"`
	Error     string     `json:"error"`
	CreatedAt string     `json:"created_at"`
	UpdatedAt string     `json:"updated_at"`
	BuiltAt   string     `json:"built_at"`
}

// present maps a stored record to its wire form. It echoes record.URL
// verbatim: the API reads the URL from the node via the record and never
// computes one.
func present(d store.Deployment) deploymentJSON {
	ports := d.Ports
	if ports == nil {
		ports = []int{}
	}
	return deploymentJSON{
		Name:      d.Name,
		Project:   d.Project,
		Ref:       d.Ref,
		Commit:    d.Commit,
		Build:     d.Build,
		Run:       d.Run,
		Ephemeral: d.Ephemeral,
		Temporary: d.Temporary,
		TTLDays:   d.TTLDays,
		ExpiresAt: formatTimeOrEmpty(d.ExpiresAt),
		State:     string(d.State),
		URL:       d.URL,
		Ports:     ports,
		Tag:       d.Tag,
		Tracked:   d.Tracked,
		Error:     d.Error,
		CreatedAt: d.CreatedAt.UTC().Format(time.RFC3339),
		UpdatedAt: d.UpdatedAt.UTC().Format(time.RFC3339),
		BuiltAt:   formatTimeOrEmpty(d.BuiltAt),
	}
}

// formatTimeOrEmpty renders t as RFC3339, or "" for the zero time.
func formatTimeOrEmpty(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}
