package record

import (
	"math"
	"math/rand"
	"testing"
	"time"

	"github.com/simpleiot/simpleiot/data"
)

type pair struct{ t, v float64 }

// slopeRun feeds a signal to the slope filter, sampled every dt seconds, and
// returns the samples and the stored points
func slopeRun(t *testing.T, s Settings, dt, length float64, signal func(t float64) float64) (in, out []pair) {
	t.Helper()
	s.Mode = Slope
	if s.Period == 0 {
		s.Period = 240 * time.Second
	}
	var f Filter
	last := math.Inf(-1)
	for at := 0.0; at < length; at += dt {
		now := start.Add(time.Duration(at * float64(time.Second)))
		p := data.NewPointFloat("v", "", signal(at))
		p.Time = now
		in = append(in, pair{at, p.Val()})
		got := f.Add(s, p, now)
		for _, sp := range got {
			o := pair{sp.Time.Sub(start).Seconds(), sp.Val()}
			if o.t <= last {
				t.Fatalf("stored %v after a point at %v", o, last)
			}
			last = o.t
			out = append(out, o)
		}
		if len(got) > 0 && last != at {
			t.Fatalf("the last point stored at %v is from %v", at, last)
		}
	}
	return in, out
}

// maxError is the largest difference between a signal and the lines drawn
// between its stored points
func maxError(in, out []pair) float64 {
	worst := 0.0
	i := 0
	for _, s := range in {
		for i+1 < len(out) && out[i+1].t <= s.t {
			i++
		}
		if i+1 >= len(out) {
			break
		}
		a, b := out[i], out[i+1]
		v := a.v + (b.v-a.v)*(s.t-a.t)/(b.t-a.t)
		worst = max(worst, math.Abs(v-s.v))
	}
	return worst
}

func has(out []pair, want pair, dt, dv float64) bool {
	for _, o := range out {
		if math.Abs(o.t-want.t) <= dt && math.Abs(o.v-want.v) <= dv {
			return true
		}
	}
	return false
}

func noise(sd float64) func() float64 {
	r := rand.New(rand.NewSource(1))
	return func() float64 { return sd * r.NormFloat64() }
}

func TestSlopeStep(t *testing.T) {
	n := noise(0.1)
	in, out := slopeRun(t, Settings{}, 5, 3600, func(at float64) float64 {
		if at >= 1800 {
			return 50 + n()
		}
		return 40 + n()
	})
	if !has(out, pair{1795, 40}, 0, 0.5) || !has(out, pair{1800, 50}, 0, 0.5) {
		t.Errorf("both sides of the step should be stored: %v", out)
	}
	if e := maxError(in, out); e > 1 {
		t.Errorf("error %v", e)
	}
	if len(out) > 40 {
		t.Errorf("stored %v of %v", len(out), len(in))
	}
}

func TestSlopeRamp(t *testing.T) {
	in, out := slopeRun(t, Settings{}, 5, 3600, func(at float64) float64 { return at / 100 })
	if e := maxError(in, out); e > 0.01 {
		t.Errorf("error %v", e)
	}
	if len(out) > 20 {
		t.Errorf("stored %v of %v", len(out), len(in))
	}
}

func TestSlopeNoisyFlat(t *testing.T) {
	n := noise(1)
	in, out := slopeRun(t, Settings{}, 5, 6*3600, func(float64) float64 { return n() })
	// one per period is 90
	if len(out) > 130 {
		t.Errorf("stored %v of %v", len(out), len(in))
	}
}

// A reading that moves in fixed increments and wavers between two of them
func TestSlopeIncrements(t *testing.T) {
	n := noise(0.3)
	in, out := slopeRun(t, Settings{}, 5, 6*3600, func(float64) float64 {
		return math.Round((40.2+n())*2) / 2
	})
	if len(out) > 150 {
		t.Errorf("stored %v of %v", len(out), len(in))
	}
}

// A signal that has been flat stores its first change, and each change of an
// on and off signal
func TestSlopeAfterFlat(t *testing.T) {
	_, out := slopeRun(t, Settings{}, 5, 7200, func(at float64) float64 {
		if at >= 3600 && int(at/600)%2 == 1 {
			return 100
		}
		return 0
	})
	for at := 4200.0; at < 7200; at += 600 {
		v := 0.0
		if int(at/600)%2 == 1 {
			v = 100
		}
		if !has(out, pair{at, v}, 0, 0) || !has(out, pair{at - 5, 100 - v}, 0, 0) {
			t.Errorf("change at %v not stored", at)
		}
	}
}

func TestSlopeSpike(t *testing.T) {
	for _, dt := range []float64{1, 5, 60, 120} {
		_, out := slopeRun(t, Settings{Period: time.Hour}, dt, 200*dt, func(at float64) float64 {
			if at == 100*dt {
				return 50
			}
			return 20
		})
		for _, want := range []pair{{99 * dt, 20}, {100 * dt, 50}, {101 * dt, 20}} {
			if !has(out, want, 0, 0) {
				t.Errorf("every %v s: %v not stored: %v", dt, want, out)
			}
		}
	}
}

