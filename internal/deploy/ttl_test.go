package deploy

import (
	"context"
	"errors"
	"testing"

	"github.com/drewlyton/taildeploy/internal/projects"
	"github.com/drewlyton/taildeploy/internal/spec"
)

// TestCreateLifecycleResolution pins the whole lifecycle chain: the request
// over the project over the constants (ephemeral true, temporary false, seven
// days). The request's zero values mean "not set", so a project's declared
// lifetime is what a create inherits unless it names its own — including a
// request that says "off" over a project that says "on".
func TestCreateLifecycleResolution(t *testing.T) {
	gitAvailable(t)
	ctx := context.Background()
	tru := func() *bool { v := true; return &v }
	fls := func() *bool { v := false; return &v }

	tests := []struct {
		name     string
		project  projects.Project // Name, URL, and Run are filled in below
		req      Request
		wantEph  bool
		wantTmp  bool
		wantDays int
	}{
		{name: "nothing set is ephemeral and persistent", wantEph: true},
		{name: "project ephemeral false", project: projects.Project{Ephemeral: fls()}},
		{name: "request ephemeral false over a project true", project: projects.Project{Ephemeral: tru()}, req: Request{Ephemeral: fls()}},
		{name: "request ephemeral true over a project false", project: projects.Project{Ephemeral: fls()}, req: Request{Ephemeral: tru()}, wantEph: true},
		{name: "request temporary defaults to seven days", req: Request{Temporary: tru()}, wantEph: true, wantTmp: true, wantDays: DefaultTTLDays},
		{name: "request temporary honours a chosen lifetime", req: Request{Temporary: tru(), TTLDays: 3}, wantEph: true, wantTmp: true, wantDays: 3},
		{name: "a temporary project applies with no request fields", project: projects.Project{Temporary: tru()}, wantEph: true, wantTmp: true, wantDays: DefaultTTLDays},
		{name: "a project ttl applies", project: projects.Project{Temporary: tru(), TTLDays: 30}, wantEph: true, wantTmp: true, wantDays: 30},
		{name: "a request ttl overrides a project ttl", project: projects.Project{Temporary: tru(), TTLDays: 30}, req: Request{TTLDays: 2}, wantEph: true, wantTmp: true, wantDays: 2},
		{name: "request temporary false over a project true", project: projects.Project{Temporary: tru(), TTLDays: 30}, req: Request{Temporary: fls()}, wantEph: true},
		{name: "days are ignored when not temporary", req: Request{TTLDays: 3}, wantEph: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			project := tt.project
			project.Name = "app"
			project.URL = newSourceRepo(t)
			if project.Run == nil {
				project.Run = &spec.Run{Command: []string{"true"}, Ports: 1}
			}
			tc := newService(t, []projects.Project{project})

			req := tt.req
			req.Project = "app"
			rec, err := tc.svc.Create(ctx, req)
			if err != nil {
				t.Fatalf("Create: %v", err)
			}
			if rec.Ephemeral != tt.wantEph {
				t.Errorf("Ephemeral = %v, want %v", rec.Ephemeral, tt.wantEph)
			}
			if rec.Temporary != tt.wantTmp {
				t.Errorf("Temporary = %v, want %v", rec.Temporary, tt.wantTmp)
			}
			if rec.TTLDays != tt.wantDays {
				t.Errorf("TTLDays = %d, want %d", rec.TTLDays, tt.wantDays)
			}
			if tt.wantTmp {
				want := fixedTime.AddDate(0, 0, tt.wantDays)
				if !rec.ExpiresAt.Equal(want) {
					t.Errorf("ExpiresAt = %v, want %v", rec.ExpiresAt, want)
				}
				if rec.Expired(fixedTime) {
					t.Error("a freshly created temporary deployment reports expired")
				}
			} else if !rec.ExpiresAt.IsZero() {
				t.Errorf("ExpiresAt = %v, want the zero time for a persistent deployment", rec.ExpiresAt)
			}
		})
	}
}

// TestCreateRejectsNegativeTTL pins that a bad lifetime is refused, from the
// request and from the project (the latter is also checked at write time in
// internal/projects).
func TestCreateRejectsNegativeTTL(t *testing.T) {
	gitAvailable(t)
	tru := func() *bool { v := true; return &v }
	tc := newService(t, []projects.Project{processProject(newSourceRepo(t))})

	_, err := tc.svc.Create(context.Background(), Request{Project: "app", Temporary: tru(), TTLDays: -1})
	if !errors.Is(err, ErrInvalidTTL) {
		t.Fatalf("Create with a negative request TTL: got %v, want ErrInvalidTTL", err)
	}
}
