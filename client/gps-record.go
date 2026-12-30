package client

import (
	"math"
	"time"

	"github.com/simpleiot/simpleiot/data"
)

// Every fix is published, and this file decides which are stored. It is the
// client's decision rather than a recording policy's because distance and
// heading depend on the whole fix, and the store sees one point at a time.

const (
	gpsDefaultRecordDistance = 50
	gpsDefaultRecordInterval = 60
	// gpsRecordTurn is the change in heading, in degrees, worth storing
	gpsRecordTurn = 15
	// gpsMovingSpeed is the speed in m/s below which a heading is mostly
	// noise
	gpsMovingSpeed = 1
)

// gpsRecordConfig is what decides which fixes are stored
type gpsRecordConfig struct {
	all      bool
	distance float64
	interval time.Duration
}

func (g GPS) recordConfig() gpsRecordConfig {
	ret := gpsRecordConfig{
		all:      g.RecordAll,
		distance: g.RecordDistance,
		interval: pointDuration(g.RecordInterval, time.Second,
			gpsDefaultRecordInterval*time.Second, time.Second),
	}
	if !(ret.distance > 0) {
		ret.distance = gpsDefaultRecordDistance
	}
	return ret
}

// gpsRecorder decides which fixes are stored, from the last one that was. The
// zero value stores the first fix.
type gpsRecorder struct {
	started bool
	at      time.Time
	// the last stored value of each, nil until there is one
	lat, lon, heading   *float64
	fixType, fixQuality *int
}

// store reports whether a fix is stored, and if so measures from it from now
// on
func (r *gpsRecorder) store(fix gpsFix, now time.Time, config gpsRecordConfig) bool {
	if !config.all && r.started && now.Sub(r.at) < config.interval && !r.changed(fix, config) {
		return false
	}

	r.started = true
	r.at = now
	if fix.Latitude != nil && fix.Longitude != nil {
		r.lat, r.lon = fix.Latitude, fix.Longitude
	}
	if fix.Heading != nil {
		r.heading = fix.Heading
	}
	if fix.FixType != nil {
		r.fixType = fix.FixType
	}
	if fix.FixQuality != nil {
		r.fixQuality = fix.FixQuality
	}
	return true
}

func (r *gpsRecorder) changed(fix gpsFix, config gpsRecordConfig) bool {
	differs := func(v, last *int) bool {
		return v != nil && (last == nil || *v != *last)
	}
	if differs(fix.FixType, r.fixType) || differs(fix.FixQuality, r.fixQuality) {
		return true
	}

	if fix.Latitude != nil && fix.Longitude != nil &&
		(r.lat == nil || gpsDistance(*r.lat, *r.lon, *fix.Latitude, *fix.Longitude) >= config.distance) {
		return true
	}

	return fix.Heading != nil && fix.Speed != nil && *fix.Speed >= gpsMovingSpeed &&
		(r.heading == nil || gpsTurn(*r.heading, *fix.Heading) >= gpsRecordTurn)
}

// gpsTurn returns the angle between two headings, 0 to 180 degrees
func gpsTurn(a, b float64) float64 {
	d := gpsNormalizeHeading(b - a)
	return math.Min(d, 360-d)
}

// gpsDistance returns the great-circle distance in meters between two
// positions
func gpsDistance(lat1, lon1, lat2, lon2 float64) float64 {
	const rad = math.Pi / 180
	sinLat := math.Sin((lat2 - lat1) * rad / 2)
	sinLon := math.Sin((lon2 - lon1) * rad / 2)
	a := sinLat*sinLat + math.Cos(lat1*rad)*math.Cos(lat2*rad)*sinLon*sinLon
	return 2 * gpsEarthRadius * math.Asin(math.Sqrt(clamp(a, 0, 1)))
}

// gpsOutput publishes what a source produces: its fixes, its receive and error
// counts, and whether it is connected. It is local to the source goroutine, so
// it does not race with the Run loop.
type gpsOutput struct {
	gc  *GPSClient
	src *gpsSource

	recorder gpsRecorder
	// held is the last fix, while it is not stored
	held data.Points

	rx         int
	errorCount int
	// countsChanged is set while the counts are not stored
	countsChanged bool

	connected      bool
	connectedKnown bool
}

func newGPSOutput(gc *GPSClient, src *gpsSource) *gpsOutput {
	return &gpsOutput{gc: gc, src: src}
}

// publish sends a fix. Every point in it shares one timestamp, and all of
// them are stored or none, so latitude and longitude always match up.
//
// The points sent are returned so a source can log exactly what it published,
// which is how the simulator provides the detail the hardware sources get by
// logging their raw input. A fix carrying no values sends nothing and returns
// nothing.
func (o *gpsOutput) publish(fix gpsFix) data.Points {
	now := time.Now()
	pts := fix.points(now)
	if len(pts) <= 0 {
		return nil
	}

	if fix.Latitude != nil && fix.Longitude != nil {
		o.gc.pos.set(*fix.Latitude, *fix.Longitude, fix.Heading)
	}

	if o.recorder.store(fix, now, *o.src.record.Load()) {
		o.held = nil
		o.gc.send(data.PointValueRecordAll, pts)
		o.storeCounts()
	} else {
		o.held = pts
		o.gc.send(data.PointValueRecordNone, pts)
	}

	return pts
}

// finish stores the last fix, for a source that stops or loses its receiver.
// The next fix is then a first one again.
func (o *gpsOutput) finish() {
	if o.held != nil {
		// The store takes a point only when it is newer than the current
		// value, which is this fix.
		for i := range o.held {
			o.held[i].Time = o.held[i].Time.Add(time.Microsecond)
		}
		o.gc.send(data.PointValueRecordAll, o.held)
		o.held = nil
	}
	o.storeCounts()
	o.recorder = gpsRecorder{}
}

func (o *gpsOutput) countRx() {
	o.rx++
	o.countsChanged = true
	o.gc.send(data.PointValueRecordNone,
		data.Points{data.NewPointFloat(data.PointTypeRx, "", float64(o.rx))})
}

func (o *gpsOutput) countError() {
	o.errorCount++
	o.countsChanged = true
	o.gc.send(data.PointValueRecordNone,
		data.Points{data.NewPointFloat(data.PointTypeErrorCount, "", float64(o.errorCount))})
}

// storeCounts stores the counts if they changed since they were last stored
func (o *gpsOutput) storeCounts() {
	if !o.countsChanged {
		return
	}
	o.countsChanged = false
	o.gc.send(data.PointValueRecordAll, data.Points{
		data.NewPointFloat(data.PointTypeRx, "", float64(o.rx)),
		data.NewPointFloat(data.PointTypeErrorCount, "", float64(o.errorCount)),
	})
}

// handleReset zeroes the counter named by a reset request from the Run loop
func (o *gpsOutput) handleReset(typ string) {
	switch typ {
	case data.PointTypeRx:
		o.rx = 0
	case data.PointTypeErrorCount:
		o.errorCount = 0
	default:
		return
	}
	o.countsChanged = true
	o.storeCounts()
}

// setConnected publishes the connected point when the state changes
func (o *gpsOutput) setConnected(connected bool) {
	if !connected {
		o.finish()
	}
	if o.connectedKnown && o.connected == connected {
		return
	}
	o.connectedKnown = true
	o.connected = connected
	o.gc.sendStatus(data.PointTypeConnected, data.BoolToFloat(connected))
}
