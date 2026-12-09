package spec

import (
	"reflect"
	"testing"
)

// TestMergeEnv pins the layering rule the create path and projects.json both rely
// on: env is merged key by key, a key declared later wins, and an undeclared key
// is inherited. Nothing here replaces the whole map.
func TestMergeEnv(t *testing.T) {
	for _, tc := range []struct {
		name       string
		base, over map[string]string
		want       map[string]string
	}{
		{"both nil", nil, nil, nil},
		{"base only", map[string]string{"A": "1"}, nil, map[string]string{"A": "1"}},
		{"over only", nil, map[string]string{"A": "1"}, map[string]string{"A": "1"}},
		{
			name: "over wins per key",
			base: map[string]string{"A": "base", "B": "base"},
			over: map[string]string{"A": "over"},
			want: map[string]string{"A": "over", "B": "base"},
		},
		{
			name: "disjoint keys union",
			base: map[string]string{"A": "1"},
			over: map[string]string{"B": "2"},
			want: map[string]string{"A": "1", "B": "2"},
		},
		{"an empty over inherits", map[string]string{"A": "1"}, map[string]string{}, map[string]string{"A": "1"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := MergeEnv(tc.base, tc.over)
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("MergeEnv(%v, %v) = %v, want %v", tc.base, tc.over, got, tc.want)
			}
		})
	}

	// The result is a copy: writing through it must not reach base.
	base := map[string]string{"A": "1"}
	got := MergeEnv(base, map[string]string{"B": "2"})
	got["A"] = "mutated"
	if base["A"] != "1" {
		t.Errorf("MergeEnv mutated its base: base[A] = %q, want %q", base["A"], "1")
	}
}

// TestMergeBuild pins the layering rule for a build: a nil slice inherits and
// an explicitly empty (non-nil) slice cancels.
func TestMergeBuild(t *testing.T) {
	base := Build{Command: []string{"go", "build"}, Before: []string{"echo", "before"}}
	for _, tc := range []struct {
		name    string
		over    Build
		wantCmd []string
		wantBef []string
	}{
		{"nil over inherits", Build{}, base.Command, base.Before},
		{"command overrides", Build{Command: []string{"make"}}, []string{"make"}, base.Before},
		{"empty command cancels", Build{Command: []string{}}, []string{}, base.Before},
		{"before overrides", Build{Before: []string{"true"}}, base.Command, []string{"true"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := MergeBuild(base, tc.over)
			if !reflect.DeepEqual(got.Command, tc.wantCmd) || !reflect.DeepEqual(got.Before, tc.wantBef) {
				t.Errorf("MergeBuild(%+v, %+v) = %+v, want cmd %v before %v", base, tc.over, got, tc.wantCmd, tc.wantBef)
			}
		})
	}
}

// TestMergeRun pins the run layering: nil Command, zero Ports, and empty
// Health all inherit, and env merges key by key.
func TestMergeRun(t *testing.T) {
	base := Run{Command: []string{"serve"}, Ports: 2, Health: "/h", Env: map[string]string{"A": "1"}}

	got := MergeRun(base, Run{})
	if !reflect.DeepEqual(got, base) {
		t.Errorf("MergeRun with an empty over = %+v, want the base %+v", got, base)
	}

	got = MergeRun(base, Run{Command: []string{"make"}, Ports: 3, Health: "/x", Env: map[string]string{"B": "2"}})
	want := Run{Command: []string{"make"}, Ports: 3, Health: "/x", Env: map[string]string{"A": "1", "B": "2"}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("MergeRun = %+v, want %+v", got, want)
	}

	// An empty command slice cancels the inherited command; ports and health
	// fall back when the override leaves them at their zero value.
	got = MergeRun(base, Run{Command: []string{}})
	if len(got.Command) != 0 || got.Ports != 2 || got.Health != "/h" {
		t.Errorf("MergeRun(empty command) = %+v, want an empty command with the base ports and health", got)
	}
}
