package record

import (
	"math"
	"time"

	"github.com/simpleiot/simpleiot/data"
)

// The slope filter keeps the shape of a signal: the samples on each side of a
// step, the top of each peak, the bottom of each valley, and enough of a bend
// that lines drawn between stored samples follow it. What counts as one is
// measured against the noise in the signal, which the filter learns.
// The idea comes from the SampleCompressor of PointWatch.

const (
	// slopeMemory is the time over which the average slope and the noise
	// are learned
	slopeMemory = 300 * time.Second
	// slopeStep is how many times the average slope a step is
	slopeStep = 5
	// slopeNoise is the noise level as a multiple of the RMS second
	// difference. For random noise that is about 6 standard deviations,
	// which is the range it covers in a few minutes at a few seconds per
	// sample. For a reading that moves in fixed increments, it is above one
	// increment unless the reading moves less than once in 12 samples.
	slopeNoise = 2.5
	// slopeMaxWeight is the most one sample adds to what is learned, so
	// that a spike is not already the average when the signal returns
	slopeMaxWeight = 0.1
	// slopePart is the smallest change that counts, as a part of the
	// signal's recent range, when that is more than the noise level
	slopePart = 0.03
	// slopeRange is the time over which the range is forgotten
	slopeRange = time.Hour
	// slopeSettle is how many samples count equally when learning starts
	slopeSettle = 10
)

// sample is a time and a value: the parts of a point that differ from one to
// the next
type sample struct {
	at int64
	v  float64
}

// point returns the sample as a point like p
func (s sample) point(p data.Point) data.Point {
	if p.DataType == data.PointDataTypeInt {
		p.PutInt(int64(s.v))
	} else {
		p.PutFloat(s.v)
	}
	p.Time = time.Unix(0, s.at)
	return p
}

// slopeState is what the slope filter remembers of a signal
type slopeState struct {
	prev sample
	// stored is the last sample stored, and hi and lo are the highest and
	// lowest since then
	stored, hi, lo sample
	// minSlope and maxSlope bound the lines from the stored sample that
	// pass close enough to every sample since
	minSlope, maxSlope float64
	// top and bottom are the recent range of the signal
	top, bottom float64
	// slope is the average of the slope without its sign, per second
	slope float64
	// noise is the mean square of the second difference, which a steady
	// slope does not add to
	noise float64
	// change is the last change in value, and stepSlope is its slope when
	// it was larger than the noise level, else 0
	change, stepSlope float64
	// count is how many samples were seen, up to slopeSettle
	count uint8
}

func newSlopeState(s sample) *slopeState {
	st := &slopeState{prev: s, count: 1, top: s.v, bottom: s.v}
	st.restart(s)
	return st
}

// restart notes that s was stored
func (st *slopeState) restart(s sample) {
	st.stored, st.hi, st.lo = s, s, s
	st.minSlope, st.maxSlope = math.Inf(-1), math.Inf(1)
}

// isOnOff reports whether a value can be that of an on and off signal
func isOnOff(v float64) bool { return v == 0 || v == 1 }

// bent reports whether a line from the stored sample to s would pass too far
// from a sample in between, and otherwise narrows the lines that later samples
// may use to those that pass s within tol.
func (st *slopeState) bent(s sample, tol float64) bool {
	dt := time.Duration(s.at - st.stored.at).Seconds()
	slope := (s.v - st.stored.v) / dt
	if slope < st.minSlope || slope > st.maxSlope {
		return true
	}
	st.minSlope = max(st.minSlope, slope-tol/dt)
	st.maxSlope = min(st.maxSlope, slope+tol/dt)
	return false
}

