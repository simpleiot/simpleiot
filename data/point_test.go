package data

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"math"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"
)

func TestPointsSort(t *testing.T) {
	now := time.Now()
	p1 := Point{Time: now}
	p2 := Point{Time: now.Add(time.Millisecond)}
	p3 := Point{Time: now.Add(time.Millisecond * 2)}

	exp := Points{p1, p2, p3}

	t1 := Points{p1, p2, p3}

	sort.Sort(t1)

	if !reflect.DeepEqual(t1, exp) {
		t.Errorf("t1 failed: t1: %v, exp: %v", t1, exp)
	}

	t2 := Points{p2, p3, p1}
	sort.Sort(t2)

	if !reflect.DeepEqual(t2, exp) {
		t.Errorf("t2 failed, t2: %v, exp: %v", t2, exp)
	}

	t3 := Points{p1, p2, p3}
	sort.Sort(t3)

	if !reflect.DeepEqual(t3, exp) {
		t.Errorf("t3 failed, t3: %v, exp: %v", t3, exp)
	}
}

func TestPointCRC(t *testing.T) {
	now := time.Now()
	p1 := Point{Type: "pointa", Time: now}
	p2 := Point{Type: "pointb", Time: now}

	fmt.Printf("p1 CRC: %0x\n", p1.CRC())
	fmt.Printf("p2 CRC: %0x\n", p2.CRC())

	if p1.CRC() == p2.CRC() {
		t.Error("CRC is weak")
	}
}

func TestDecodeSerialHrPayload(t *testing.T) {
	var buf bytes.Buffer

	b := make([]byte, 16)
	copy(b, []byte("voltage"))
	buf.Write(b)

	b = make([]byte, 16)
	copy(b, []byte("AX"))
	buf.Write(b)

	start := time.Now()
	startNs := start.UnixNano()
	b = make([]byte, 8)
	binary.LittleEndian.PutUint64(b, uint64(startNs))
	buf.Write(b)

	samp := (time.Millisecond * 50).Nanoseconds()
	b = make([]byte, 4)
	binary.LittleEndian.PutUint32(b, uint32(samp))
	buf.Write(b)

	binary.LittleEndian.PutUint32(b, math.Float32bits(10.5))
	buf.Write(b)

	binary.LittleEndian.PutUint32(b, math.Float32bits(1000.23))
	buf.Write(b)

	var pts Points

	err := DecodeSerialHrPayload(buf.Bytes(), func(p Point) {
		pts = append(pts, p)
	})

	if err != nil {
		t.Fatal("Error decoding: ", err)
	}

	e0 := NewPointFloat("voltage", "AX", 10.5)
	e0.Time = start
	e1 := NewPointFloat("voltage", "AX", 1000.23)
	e1.Time = start.Add(time.Millisecond * 50)
	exp := Points{e0, e1}

	if len(exp) != len(pts) {
		t.Fatal("Did not get the exp # points")
	}

	for i, e := range exp {
		p := pts[i]

		if p.Time.Sub(e.Time).Abs() > time.Nanosecond {
			t.Error("Time not equal")
		}
		if p.Type != e.Type {
			t.Error("Type not equal")
		}
		if p.Key != e.Key {
			t.Error("Key not equal")
		}
	}
}

func TestPointIntRoundTrip(t *testing.T) {
	for _, v := range []int64{
		0, 1, -1, 127, -128, 128, -129, 32767, -32768, 32768, -32769,
		2147483647, -2147483648, 2147483648, -2147483649,
		math.MaxInt64, math.MinInt64,
	} {
		var p Point
		p.PutInt(v)
		got, err := p.ValueInt()
		if err != nil {
			t.Fatalf("%v: %v", v, err)
		}
		if got != v {
			t.Errorf("PutInt(%v) read back as %v", v, got)
		}
	}
}

func TestLongFieldRoundTrip(t *testing.T) {
	for _, n := range []int{0, longField - 1, longField, 70000, MaxMessageSize - 100} {
		p := NewPointString("svg", "0", strings.Repeat("a", n))
		p.Time = time.Unix(0, 1)
		p.Origin = strings.Repeat("o", n%7)
		pts := Points{p}
		got, err := DecodePoints(pts.Encode())
		if err != nil {
			t.Fatalf("%d bytes: %v", n, err)
		}
		if len(got) != 1 || got[0].Txt() != p.Txt() || got[0].Origin != p.Origin {
			t.Fatalf("%d bytes: point did not round trip", n)
		}
	}
}

func TestLongFieldPrefix(t *testing.T) {
	// a field under longField keeps the two-byte length, so existing data
	// decodes unchanged; a longer one is marked with 0xffff and a uint32
	short := &bytes.Buffer{}
	encodeBytes(short, make([]byte, longField-1))
	if !bytes.Equal(short.Bytes()[:2], []byte{0xfe, 0xff}) || short.Len() != 2+longField-1 {
		t.Fatalf("short prefix % x", short.Bytes()[:2])
	}
	long := &bytes.Buffer{}
	encodeBytes(long, make([]byte, 70000))
	want := []byte{0xff, 0xff, 0x70, 0x11, 0x01, 0x00}
	if !bytes.Equal(long.Bytes()[:6], want) || long.Len() != 6+70000 {
		t.Fatalf("long prefix % x, want % x", long.Bytes()[:6], want)
	}
}

func TestLongFieldOverLimit(t *testing.T) {
	b := []byte{0xff, 0xff, 0, 0, 0, 0}
	binary.LittleEndian.PutUint32(b[2:], MaxMessageSize+1)
	if _, _, err := decodeBytes(b, 0); err == nil {
		t.Fatal("decoded a field longer than the message limit")
	}
}

func TestPointTimeRoundTrip(t *testing.T) {
	want := time.Date(2026, 12, 30, 8, 0, 35, 123456789, time.FixedZone("", -5*3600))
	p := NewPointTime("since", "0", want)

	if p.Numeric() || p.Val() != 0 {
		t.Errorf("a time reads as the number %v", p.Val())
	}
	if got := p.Txt(); got != "2026-12-30T13:00:35.123456789Z" {
		t.Errorf("Txt: got %v", got)
	}

	// through the binary encoding, and through JSON in both of its forms
	var buf bytes.Buffer
	p.Encode(&buf)
	bin, _, err := DecodePoint(buf.Bytes(), 0)
	if err != nil {
		t.Fatal(err)
	}
	j, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	var full, text Point
	if err := json.Unmarshal(j, &full); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(`{"type":"since","dataType":5,"text":"2026-12-30T13:00:35.123456789Z"}`), &text); err != nil {
		t.Fatal(err)
	}
	for name, got := range map[string]Point{"binary": bin, "JSON": full, "JSON text": text} {
		v, err := got.ValueTime()
		if err != nil || !v.Equal(want) {
			t.Errorf("%v: got %v, %v", name, v, err)
		}
	}

	if _, err := (&Point{DataType: PointDataTypeInt, Data: p.Data}).ValueTime(); err == nil {
		t.Error("an int read as a time")
	}
}
