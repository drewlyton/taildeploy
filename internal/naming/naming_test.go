package naming

import (
	"strings"
	"testing"
)

func TestSlug(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{"main", "main"},
		{"Main", "main"},
		{"feature/JIRA-123", "feature-jira-123"},
		{"feature//double", "feature-double"},
		{"a..b", "a-b"},
		{"---abc---", "abc"},
		{"v1.2.3", "v1-2-3"},
		{"under_score", "under-score"},
		{"", ""},
		{"///", ""},
		{"...", ""},
		{"ALL_CAPS", "all-caps"},
		{"trailing.", "trailing"},
	} {
		if got := Slug(tc.in); got != tc.want {
			t.Errorf("Slug(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestNodeName(t *testing.T) {
	for _, tc := range []struct{ project, ref, want string }{
		{"corp", "main", "corp-main"},
		{"corp", "refs/heads/main", "corp-main"},
		{"corp", "refs/tags/v1.2.3", "corp-v1-2-3"},
		{"Design-Prototypes", "feature/Hero-V2", "design-prototypes-feature-hero-v2"},
		{"corp", "", "corp"},
		{"", "main", "main"},
		{"", "", "taildeploy"},
		{"///", "...", "taildeploy"},
	} {
		if got := NodeName(tc.project, tc.ref); got != tc.want {
			t.Errorf("NodeName(%q, %q) = %q, want %q", tc.project, tc.ref, got, tc.want)
		}
	}
}

func TestNodeNameIsStableAndValid(t *testing.T) {
	// Case and redundant separators must not change the name, because a ref
	// typed by hand and a ref read from the remote have to agree.
	a := NodeName("corp", "feature/JIRA-123")
	b := NodeName("corp", "refs/heads/feature/JIRA-123")
	if a != b {
		t.Fatalf("normalized and raw ref disagree: %q vs %q", a, b)
	}

	for _, tc := range []struct{ project, ref string }{
		{"corp", "main"},
		{"corp", "dependabot/go_modules/go.opentelemetry.io/otel/exporters/otlp/otlpmetric/otlpmetrichttp-1.43.0"},
		{"design-prototypes", "19459-syspolicy-add-the-ability-to-read-string-arrays-from-system-configuration"},
		{"rep", "a-very-long-branch-name-that-goes-on-and-on-and-on-and-on-and-on-and-on-and-on"},
	} {
		got := NodeName(tc.project, tc.ref)
		if len(got) > MaxLabelLen {
			t.Errorf("NodeName(%q, %q) = %q, %d chars, exceeds %d", tc.project, tc.ref, got, len(got), MaxLabelLen)
		}
		if got != Slug(got) {
			t.Errorf("NodeName(%q, %q) = %q is not label-safe", tc.project, tc.ref, got)
		}
		if again := NodeName(tc.project, tc.ref); again != got {
			t.Errorf("NodeName(%q, %q) is not deterministic: %q then %q", tc.project, tc.ref, got, again)
		}
	}
}

func TestTruncatedNamesStayDistinct(t *testing.T) {
	// Two long refs sharing a long prefix must not collide after truncation.
	prefix := "19459-syspolicy-add-the-ability-to-read-string-arrays-from-system-configuration"
	a := NodeName("corp", prefix+"-one")
	b := NodeName("corp", prefix+"-two")
	if a == b {
		t.Fatalf("truncated names collided: %q", a)
	}
	if len(a) > MaxLabelLen || len(b) > MaxLabelLen {
		t.Fatalf("truncated names exceed the label limit: %q %q", a, b)
	}
	// The distinct tail must not be a bare truncation, or it would be
	// ambiguous to a human reading a URL.
	if a[:len(a)-hashLen-1] != b[:len(b)-hashLen-1] {
		t.Fatalf("expected a shared prefix, got %q and %q", a, b)
	}
}

func TestValidateName(t *testing.T) {
	for _, tc := range []struct {
		name    string
		in      string
		wantErr string // substring; "" means valid
	}{
		{"clean label", "myapp-feature-x", ""},
		{"bare project", "myapp", ""},
		{"empty", "", "empty"},
		{"reserved ui", "ui", "reserved"},
		{"uppercase", "MyApp", "clean label"},
		{"space", "bad name", "clean label"},
		{"underscore", "bad_name", "clean label"},
		{"trailing hyphen", "myapp-", "clean label"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidateName(tc.in)
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("ValidateName(%q) = %v, want nil", tc.in, err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("ValidateName(%q) = %v, want an error containing %q", tc.in, err, tc.wantErr)
			}
		})
	}
}

func TestSlugSeparatesCaseAndSeparators(t *testing.T) {
	// These are the genuine collision sources: distinct git refs that reduce
	// to the same label. NodeName cannot fix this, so the caller must detect
	// it. This test pins the behaviour so a future change is deliberate.
	pairs := [][2]string{
		{"feature/foo", "feature-foo"},
		{"Foo", "foo"},
	}
	for _, p := range pairs {
		if Slug(p[0]) != Slug(p[1]) {
			t.Errorf("expected %q and %q to collide", p[0], p[1])
		}
	}
}