// add takes the next sample and returns the earlier samples to store, oldest
// first, and whether to store s itself.
func (st *slopeState) add(s sample, minChange float64) (earlier []sample, store bool) {
	dt := time.Duration(s.at - st.prev.at)
	forget := 1 - math.Exp(-dt.Seconds()/slopeRange.Seconds())
	st.top = max(s.v, st.top-forget*(st.top-s.v))
	st.bottom = min(s.v, st.bottom+forget*(s.v-st.bottom))

	// level is the smallest change that is part of the shape
	level := minChange
	if level <= 0 {
		level = max(slopeNoise*math.Sqrt(st.noise), slopePart*(st.top-st.bottom))
	}
	// a change of exactly minChange counts, as it does for Change, and a
	// signal without noise has no change of 0
	exceeds := func(d float64) bool {
		d = math.Abs(d)
		return d > level || (minChange > 0 && d == level)
	}

	// a peak or valley stands out from the last stored sample, and the
	// signal has turned back from it
	first, second := st.hi, st.lo
	if first.at > second.at {
		first, second = second, first
	}
	for _, ext := range []sample{first, second} {
		if exceeds(ext.v-st.stored.v) && exceeds(ext.v-s.v) &&
			(ext.v > s.v) == (ext.v > st.stored.v) {
			earlier = append(earlier, ext)
			store = true
		}
	}

	change := s.v - st.prev.v
	slope := change / dt.Seconds()
	stepSlope := 0.0
	if exceeds(change) {
		stepSlope = slope
		// samples after the first on a steady climb add nothing
		ratio := slope / st.stepSlope
		climbing := st.stepSlope != 0 && ratio > 0 && ratio <= 2
		if !climbing && math.Abs(slope) > slopeStep*st.slope {
			store = true
			earlier = st.withPrev(earlier)
		}
	}

	// each change of an on and off signal is an event, and never noise
	if minChange <= 0 && change != 0 && isOnOff(s.v) && isOnOff(st.prev.v) {
		store = true
		earlier = st.withPrev(earlier)
	}

	if !store && st.bent(s, level) {
		store = true
		// a turn that is still too small to be a peak is where it bent
		for _, ext := range []sample{first, second} {
			if ext.at > st.stored.at && exceeds(ext.v-st.stored.v) &&
				(ext.v > s.v) == (ext.v > st.stored.v) && ext.v != s.v {
				earlier = append(earlier, ext)
			}
		}
		// the previous sample is needed as well when the signal bent
		// right after it
		since := float64(st.prev.at-st.stored.at) / float64(s.at-st.stored.at)
		if math.Abs(st.stored.v+since*(s.v-st.stored.v)-st.prev.v) > 2*level {
			earlier = st.withPrev(earlier)
		}
	}

	st.learn(change, slope, dt)
	st.stepSlope = stepSlope
	st.change = change
	st.prev = s

	if store {
		st.restart(s)
	} else {
		if s.v >= st.hi.v {
			// the end of a flat top, where the signal turns
			st.hi = s
		}
		if s.v <= st.lo.v {
			st.lo = s
		}
	}
	return earlier, store
}

// withPrev adds the previous sample to those to store, unless it is stored or
// among them
func (st *slopeState) withPrev(earlier []sample) []sample {
	if st.prev.at > st.stored.at &&
		(len(earlier) == 0 || earlier[len(earlier)-1].at < st.prev.at) {
		return append(earlier, st.prev)
	}
	return earlier
}

// learn updates the average slope and the noise. Both are averages over time,
// so they do not depend on the sample rate.
func (st *slopeState) learn(change, slope float64, dt time.Duration) {
	byTime := min(1-math.Exp(-dt.Seconds()/slopeMemory.Seconds()), slopeMaxWeight)
	// weight is what the nth value counts for
	weight := func(n uint8) float64 {
		if n < slopeSettle {
			return max(byTime, 1/float64(n))
		}
		return byTime
	}

	st.slope += weight(st.count) * (math.Abs(slope) - st.slope)

	if st.count >= 2 {
		d := math.Abs(change - st.change)
		if st.count >= slopeSettle {
			// a step is not noise, so it counts for little, and noise
			// that starts is learned within a few minutes
			d = min(d, max(5*math.Sqrt(st.noise), d/10))
		}
		st.noise += weight(st.count-1) * (d*d - st.noise)
	}

	if st.count < slopeSettle {
		st.count++
	}
}

// addSlope is Add for the slope filter
func (f *Filter) addSlope(s Settings, p data.Point, now time.Time) data.Points {
	v, numeric := summary(p)
	finite := numeric && !math.IsNaN(v) && !math.IsInf(v, 0)

	if f.storedAt == 0 || f.slope == nil || !finite || p.Time.UnixNano() <= f.slope.prev.at {
		// text, and values with no slope, are stored when they change
		if f.storedAt == 0 || finite || f.Due(s, now) || f.changed(s, p) {
			f.slope = nil
			f.Stored(p, now)
			if finite {
				f.slope = newSlopeState(sample{p.Time.UnixNano(), v})
			}
			return data.Points{p}
		}
		return nil
	}

	// work on a copy, as the caller may discard this filter
	st := *f.slope
	f.slope = &st
	earlier, store := st.add(sample{p.Time.UnixNano(), v}, s.MinChange)
	if !store && !f.Due(s, now) {
		return nil
	}

	ret := make(data.Points, 0, len(earlier)+1)
	for _, e := range earlier {
		ret = append(ret, e.point(p))
	}
	f.Stored(p, now)
	return append(ret, p)
}
