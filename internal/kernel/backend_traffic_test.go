package kernel

import (
	"math/rand"
	"reflect"
	"slices"
	"testing"
	"time"
)

// Independent copy of the preceding sampling algorithm, for exact results.
func referenceTrafficSample(b *trafficBuffer, at time.Time, c Counters) (uint64, uint64, bool) {
	if !b.at.IsZero() && !at.After(b.at) {
		return 0, 0, false
	}
	du, dd := uint64(0), uint64(0)
	baseline := b.at.IsZero() || c.Upload < b.last.Upload || c.Download < b.last.Download
	if !baseline {
		du, dd = c.Upload-b.last.Upload, c.Download-b.last.Download
	}
	gap := baseline || at.Sub(b.at) >= 10*time.Second
	v := b.view
	v.Known, v.Stale, v.At, v.Upload, v.Download = true, false, at, c.Upload, c.Download
	v.Up, v.Down, v.RateKnown = 0, 0, !gap
	if !gap {
		seconds := at.Sub(b.at).Seconds()
		v.Up, v.Down = float64(du)/seconds, float64(dd)/seconds
	}
	v.PeakUp, v.PeakDown = max(v.PeakUp, v.Up), max(v.PeakDown, v.Down)
	points, start := v.Points, 0
	cutoff := at.Add(-68 * time.Second)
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
	b.view, b.at, b.last, b.gap = v, at, c, gap
	return du, dd, true
}

func TestBackendTrafficExactHistoryAndImmutableSnapshots(t *testing.T) {
	var got, want trafficBuffer
	rng := rand.New(rand.NewSource(17))
	at := time.Unix(1796500000, 0)
	c := Counters{}
	var saved [][]TrafficPoint
	var contents [][]TrafficPoint
	for i := range 1800 {
		step := time.Millisecond
		if i > 600 {
			step = time.Duration(rng.Intn(12000)-1000) * time.Millisecond
		}
		at = at.Add(step)
		c.Upload += uint64(rng.Intn(5000))
		c.Download += uint64(rng.Intn(20000))
		if i%73 == 0 {
			c = Counters{}
		}
		a, b, ok := got.sample(at, c)
		x, y, valid := referenceTrafficSample(&want, at, c)
		if a != x || b != y || ok != valid || !reflect.DeepEqual(got.view, want.view) {
			t.Fatalf("sample %d differs", i)
		}
		if i%11 == 0 {
			saved = append(saved, got.view.Points)
			contents = append(contents, slices.Clone(got.view.Points))
		}
	}
	for i := range saved {
		if !slices.Equal(saved[i], contents[i]) {
			t.Fatalf("old history %d mutated", i)
		}
	}
}

func BenchmarkBackendTrafficSample(b *testing.B) {
	for _, interval := range []time.Duration{time.Second, time.Millisecond} {
		b.Run(interval.String(), func(b *testing.B) {
			var buffer trafficBuffer
			at := time.Unix(1796500000, 0)
			for i := range 300 {
				buffer.sample(at.Add(time.Duration(i)*interval), Counters{uint64(i), uint64(i * 3)})
			}
			b.ReportAllocs()
			b.ResetTimer()
			for i := range b.N {
				n := i + 300
				buffer.sample(at.Add(time.Duration(n)*interval), Counters{uint64(n), uint64(n * 3)})
			}
		})
	}
}
