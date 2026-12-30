package script

import (
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	sktime "go.starlark.net/lib/time"
	"go.starlark.net/starlark"
)

// Sample is one value of a set
type Sample struct {
	// Value is a float64 or a string
	Value any
	// Time is when the value was measured. It is zero in a set that a script
	// made itself.
	Time time.Time
	// Deleted marks a key that was deleted at its source. A script does not
	// see it, and a copy of the set passes it on.
	Deleted bool
}

// Set is the values of every key of a point type, with the time of each. A
// script reads it like a dict and cannot change it.
type Set struct {
	samples map[string]Sample
	// keys are those that are not deleted, sorted
	keys []string
}

var (
	_ starlark.IterableMapping = (*Set)(nil)
	_ starlark.Sequence        = (*Set)(nil)
	_ starlark.HasAttrs        = (*Set)(nil)
	_ starlark.HasSetField     = (*outputs)(nil)
)

// NewSet returns a set of samples, by key
func NewSet(samples map[string]Sample) *Set {
	s := &Set{samples: samples}
	for k, v := range samples {
		if !v.Deleted {
			s.keys = append(s.keys, k)
		}
	}
	sort.Strings(s.keys)
	return s
}

// Samples returns the values of a set, by key. It must not be changed.
func (s *Set) Samples() map[string]Sample { return s.samples }

func (s *Set) value(k string) starlark.Value {
	// NewSet's callers only store what toStarlark takes
	v, err := toStarlark(s.samples[k].Value)
	if err != nil {
		return starlark.None
	}
	return v
}

// newest returns the latest time in the set
func (s *Set) newest() (t time.Time) {
	for _, k := range s.keys {
		if at := s.samples[k].Time; at.After(t) {
			t = at
		}
	}
	return t
}

// String returns the set as Starlark writes a dict
func (s *Set) String() string {
	parts := make([]string, len(s.keys))
	for i, k := range s.keys {
		parts[i] = fmt.Sprintf("%q: %v", k, s.value(k))
	}
	return "{" + strings.Join(parts, ", ") + "}"
}

// Type is the name of the type in a script
func (s *Set) Type() string { return "input_set" }

// Freeze does nothing, since a set cannot be changed
func (s *Set) Freeze() {}

// Truth is false for an empty set
func (s *Set) Truth() starlark.Bool { return len(s.keys) > 0 }

// Hash is not supported, as for a dict
func (s *Set) Hash() (uint32, error) { return 0, errors.New("unhashable type: input_set") }

// Len returns the number of keys
func (s *Set) Len() int { return len(s.keys) }

// Get returns the value of a key
func (s *Set) Get(k starlark.Value) (starlark.Value, bool, error) {
	key, ok := starlark.AsString(k)
	if !ok {
		return nil, false, fmt.Errorf("a key is text, not %v", k.Type())
	}
	if v, ok := s.samples[key]; !ok || v.Deleted {
		return nil, false, nil
	}
	return s.value(key), true, nil
}

// Items returns the keys and values, in order of key
func (s *Set) Items() []starlark.Tuple {
	ret := make([]starlark.Tuple, len(s.keys))
	for i, k := range s.keys {
		ret[i] = starlark.Tuple{starlark.String(k), s.value(k)}
	}
	return ret
}

func (s *Set) keyList() *starlark.List {
	ret := make([]starlark.Value, len(s.keys))
	for i, k := range s.keys {
		ret[i] = starlark.String(k)
	}
	return starlark.NewList(ret)
}

// Iterate goes over the keys, in order
func (s *Set) Iterate() starlark.Iterator { return s.keyList().Iterate() }

// AttrNames lists the methods of a set
func (s *Set) AttrNames() []string { return []string{"get", "items", "keys", "values"} }

