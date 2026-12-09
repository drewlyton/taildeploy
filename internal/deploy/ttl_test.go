package deploy

import (
	"context"
	"errors"
	"testing"

	"github.com/drewlyton/tailsite/internal/projects"
)

func TestCreateTemporaryExpiry(t *testing.T) {
	gitAvailable(t)
	ctx := context.Background()

	tests := []struct {
		name       string
		req        Request
		wantTmp    bool
		wantDays   int
		wantOffset int // expiry from fixedTime, in days
	}{
		{name: "default is persistent", req: Request{Project: "app"}},
		{name: "temporary defaults to seven days", req: Request{Project: "app", Temporary: true}, wantTmp: true, wantDays: DefaultTTLDays, wantOffset: DefaultTTLDays},
		{name: "temporary honours a chosen lifetime", req: Request{Project: "app", Temporary: true, TTLDays: 3}, wantTmp: true, wantDays: 3, wantOffset: 3},
		{name: "days are ignored when not temporary", req: Request{Project: "app", TTLDays: 3}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tc := newService(t, []projects.Project{processProject(newSourceRepo(t))})
			rec, err := tc.svc.Create(ctx, tt.req)
			if err != nil {
				t.Fatalf("Create: %v", err)
			}
			if rec.Temporary != tt.wantTmp {
				t.Errorf("Temporary = %v, want %v", rec.Temporary, tt.wantTmp)
			}
			if rec.TTLDays != tt.wantDays {
				t.Errorf("TTLDays = %d, want %d", rec.TTLDays, tt.wantDays)
			}
			if tt.wantTmp {
				want := fixedTime.AddDate(0, 0, tt.wantOffset)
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

func TestCreateRejectsNegativeTTL(t *testing.T) {
	gitAvailable(t)
	tc := newService(t, []projects.Project{processProject(newSourceRepo(t))})
	_, err := tc.svc.Create(context.Background(), Request{Project: "app", Temporary: true, TTLDays: -1})
	if !errors.Is(err, ErrInvalidTTL) {
		t.Fatalf("Create with a negative TTL: got %v, want ErrInvalidTTL", err)
	}
}
