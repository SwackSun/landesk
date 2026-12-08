package wire

import (
	"testing"
	"time"
)

func TestH264RateTracksSustainedFrameWrites(t *testing.T) {
	var rate VideoRate
	now := time.Unix(1, 0)
	observe := func(frames int, duration time.Duration) []int {
		var changes []int
		for i := 0; i < frames; i++ {
			if v := rate.Observe(now, duration); v != 0 {
				changes = append(changes, v)
			}
			now = now.Add(time.Second / 30)
		}
		return changes
	}
	if up := observe(160, time.Millisecond); len(up) != 1 || up[0] != 8000000 {
		t.Fatalf("healthy: %v", up)
	}
	if down := observe(65, 50*time.Millisecond); len(down) != 2 || down[0] != 6000000 || down[1] != 4000000 {
		t.Fatalf("congested: %v", down)
	}
	if low := observe(90, time.Second); len(low) != 0 {
		t.Fatalf("below floor: %v", low)
	}
}