// Attr returns a method of a set. They are the ones of a dict that do not
// change it.
func (s *Set) Attr(name string) (starlark.Value, error) {
	list := func(get func() *starlark.List) *starlark.Builtin {
		return starlark.NewBuiltin(name, func(_ *starlark.Thread, _ *starlark.Builtin,
			args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
			if err := starlark.UnpackPositionalArgs(name, args, kwargs, 0); err != nil {
				return nil, err
			}
			return get(), nil
		})
	}

	switch name {
	case "keys":
		return list(s.keyList), nil
	case "values":
		return list(func() *starlark.List {
			ret := make([]starlark.Value, len(s.keys))
			for i, k := range s.keys {
				ret[i] = s.value(k)
			}
			return starlark.NewList(ret)
		}), nil
	case "items":
		return list(func() *starlark.List {
			var ret []starlark.Value
			for _, t := range s.Items() {
				ret = append(ret, t)
			}
			return starlark.NewList(ret)
		}), nil
	case "get":
		return starlark.NewBuiltin(name, func(_ *starlark.Thread, _ *starlark.Builtin,
			args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
			var key, def starlark.Value = nil, starlark.None
			if err := starlark.UnpackPositionalArgs(name, args, kwargs, 1, &key, &def); err != nil {
				return nil, err
			}
			v, ok, err := s.Get(key)
			if err != nil || ok {
				return v, err
			}
			return def, nil
		}), nil
	}
	return nil, nil
}

// toStarlark returns a Go value as the script sees it
func toStarlark(v any) (starlark.Value, error) {
	switch v := v.(type) {
	case nil:
		return starlark.None, nil
	case float64:
		return starlark.Float(v), nil
	case string:
		return starlark.String(v), nil
	case time.Time:
		return sktime.Time(v.UTC()), nil
	case *Set:
		return v, nil
	}
	return nil, fmt.Errorf("a script cannot use a %T", v)
}

// fromStarlark returns a number, text, or on/off value of a script
func fromStarlark(v starlark.Value) (any, error) {
	switch v := v.(type) {
	case starlark.Bool:
		if v {
			return 1.0, nil
		}
		return 0.0, nil
	case starlark.String:
		return string(v), nil
	case starlark.Int, starlark.Float:
		f, ok := starlark.AsFloat(v)
		if !ok || math.IsNaN(f) || math.IsInf(f, 0) {
			return nil, errors.New("the result is not a finite number")
		}
		return f, nil
	}
	return nil, fmt.Errorf("cannot be set to a %v", v.Type())
}

// outputs is what a script knows as out
type outputs struct {
	decl map[string]Output
	// current is what reading an output gives, and set holds the ones this
	// run assigned
	current map[string]starlark.Value
	set     map[string]any
}

func (o *outputs) String() string        { return "out" }
func (o *outputs) Type() string          { return "outputs" }
func (o *outputs) Freeze()               {}
func (o *outputs) Truth() starlark.Bool  { return true }
func (o *outputs) Hash() (uint32, error) { return 0, errors.New("unhashable type: outputs") }

func (o *outputs) AttrNames() []string {
	var ret []string
	for n := range o.decl {
		ret = append(ret, n)
	}
	sort.Strings(ret)
	return ret
}

func (o *outputs) Attr(name string) (starlark.Value, error) {
	if _, ok := o.decl[name]; !ok {
		return nil, fmt.Errorf("there is no output named %v", name)
	}
	return o.current[name], nil
}

func (o *outputs) SetField(name string, v starlark.Value) error {
	d, ok := o.decl[name]
	if !ok {
		return fmt.Errorf("there is no output named %v", name)
	}

	t, isTime := v.(sktime.Time)
	switch {
	case isTime && !d.Time:
		return fmt.Errorf("output %v is not set up to hold a time", name)
	case !isTime && d.Time:
		return fmt.Errorf("output %v holds a time and cannot be set to a %v", name, v.Type())
	}

	var val any
	var err error
	switch v := v.(type) {
	case sktime.Time:
		val = time.Time(t)
	case *Set:
		val = v
	case *starlark.Dict:
		// kept as a set, so what the script reads back cannot change
		// after it was assigned
		val, err = setFromDict(v)
	default:
		val, err = fromStarlark(v)
	}
	if err != nil {
		return fmt.Errorf("output %v: %w", name, err)
	}

	o.set[name] = val
	o.current[name] = v
	if s, ok := val.(*Set); ok {
		o.current[name] = s
	}
	return nil
}

// setFromDict makes a set of a dict that a script built. Its values have no
// time of their own.
func setFromDict(d *starlark.Dict) (*Set, error) {
	samples := map[string]Sample{}
	for _, item := range d.Items() {
		k, ok := starlark.AsString(item[0])
		if !ok {
			return nil, fmt.Errorf("a key is text, not %v", item[0].Type())
		}
		v, err := fromStarlark(item[1])
		if err != nil {
			return nil, fmt.Errorf("key %v: %w", k, err)
		}
		samples[k] = Sample{Value: v}
	}
	return NewSet(samples), nil
}
