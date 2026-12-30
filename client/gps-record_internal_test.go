package client

import (
	"math"
	"math/rand"
	"testing"
	"time"

	"github.com/simpleiot/simpleiot/data"
)

// gpsStored runs fixes one second apart and returns the seconds stored
func gpsStored(config GPS, n int, fix func(i int) gpsFix) []int {
	var r gpsRecorder
	var ret []int
	start := time.Now()
	for i := range n {
		if r.store(fix(i), start.Add(time.Duration(i)*time.Second), config.recordConfig()) {
			ret = append(ret, i)
		}
	}
	return ret
}

func gpsAt(lat, lon, speed, heading float64) gpsFix {
	return gpsFix{Latitude: &lat, Longitude: &lon, Speed: &speed, Heading: &heading,
		FixType: gpsPtr(3), FixQuality: gpsPtr(1)}
}

func TestGPSDistance(t *testing.T) {
	for _, d := range []float64{1, 50, 5000} {
		lat, lon := gpsDestination(40, 179.9999, 77, d)
		if got := gpsDistance(40, 179.9999, lat, lon); math.Abs(got-d) > 0.01 {
			t.Errorf("distance %v, want %v", got, d)
		}
	}
	if got := gpsTurn(350, 10); got != 20 {
		t.Errorf("turn %v, want 20", got)
	}
}

// A parked receiver drifts, and reports headings that mean nothing
func TestGPSRecordParked(t *testing.T) {
	r := rand.New(rand.NewSource(1))
	got := gpsStored(GPS{}, 3600, func(int) gpsFix {
		lat, lon := gpsDestination(40, -75, r.Float64()*360, r.Float64()*15)
		return gpsAt(lat, lon, r.Float64()*0.9, r.Float64()*360)
	})
	if len(got) != 60 {
		t.Errorf("stored %v fixes in an hour, want one a minute", len(got))
	}
}

func TestGPSRecordStraight(t *testing.T) {
	track := func(i int) gpsFix {
		lat, lon := gpsDestination(40, -75, 90, 10.01*float64(i))
		return gpsAt(lat, lon, 10, 90)
	}
	if got := gpsStored(GPS{}, 101, track); len(got) != 21 || got[1] != 5 {
		t.Errorf("stored %v, want one each 5 s", got)
	}
	if got := gpsStored(GPS{RecordDistance: 200}, 101, track); len(got) != 6 {
		t.Errorf("stored %v, want one each 20 s", got)
	}
	if got := gpsStored(GPS{RecordDistance: 1e6, RecordInterval: 10}, 101, track); len(got) != 11 {
		t.Errorf("stored %v, want one each 10 s", got)
	}
	if got := gpsStored(GPS{RecordAll: true}, 101, track); len(got) != 101 {
		t.Errorf("stored %v fixes, want all", len(got))
	}
}

func TestGPSRecordTurn(t *testing.T) {
	// turns through north at 5 degrees a second
	got := gpsStored(GPS{RecordDistance: 1e6}, 13, func(i int) gpsFix {
		return gpsAt(40, -75, 5, gpsNormalizeHeading(330+5*float64(i)))
	})
	if len(got) != 5 || got[1] != 3 {
		t.Errorf("stored %v, want one each 15 degrees", got)
	}
}

func TestGPSRecordLostFix(t *testing.T) {
	got := gpsStored(GPS{}, 30, func(i int) gpsFix {
		if i >= 10 && i < 20 {
			return gpsFix{FixQuality: gpsPtr(data.PointValueFixQualityNone)}
		}
		return gpsAt(40, -75, 0, 0)
	})
	if len(got) != 3 || got[1] != 10 || got[2] != 20 {
		t.Errorf("stored %v, want the loss and the return of the fix", got)
	}
}