// bump rises to a top at 1000 s and falls again, over 400 s each way
func bump(at float64) float64 {
	return max(0, 1-math.Abs(at-1000)/400)
}

func TestSlopePeaks(t *testing.T) {
	n := noise(0.1)
	for _, c := range []struct {
		name   string
		signal func(float64) float64
		want   pair
		dt, dv float64
	}{
		{"peak", func(at float64) float64 { return 40 + 20*bump(at) }, pair{1000, 60}, 0, 0},
		{"valley", func(at float64) float64 { return 40 - 20*bump(at) }, pair{1000, 20}, 0, 0},
		{"flat top", func(at float64) float64 { return 40 + min(20*bump(at), 15) }, pair{1000, 55}, 100, 0},
		{"noise", func(at float64) float64 { return 40 + 20*bump(at) + n() }, pair{1000, 60}, 15, 0.5},
	} {
		in, out := slopeRun(t, Settings{}, 5, 2000, c.signal)
		if !has(out, c.want, c.dt, c.dv) {
			t.Errorf("%v: top not stored: %v", c.name, out)
		}
		for _, o := range out {
			found := false
			for _, i := range in {
				found = found || i == o
			}
			if !found {
				t.Errorf("%v: stored %v, which was not a sample", c.name, o)
			}
		}
		if len(out) > 40 {
			t.Errorf("%v: stored %v of %v", c.name, len(out), len(in))
		}
	}
}

func TestSlopeSampleRates(t *testing.T) {
	signal := func(at float64) float64 { return 50 + 10*math.Sin(2*math.Pi*at/1200) }
	for _, dt := range []float64{1, 5, 10} {
		in, out := slopeRun(t, Settings{}, dt, 7200, signal)
		if e := maxError(in, out); e > 1 {
			t.Errorf("every %v s: error %v", dt, e)
		}
		for top := 300.0; top < 7100; top += 600 {
			// a sample stored just before the turn can stand for it,
			// when the turn adds too little to it to count
			if !has(out, pair{top, signal(top)}, 100, 1) {
				t.Errorf("every %v s: the turn at %v is not stored", dt, top)
			}
		}
	}
}

// A peak and a valley that show on the same sample are stored in order, which
// slopeRun checks.
func TestSlopeOrder(t *testing.T) {
	for _, flip := range []float64{1, -1} {
		values := []float64{0, 0.9, 1.8, 0.9, 0, -0.9, -1.8, -0.9, 0}
		_, out := slopeRun(t, Settings{MinChange: 1.7, Period: time.Hour}, 1, 9,
			func(at float64) float64 { return flip * values[int(at)] })
		if len(out) < 3 {
			t.Errorf("stored %v", out)
		}
	}
	n := noise(1)
	level := 40.0
	slopeRun(t, Settings{}, 1, 6*3600, func(at float64) float64 {
		if int(at)%1500 == 0 {
			level = 115 - level
		}
		return math.Round((level+0.2*n())*2) / 2
	})
}

func TestSlopeMinChange(t *testing.T) {
	_, out := slopeRun(t, Settings{MinChange: 5, Period: time.Hour}, 5, 2000, func(at float64) float64 {
		return 40 + 4*bump(at)
	})
	if len(out) != 1 {
		t.Errorf("a peak below the smallest change was stored: %v", out)
	}
}

func TestSlopeOtherValues(t *testing.T) {
	var f Filter
	s := Settings{Mode: Slope, Period: time.Hour}
	for i, c := range []struct {
		p    data.Point
		want int
	}{
		{data.NewPointString("v", "", "a"), 1},
		{data.NewPointString("v", "", "a"), 0},
		{data.NewPointString("v", "", "b"), 1},
		{data.NewPointFloat("v", "", 1), 1},
		{data.NewPointFloat("v", "", 1), 0},
		{data.NewPointFloat("v", "", math.NaN()), 1},
		{data.NewPointFloat("v", "", math.NaN()), 0},
		{data.NewPointInt("v", "", 7), 1},
		{data.NewPointInt("v", "", 7), 0},
	} {
		c.p.Time = start.Add(time.Duration(i) * time.Second)
		if got := f.Add(s, c.p, c.p.Time); len(got) != c.want {
			t.Errorf("point %v: stored %v, want %v", i, len(got), c.want)
		}
	}
}

// A caller that could not write the points tries again with the filter it had
func TestSlopeCopy(t *testing.T) {
	s := Settings{Mode: Slope, Period: time.Hour}
	var f Filter
	add := func(f *Filter, i int, v float64) data.Points {
		p := data.NewPointFloat("v", "", v)
		p.Time = start.Add(time.Duration(i) * time.Second)
		return f.Add(s, p, p.Time)
	}
	for i := range 20 {
		add(&f, i, 1)
	}
	tried := f
	if got := add(&tried, 20, 9); len(got) != 2 {
		t.Fatalf("stored %v, want both sides of the step", got)
	}
	if got := add(&f, 21, 9); len(got) != 2 {
		t.Errorf("stored %v on the second try, want both sides of the step", got)
	}
}
