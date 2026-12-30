package record

import (
	"math"
	"slices"
	"testing"
	"time"

	"github.com/simpleiot/simpleiot/data"
)

var start = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

// run feeds a filter one value a second and returns the seconds stored
func run(s Settings, values []float64) []int {
	var f Filter
	var ret []int
	for i, v := range values {
		now := start.Add(time.Duration(i) * time.Second)
		p := data.NewPointFloat("v", "", v)
		p.Time = now
		for _, sp := range f.Add(s, p, now) {
			ret = append(ret, int(sp.Time.Sub(start)/time.Second))
		}
	}
	return ret
}

func check(t *testing.T, got, want []int) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	for i := range got {
		if got[i] != want[i] {
			t.Fatalf("got %v, want %v", got, want)
		}
	}
}

func TestPeriod(t *testing.T) {
	check(t, run(Settings{Mode: Period, Period: 3 * time.Second},
		[]float64{1, 2, 3, 4, 5, 6, 7, 8}), []int{0, 3, 6})
}

func TestPeriodAverage(t *testing.T) {
	s := Settings{Mode: Period, Period: 3 * time.Second}
	for _, c := range []struct {
		name string
		in   []float64
		want []float64
	}{
		{"numbers", []float64{10, 1, 2, 6, 5, 5, 8}, []float64{10, 3, 6}},
		{"on and off", []float64{0, 1, 1, 0, 0, 0, 1}, []float64{0, 0, 1}},
		{"starts as on and off", []float64{0, 0, 1, 5}, []float64{0, 2}},
		{"after a value with no average", []float64{0, 9, math.NaN(), 4}, []float64{0, 4}},
	} {
		var f Filter
		var got []float64
		for i, v := range c.in {
			now := start.Add(time.Duration(i) * time.Second)
			p := data.NewPointFloat("v", "", v)
			p.Time = now
			for _, sp := range f.Add(s, p, now) {
				if !sp.Time.Equal(now) {
					t.Errorf("%v: stored at %v, want %v", c.name, sp.Time, now)
				}
				got = append(got, sp.Val())
			}
		}
		if !slices.Equal(got, c.want) {
			t.Errorf("%v: got %v, want %v", c.name, got, c.want)
		}
	}
}

func TestChange(t *testing.T) {
	long := time.Hour
	check(t, run(Settings{Mode: Change, Period: long},
		[]float64{1, 1, 1.1, 1.1, 1}), []int{0, 2, 4})

	// measured from the last stored value, so a slow drift is not missed
	check(t, run(Settings{Mode: Change, Period: long, MinChange: 1},
		[]float64{0, 0.5, 0.9, 1.2, 1.5, 0.1}), []int{0, 3, 5})

	check(t, run(Settings{Mode: Change, Period: 3 * time.Second},
		[]float64{1, 1, 1, 1, 1, 1, 1}), []int{0, 3, 6})

	nan := math.NaN()
	check(t, run(Settings{Mode: Change, Period: long, MinChange: 1},
		[]float64{nan, nan, 1, nan}), []int{0, 2, 3})
}

func TestChangeText(t *testing.T) {
	var f Filter
	s := Settings{Mode: Change, Period: time.Hour, MinChange: 5}
	for i, c := range []struct {
		p    data.Point
		want int
	}{
		{data.NewPointString("v", "", "a"), 1},
		{data.NewPointString("v", "", "a"), 0},
		{data.NewPointString("v", "", "b"), 1},
		{data.NewPointFloat("v", "", 0), 1},
		{data.NewPointString("v", "", ""), 1},
	} {
		if got := len(f.Add(s, c.p, start.Add(time.Duration(i)*time.Second))); got != c.want {
			t.Errorf("point %v: stored %v, want %v", i, got, c.want)
		}
	}
}

func TestDueAndQuiet(t *testing.T) {
	var f Filter
	s := Settings{Mode: Period, Period: time.Minute}
	f.Add(s, data.NewPointFloat("v", "", 1), start)
	if f.Due(s, start.Add(59*time.Second)) || !f.Due(s, start.Add(time.Minute)) {
		t.Error("due after one period")
	}
	if f.Quiet(s, start.Add(2*time.Minute)) || !f.Quiet(s, start.Add(5*time.Minute)) {
		t.Error("quiet after several periods")
	}
}
