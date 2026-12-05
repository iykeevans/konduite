package integrations

import (
	"errors"
	"testing"
)

func TestProcessingOutcomeIsRecordedInIntegrationHealth(t *testing.T) {
	boom := errors.New("connection reset")
	skipped := func() map[string]any {
		ev := message("hi")
		ev["subtype"] = "channel_join"
		return ev
	}
	tests := []struct {
		name       string
		setup      func(*inboundFixture)
		event      func() map[string]any
		prior      *Health
		wantStatus Status
		wantCode   string
		wantErr    bool
		wantMarked bool
	}{
		{
			name:       "failed post degrades with the fixed code and retries",
			setup:      func(f *inboundFixture) { f.poster.err = boom },
			event:      func() map[string]any { return message("hi") },
			wantStatus: StatusDegraded,
			wantCode:   ErrCodePostFailed,
			wantErr:    true,
		},
		{
			name:       "forwarded message clears an earlier failure",
			event:      func() map[string]any { return message("hi") },
			prior:      &Health{LastErrorAt: &t0, LastErrorCode: ErrCodePostFailed},
			wantStatus: StatusHealthy,
			wantMarked: true,
		},
		{
			name:       "skipped event also counts as processed",
			event:      skipped,
			prior:      &Health{LastErrorAt: &t0, LastErrorCode: ErrCodePostFailed},
			wantStatus: StatusHealthy,
			wantMarked: true,
		},
		{
			name:       "a failed health write leaves the event unmarked so it retries",
			setup:      func(f *inboundFixture) { f.store.healthErr = boom },
			event:      func() map[string]any { return message("hi") },
			wantStatus: StatusHealthy,
			wantErr:    true,
			wantMarked: false,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newInboundFixture(t, ModeMirror)
			id := f.record(t, tt.event())
			if tt.setup != nil {
				tt.setup(&f)
			}
			if tt.prior != nil {
				f.store.health[f.integrationID] = *tt.prior
			}

			err := f.processor.Handle(t.Context(), deliveryFor(t, id))
			if (err != nil) != tt.wantErr {
				t.Fatalf("Handle error = %v, wantErr %v", err, tt.wantErr)
			}
			if got := len(f.store.marked) == 1; got != tt.wantMarked {
				t.Fatalf("marked = %v, want %v", got, tt.wantMarked)
			}
			h := f.store.health[f.integrationID]
			if got := h.Status(); got != tt.wantStatus {
				t.Fatalf("status = %q, want %q", got, tt.wantStatus)
			}
			if h.LastErrorCode != tt.wantCode {
				t.Fatalf("error code = %q, want %q", h.LastErrorCode, tt.wantCode)
			}
		})
	}
}
