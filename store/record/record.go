// Package record decides which samples of a point are worth storing.
//
// It holds the filter for each recording policy (see the recordPolicy point
// in docs/ref/store.md) and does no I/O: a filter is given a sample and
// returns the points to write. The store finds the policy that applies to a
// point, keeps one filter for each point a policy limits, and does the
// writing.
package record

import (
	"hash/fnv"
	"math"
	"time"

	"github.com/simpleiot/simpleiot/data"
)

// Mode is how the samples of a point are stored
type Mode uint8

const (
	// All stores every sample
	All Mode = iota
	// None stores nothing
	None
	// Period stores the average of the samples in each period
	Period
	// Change stores a sample that differs from the last one stored, and one
	// per period
	Change
	// Slope stores the shape of a signal: its steps, peaks, and valleys,
	// and one sample per period
	Slope
)

// ParseMode returns the mode a recordPolicy value names. ok is false for a
// value that does not set how samples are stored, which includes "sample".
func ParseMode(s string) (m Mode, ok bool) {
	switch s {
	case data.PointValueRecordAll:
		return All, true
	case data.PointValueRecordNone:
		return None, true
	case data.PointValueRecordPeriod:
		return Period, true
	case data.PointValueRecordChange:
		return Change, true
	case data.PointValueRecordSlope:
		return Slope, true
	}
	return All, false
}

// Settings are a recording policy and what it is configured with
type Settings struct {
	Mode Mode
	// Period is the time between stored samples, or the longest gap between
	// them for a mode that looks at values
	Period time.Duration
	// MinChange is the smallest change worth storing, in the units of the
	// point. Zero lets the mode decide.
	MinChange float64
}

// Filtered reports whether samples need a filter: the other modes store
// everything or nothing.
func (s Settings) Filtered() bool {
	return s.Mode != All && s.Mode != None
}

// Filter decides which samples of one point are stored. The zero value is
// ready for use and stores the first sample it is given.
//
// It is a small value, so a caller can work on a copy and keep it only once
// the points are written.
type Filter struct {
	// storedAt is when a point was last stored, in nanoseconds by the
	// clock of the instance; zero before the first
	storedAt int64
	// value is the last stored value: a number, or for anything else the
	// bits of a hash of it
	value   float64
	numeric bool
	// onOff is whether the samples averaged so far are all 0 or 1
	onOff bool
	// count and mean are of the numbers since a point was last stored, and
	// only used by Period
	count uint32
	mean  float64
	// slope is only used by Slope, and nil until it has seen a number
	slope *slopeState
}

// Add returns the points to store now that sample p has arrived, in the order
// to write them. When p itself is stored it is the last one; when it is not,
// the caller holds it and stores Average of it once Due reports true.
func (f *Filter) Add(s Settings, p data.Point, now time.Time) data.Points {
	if s.Mode == Slope {
		return f.addSlope(s, p, now)
	}
	if s.Mode == Period {
		f.average(p)
	}
	if f.storedAt == 0 || f.Due(s, now) || (s.Mode == Change && f.changed(s, p)) {
		avg := f.Average(p)
		f.Stored(p, now)
		return data.Points{avg}
	}
	return nil
}

func (f *Filter) average(p data.Point) {
	v, numeric := summary(p)
	if !numeric || math.IsNaN(v) || math.IsInf(v, 0) {
		f.Restart()
		return
	}
	if f.count == 0 {
		f.onOff = true
	}
	f.count++
	f.mean += (v - f.mean) / float64(f.count)
	f.onOff = f.onOff && (v == 0 || v == 1)
}

// Average returns the point to store for p, the newest sample. With Period
// that is the average since a point was last stored, at the time of p. Text
// and on/off values have no useful average, so they are returned as they are,
// as is every point in the other modes.
func (f *Filter) Average(p data.Point) data.Point {
	if f.count < 2 || f.onOff {
		return p
	}
	p.PutFloat(f.mean)
	return p
}

// Restart leaves the samples so far out of the average
func (f *Filter) Restart() {
	f.count, f.mean = 0, 0
}

// Due reports whether the period has passed since a point was last stored
func (f *Filter) Due(s Settings, now time.Time) bool {
	return f.age(now) >= s.Period
}

// Quiet reports whether nothing has been stored for several periods. With no
// sample held, that means none arrived, and the filter can be dropped.
func (f *Filter) Quiet(s Settings, now time.Time) bool {
	return f.age(now) >= 5*s.Period
}

func (f *Filter) age(now time.Time) time.Duration {
	return time.Duration(now.UnixNano() - f.storedAt)
}

// Stored records that p was stored, whether or not the filter chose it
func (f *Filter) Stored(p data.Point, now time.Time) {
	f.storedAt = now.UnixNano()
	f.value, f.numeric = summary(p)
	f.Restart()
	if f.slope != nil {
		st := *f.slope
		st.restart(sample{p.Time.UnixNano(), f.value})
		f.slope = &st
	}
}

func (f *Filter) changed(s Settings, p data.Point) bool {
	v, numeric := summary(p)
	if numeric != f.numeric {
		return true
	}
	if !numeric {
		return math.Float64bits(v) != math.Float64bits(f.value)
	}
	if math.IsNaN(v) || math.IsNaN(f.value) {
		return math.IsNaN(v) != math.IsNaN(f.value)
	}
	if s.MinChange > 0 {
		return math.Abs(v-f.value) >= s.MinChange
	}
	return v != f.value
}

// summary reduces a point's value to what changed compares
func summary(p data.Point) (v float64, numeric bool) {
	if p.Numeric() {
		return p.Val(), true
	}
	h := fnv.New64a()
	_, _ = h.Write([]byte{byte(p.DataType)})
	_, _ = h.Write(p.Data)
	return math.Float64frombits(h.Sum64()), false
}
