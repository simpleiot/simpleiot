package record

import (
	"math"
	"testing"
	"time"
)

// rise is flat for 1000 s, then rises by 35 and levels off
func rise(tau float64) func(float64) float64 {
	return func(at float64) float64 {
		if at < 1000 {
			return 40
		}
		return 40 + 35*(1-math.Exp(-(at-1000)/tau))
	}
}

// A reading that levels off, bends into a ramp, or drifts is stored closely
// enough to draw, however long the period is
func TestSlopeBend(t *testing.T) {
	n := noise(0.1)
	for _, c := range []struct {
		name   string
		signal func(float64) float64
		err    float64
		// maxCount is for a sample every 5 s or more. At 1 s, noise and
		// rounding store more.
		maxCount int
	}{
		{"rise", rise(300), 2, 40},
		{"slow rise", rise(1200), 2, 40},
		{"noisy rise", func(at float64) float64 { return rise(300)(at) + n() }, 2, 40},
		{"rounded rise", func(at float64) float64 { return math.Round((rise(300)(at)+n())*2) / 2 }, 2.5, 60},
		{"ramp from flat", func(at float64) float64 { return 40 + max(0, at-2000)/100 }, 2, 40},
		{"sine", func(at float64) float64 { return 50 + 10*math.Sin(2*math.Pi*at/3600) }, 1.5, 60},
		{"noisy sine", func(at float64) float64 { return 50 + 10*math.Sin(2*math.Pi*at/3600) + n() }, 1.5, 60},
	} {
		for _, dt := range []float64{1, 5, 30} {
			in, out := slopeRun(t, Settings{Period: 10 * time.Minute}, dt, 7200, c.signal)
			e := maxError(in, out)
			t.Logf("%-15v every %2v s: error %.2f, stored %v of %v", c.name, dt, e, len(out), len(in))
			if e > c.err {
				t.Errorf("%v every %v s: error %.2f", c.name, dt, e)
			}
			most := c.maxCount
			if dt < 5 {
				most = 200
			}
			if len(out) > most {
				t.Errorf("%v every %v s: stored %v", c.name, dt, len(out))
			}
		}
	}
}

// Every change of an on and off signal is stored, however often it changes,
// and whether it is polled or sent only when it changes
func TestSlopeOnOff(t *testing.T) {
	for _, every := range []int{1, 2, 3, 10} {
		in, out := slopeRun(t, Settings{Period: 10 * time.Minute}, 5, 3600, func(at float64) float64 {
			return float64(int(at/5) / every % 2)
		})
		for i := 1; i < len(in); i++ {
			if in[i].v != in[i-1].v && !has(out, in[i], 0, 0) {
				t.Errorf("changing every %v samples: %v not stored", every, in[i])
				break
			}
		}
	}
}
