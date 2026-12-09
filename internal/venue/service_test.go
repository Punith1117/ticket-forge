package venue

import (
	"testing"
	"time"
)

func TestComputeAvailableSlots(t *testing.T) {
	base := time.Date(2026, 12, 10, 10, 0, 0, 0, time.UTC)
	windowEnd := base.Add(6 * time.Hour) // 10:00 -> 16:00

	tests := []struct {
		name   string
		booked []TimeSlot
		want   []TimeSlot
	}{
		{
			name:   "no bookings returns full window",
			booked: nil,
			want: []TimeSlot{
				{StartsAt: base, EndsAt: windowEnd},
			},
		},
		{
			name: "single booking in middle splits window",
			booked: []TimeSlot{
				{StartsAt: base.Add(2 * time.Hour), EndsAt: base.Add(3 * time.Hour)},
			},
			want: []TimeSlot{
				{StartsAt: base, EndsAt: base.Add(2 * time.Hour)},
				{StartsAt: base.Add(3 * time.Hour), EndsAt: windowEnd},
			},
		},
		{
			name: "gap shorter than 15 minutes is excluded",
			booked: []TimeSlot{
				{StartsAt: base.Add(10 * time.Minute), EndsAt: base.Add(2 * time.Hour)},
				{StartsAt: base.Add(2*time.Hour + 10*time.Minute), EndsAt: windowEnd.Add(-10 * time.Minute)},
			},
			want: []TimeSlot{},
		},
		{
			name: "booking spanning entire window leaves no available slots",
			booked: []TimeSlot{
				{StartsAt: base.Add(-1 * time.Hour), EndsAt: windowEnd.Add(1 * time.Hour)},
			},
			want: []TimeSlot{},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := computeAvailableSlots(base, windowEnd, tt.booked)
			if len(got) != len(tt.want) {
				t.Fatalf("got %d slots %+v, want %d slots %+v", len(got), got, len(tt.want), tt.want)
			}
			for i := range got {
				if !got[i].StartsAt.Equal(tt.want[i].StartsAt) || !got[i].EndsAt.Equal(tt.want[i].EndsAt) {
					t.Errorf("slot[%d] = (%v, %v), want (%v, %v)", i, got[i].StartsAt, got[i].EndsAt, tt.want[i].StartsAt, tt.want[i].EndsAt)
				}
			}
		})
	}
}

func TestResolveAvailabilityWindow(t *testing.T) {
	fixedNow := time.Date(2026, 12, 10, 10, 0, 0, 0, time.UTC)
	svc := &Service{now: func() time.Time { return fixedNow }}

	start, end, err := svc.resolveAvailabilityWindow(nil, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !start.Equal(fixedNow) || !end.Equal(fixedNow.Add(defaultAvailabilityWindow)) {
		t.Fatalf("got (%v, %v), want (%v, %v)", start, end, fixedNow, fixedNow.Add(defaultAvailabilityWindow))
	}

	// Window > 31 days should fail
	tooLong := fixedNow.Add(32 * 24 * time.Hour)
	if _, _, err := svc.resolveAvailabilityWindow(&fixedNow, &tooLong); err != ErrInvalidAvailabilityWindow {
		t.Fatalf("expected ErrInvalidAvailabilityWindow, got %v", err)
	}

	// End <= start should fail
	if _, _, err := svc.resolveAvailabilityWindow(&fixedNow, &fixedNow); err != ErrInvalidAvailabilityWindow {
		t.Fatalf("expected ErrInvalidAvailabilityWindow, got %v", err)
	}
}
