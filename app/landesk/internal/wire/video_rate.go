package wire

import "time"

// VideoRate starts at 6 Mbps. Repeated blocked frame writes lower the target.
// A clear five-second window with sustained frame traffic permits one step up.
type VideoRate struct {
	start                time.Time
	target, frames, slow int
}

func (r *VideoRate) Observe(now time.Time, write time.Duration) int {
	if r.start.IsZero() {
		r.start, r.target = now, 6000000
	}
	r.frames++
	if write > 33*time.Millisecond {
		r.slow++
	}
	next := r.target
	switch {
	case r.slow >= 3 && now.Sub(r.start) >= time.Second:
		if next > 4000000 {
			next -= 2000000
		}
	case now.Sub(r.start) >= 5*time.Second:
		if r.slow == 0 && r.frames >= 60 && next < 8000000 {
			next += 2000000
		}
	default:
		return 0
	}
	r.start, r.frames, r.slow = now, 0, 0
	if next == r.target {
		return 0
	}
	r.target = next
	return next
}
