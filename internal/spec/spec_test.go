package spec

import (
	"reflect"
	"testing"
)

// TestMergeEnv pins the layering rule the create path and repos.json both rely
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
