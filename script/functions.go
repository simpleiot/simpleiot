package script

import (
	"errors"
	"fmt"
	"math"
	"time"

	sktime "go.starlark.net/lib/time"
	"go.starlark.net/starlark"
)

type function = func(*starlark.Thread, *starlark.Builtin, starlark.Tuple, []starlark.Tuple) (starlark.Value, error)

// functions are the ones added to those Starlark has
var functions map[string]function

// set in init, since time_of leads back to this map
func init() {
	functions = map[string]function{
		"avg":     avg,
		"clamp":   clamp,
		"pick":    pick,
		"round":   round,
		"since":   since,
		"sum":     sum,
		"time_of": timeOf,
	}
}

// runKey is where a thread keeps its runInfo
const runKey = "run"

type runInfo struct {
	prog *Program
	run  Run
}

func info(thread *starlark.Thread) *runInfo { return thread.Local(runKey).(*runInfo) }

// clamp(x, low, high)
func clamp(_ *starlark.Thread, b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var x, low, high number
	if err := starlark.UnpackArgs(b.Name(), args, kwargs, "x", &x, "low", &low, "high", &high); err != nil {
		return nil, err
	}
	if low > high {
		return nil, fmt.Errorf("clamp: low %v is above high %v", low, high)
	}
	return starlark.Float(min(max(x, low), high)), nil
}

// number unpacks an int, a float, or a bool, which an on/off value can be
type number float64

func (n *number) Unpack(v starlark.Value) error {
	f, err := toFloat(v)
	*n = number(f)
	return err
}

func toFloat(v starlark.Value) (float64, error) {
	if b, ok := v.(starlark.Bool); ok {
		if b {
			return 1, nil
		}
		return 0, nil
	}
	f, ok := starlark.AsFloat(v)
	if !ok {
		return 0, fmt.Errorf("got %v, want a number", v.Type())
	}
	return f, nil
}

// total adds the arguments, or the items of the only argument
func total(b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (sum float64, count int, err error) {
	if len(kwargs) > 0 {
		return 0, 0, fmt.Errorf("%v: unexpected keyword arguments", b.Name())
	}

	var items starlark.Iterable = args
	if len(args) == 1 {
		var ok bool
		if items, ok = args[0].(starlark.Iterable); !ok {
			items = args
		}
	}
	// adding the keys is never what was meant
	if s, ok := items.(starlark.IterableMapping); ok {
		return 0, 0, fmt.Errorf("%v: got %v, want numbers; use .values()", b.Name(), s.Type())
	}

	it := items.Iterate()
	defer it.Done()
	var v starlark.Value
	for it.Next(&v) {
		if count++; count > maxSteps {
			return 0, 0, fmt.Errorf("%v: too many items", b.Name())
		}
		f, err := toFloat(v)
		if err != nil {
			return 0, 0, fmt.Errorf("%v: %w", b.Name(), err)
		}
		sum += f
	}
	return sum, count, nil
}

// sum(values), or sum(a, b, ...)
func sum(_ *starlark.Thread, b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	t, _, err := total(b, args, kwargs)
	if err != nil {
		return nil, err
	}
	return starlark.Float(t), nil
}

// avg(values), or avg(a, b, ...)
func avg(_ *starlark.Thread, b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	t, n, err := total(b, args, kwargs)
	if err != nil {
		return nil, err
	}
	if n == 0 {
		return nil, errors.New("avg: there are no values")
	}
	return starlark.Float(t / float64(n)), nil
}

// round(x), or round(x, digits). A half is rounded away from zero.
func round(_ *starlark.Thread, b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var x number
	digits := 0
	if err := starlark.UnpackArgs(b.Name(), args, kwargs, "x", &x, "digits?", &digits); err != nil {
		return nil, err
	}
	if digits < -15 || digits > 15 {
		return nil, errors.New("round: digits must be from -15 to 15")
	}
	if digits == 0 {
		// a whole number, so it can be used as an index
		return starlark.NumberToInt(starlark.Float(math.Round(float64(x))))
	}
	scale := math.Pow(10, float64(digits))
	r := math.Round(float64(x)*scale) / scale
	if math.IsNaN(r) || math.IsInf(r, 0) {
		r = float64(x)
	}
	return starlark.Float(r), nil
}

// pick(set, key, ...) returns a set with only the given keys. The values keep
// their times. A key that is not in the set is left out.
func pick(_ *starlark.Thread, b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	if len(kwargs) > 0 || len(args) < 1 {
		return nil, fmt.Errorf("%v: want a set and the keys to take from it", b.Name())
	}
	s, ok := args[0].(*Set)
	if !ok {
		return nil, fmt.Errorf("%v: got %v, want an input that reads every key", b.Name(), args[0].Type())
	}
	ret := map[string]Sample{}
	for _, a := range args[1:] {
		k, ok := starlark.AsString(a)
		if !ok {
			return nil, fmt.Errorf("%v: a key is text, not %v", b.Name(), a.Type())
		}
		if v, ok := s.samples[k]; ok {
			ret[k] = v
		}
	}
	return NewSet(ret), nil
}

// since(t) returns how long ago a time was
func since(thread *starlark.Thread, b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var v starlark.Value
	if err := starlark.UnpackPositionalArgs(b.Name(), args, kwargs, 1, &v); err != nil {
		return nil, err
	}
	t, ok := v.(sktime.Time)
	if !ok {
		return nil, fmt.Errorf("%v: got %v, want a time", b.Name(), v.Type())
	}
	return sktime.Duration(info(thread).run.Now.Sub(time.Time(t))), nil
}

// time_of(name) returns the time of an input, and time_of(name, key) of one
// key of a set
func timeOf(thread *starlark.Thread, b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var name string
	var key starlark.Value
	if err := starlark.UnpackPositionalArgs(b.Name(), args, kwargs, 1, &name, &key); err != nil {
		return nil, err
	}
	i := info(thread)
	if !i.prog.inputs[name] {
		return nil, fmt.Errorf("%v: there is no input named %v", b.Name(), name)
	}

	in := i.run.Inputs[name]
	t := in.Time
	s, isSet := in.Value.(*Set)
	switch {
	case in.Value == nil:
		return starlark.None, nil
	case !isSet && key != nil:
		return nil, fmt.Errorf("%v: input %v has no keys", b.Name(), name)
	case isSet && key != nil:
		k, ok := starlark.AsString(key)
		if !ok {
			return nil, fmt.Errorf("%v: a key is text, not %v", b.Name(), key.Type())
		}
		v, ok := s.samples[k]
		if !ok || v.Deleted {
			return starlark.None, nil
		}
		t = v.Time
	case isSet:
		if s.Len() == 0 {
			return starlark.None, nil
		}
		t = s.newest()
	}
	return sktime.Time(t.UTC()), nil
}
