package kernel

// TrafficSampleBuffer.cs: bounded session history and no interpolation timer.
import "time"

type TrafficPoint struct {
	At       time.Time
	Up, Down float64
	Gap      bool
}
type Traffic struct {
	Version                    uint64
	Known, RateKnown, Stale    bool
	At                         time.Time
	Upload, Download           uint64
	Up, Down, PeakUp, PeakDown float64
	Points                     []TrafficPoint // immutable after publication
}
type trafficBuffer struct {
	view Traffic
	last Counters
	at   time.Time
	gap  bool
}

func (b *trafficBuffer) sample(at time.Time, c Counters) (uint64, uint64, bool) {
	if !b.at.IsZero() && !at.After(b.at) {
		return 0, 0, false
	}
	du, dd := uint64(0), uint64(0)
	baseline := b.at.IsZero() || c.Upload < b.last.Upload || c.Download < b.last.Download
	if !baseline {
		du = c.Upload - b.last.Upload
		dd = c.Download - b.last.Download
	}
	gap := baseline || at.Sub(b.at) >= 10*time.Second
	v := b.view
	v.Known, v.Stale, v.At = true, false, at
	v.Upload, v.Download = c.Upload, c.Download
	v.Up, v.Down = 0, 0
	v.RateKnown = !gap
	if !gap {
		seconds := at.Sub(b.at).Seconds()
		v.Up = float64(du) / seconds
		v.Down = float64(dd) / seconds
	}
	v.PeakUp = max(v.PeakUp, v.Up)
	v.PeakDown = max(v.PeakDown, v.Down)
	points := v.Points
	cutoff := at.Add(-68 * time.Second)
	start := 0
	for start+1 < len(points) && points[start+1].At.Before(cutoff) {
		start++
	}
	if !gap {
		v.Points = append(append([]TrafficPoint(nil), points[start:]...), TrafficPoint{At: at, Up: v.Up, Down: v.Down, Gap: b.gap})
	} else {
		v.Points = points[start:]
	}
	if len(v.Points) > 256 {
		v.Points = v.Points[len(v.Points)-256:]
	}
	v.Version++
	b.view = v
	b.at = at
	b.last = c
	b.gap = gap
	return du, dd, true
}
