package client

import (
	"strings"
	"testing"

	"github.com/simpleiot/simpleiot/data"
)

func TestFunctionValidate(t *testing.T) {
	type m = map[string]string
	base := func() Function {
		return Function{ID: "f", Script: "out.r = a", InputNode: m{"a": "x"}, OutputNode: m{"r": "self"}}
	}
	if _, err := base().validate(); err != nil {
		t.Fatal(err)
	}

	for want, edit := range map[string]func(*Function){
		"no script":                  func(f *Function) { f.Script = " " },
		"no outputs":                 func(f *Function) { f.OutputNode = nil },
		"both a node and a value":    func(f *Function) { f.InputValue = map[string]float64{"a": 1} },
		"cannot read its own points": func(f *Function) { f.InputNode["a"] = "f" },
		"input a: node must be set":  func(f *Function) { f.InputNode["a"] = "" },
		"input a: point type":        func(f *Function) { f.InputType = m{"a": "a.b"} },
		"output r: node must be set": func(f *Function) { f.OutputNode["r"] = "" },
		"use self to keep":           func(f *Function) { f.OutputNode["r"] = "f" },
		"no output named z":          func(f *Function) { f.Script = "out.z = a" },
		"not an input":               func(f *Function) { f.InputType = m{"b": "temp"} },
		"not an output":              func(f *Function) { f.Units = m{"b": "C"} },
		"sent to the same point": func(f *Function) {
			f.Script = "out.r = a\nout.s = a"
			f.OutputNode = m{"r": "x", "s": "x"}
		},
	} {
		f := base()
		edit(&f)
		if _, err := f.validate(); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("got %v, want %q", err, want)
		}
	}
}

// An output becomes a point type on the function, so it cannot replace one of
// the function's own settings
func TestFunctionOutputNames(t *testing.T) {
	names := []string{data.PointTypePass, data.PointTypeRecordPolicy, data.PointTypeFieldMode,
		data.PointTypeTag, data.PointTypeScript, data.PointTypePeriod, data.PointTypeUnits}
	for typ := range functionConfigTypes {
		names = append(names, typ)
	}
	if len(names) < 25 {
		t.Fatalf("only %v names", len(names))
	}
	names = append(names, data.PointTypeFunctionState, "held", "counter")
	for _, n := range names {
		if checkOutputName(n) == nil {
			t.Errorf("%v was accepted as the name of an output", n)
		}
	}
	for _, n := range []string{"value", "hottest", "starts", "temps"} {
		if err := checkOutputName(n); err != nil {
			t.Error(err)
		}
	}
}

func TestFindFunctionLoop(t *testing.T) {
	type m = map[string]string
	copyFn := func(id, from, fromKey, to, toKey string) Function {
		return Function{ID: id, InputNode: m{"i": from}, InputKey: m{"i": fromKey},
			OutputNode: m{"o": to}, OutputKey: m{"o": toKey}}
	}
	for name, tt := range map[string]struct {
		fns  []Function
		want int
	}{
		"chain":               {[]Function{copyFn("1", "a", "", "b", ""), copyFn("2", "b", "", "c", ""), copyFn("3", "c", "", "d", "")}, 0},
		"opposite directions": {[]Function{copyFn("1", "a", "", "b", ""), copyFn("2", "b", "", "a", "")}, 2},
		"itself":              {[]Function{copyFn("1", "a", "", "a", "")}, 1},
		"other key of a node": {[]Function{copyFn("1", "a", "x", "a", "y")}, 0},
		"set and one key":     {[]Function{copyFn("1", "a", "*", "b", ""), copyFn("2", "b", "cpu", "a", "gpu")}, 2},
		"three":               {[]Function{copyFn("1", "a", "", "b", ""), copyFn("2", "b", "", "c", ""), copyFn("3", "c", "", "a", "")}, 3},
		"entered value": {[]Function{
			{ID: "1", InputValue: map[string]float64{"i": 1}, OutputNode: m{"o": "b"}},
			{ID: "2", InputNode: m{"i": "b"}, OutputNode: m{"o": "1"},
				OutputType: m{"o": data.PointTypeInputValue}, OutputKey: m{"o": "i"}}}, 2},
		"other entered value": {[]Function{
			{ID: "1", InputValue: map[string]float64{"i": 1}, OutputNode: m{"o": "b"}},
			{ID: "2", InputNode: m{"i": "b"}, OutputNode: m{"o": "1"},
				OutputType: m{"o": data.PointTypeInputValue}, OutputKey: m{"o": "j"}}}, 0},
	} {
		if got := findFunctionLoop(tt.fns[0], tt.fns); len(got) != tt.want {
			t.Errorf("%v: got a loop of %v, want %v", name, len(got), tt.want)
		}
	}

	// a disabled function does not close a loop
	fns := []Function{copyFn("1", "a", "", "b", ""), copyFn("2", "b", "", "a", "")}
	fns[1].Disabled = true
	if got := findFunctionLoop(fns[0], fns); got != nil {
		t.Errorf("a loop through a disabled function: %v", got)
	}
}
