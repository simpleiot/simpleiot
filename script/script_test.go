package script

import (
	"strings"
	"testing"
	"time"
)

var t0 = time.Date(2026, 12, 30, 8, 0, 0, 123456789, time.UTC)

// harness runs a script several times and keeps its outputs in between, as a
// function node does
type harness struct {
	t       *testing.T
	prog    *Program
	outputs map[string]any
	state   map[string]any
}

func newHarness(t *testing.T, src string, inputs string, outputs ...Output) *harness {
	t.Helper()
	p, err := Compile(src, strings.Fields(inputs), outputs)
	if err != nil {
		t.Fatal("compile:", err)
	}
	return &harness{t, p, map[string]any{}, map[string]any{}}
}

func outs(names string) (ret []Output) {
	for _, n := range strings.Fields(names) {
		ret = append(ret, Output{Name: n})
	}
	return ret
}

func (h *harness) run(at time.Duration, dt float64, in map[string]Input) {
	h.t.Helper()
	res, err := h.prog.Run(Run{Now: t0.Add(at), Dt: dt, Inputs: in, Outputs: h.outputs, State: h.state})
	if err != nil {
		h.t.Fatal("run:", err)
	}
	for k, v := range res {
		h.outputs[k] = v
	}
}

func (h *harness) want(name string, want any) {
	h.t.Helper()
	got := h.outputs[name]
	if f, ok := got.(float64); ok {
		if w, ok := want.(float64); ok && f-w < 1e-6 && w-f < 1e-6 {
			return
		}
	}
	if got != want {
		h.t.Errorf("%v: got %v, want %v", name, got, want)
	}
}

func nums(kv ...any) map[string]Input {
	ret := map[string]Input{}
	for i := 0; i < len(kv); i += 2 {
		v := kv[i+1]
		if n, ok := v.(int); ok {
			v = float64(n)
		}
		ret[kv[i].(string)] = Input{Value: v, Time: t0}
	}
	return ret
}

// cooling is the complete example of docs/user/function.md
const cooling = `
def recent(name, values, max_age):
    """The values of a set that are no older than max_age."""
    return [v for k, v in values.items()
            if since(time_of(name, k)) <= max_age]

fresh = recent("temps", temps, 30 * time.second)

if fresh:
    hottest     = max(fresh)
    too_hot     = hottest - target > 5
    out.hottest = hottest
    out.fan     = clamp(20 + (hottest - target)*4, 20, 100)
else:
    too_hot = False
    out.fan = 100     # nothing to go by, so cool as much as possible

out.temps = temps

running = out.fan > 20
if running:
    out.runtime += dt / 3600     # hours
out.starts += rising("fan_on", running)

# an alarm after 5 minutes without data, or too far above the target
out.alarm = held("over", not fresh or too_hot, 5 * time.minute)
`

var coolingOutputs = outs("hottest fan temps runtime starts alarm")

// temps returns inputs with three temperatures, each with an age in seconds
func temps(at time.Duration, target float64, cpu, gpu, soc float64, ages [3]int) map[string]Input {
	s := map[string]Sample{}
	for i, v := range []float64{cpu, gpu, soc} {
		s[[]string{"cpu", "gpu", "soc0"}[i]] = Sample{
			Value: v, Time: t0.Add(at - time.Duration(ages[i])*time.Second)}
	}
	return map[string]Input{
		"temps":  {Value: NewSet(s)},
		"target": {Value: target, Time: t0},
	}
}

func TestCoolingExample(t *testing.T) {
	for _, tt := range []struct {
		cpu, gpu, soc, target float64
		ages                  [3]int
		hottest, fan, runtime float64
		starts                float64
	}{
		{72, 78, 69, 70, [3]int{}, 78, 52, 12.501389, 1},
		{72, 78, 69, 65, [3]int{}, 78, 72, 12.501389, 1},
		{60, 61, 58, 70, [3]int{}, 61, 20, 12.5, 0},
		{72, 78, 69, 70, [3]int{0, 40, 0}, 72, 28, 12.501389, 1},
	} {
		h := newHarness(t, cooling, "temps target", coolingOutputs...)
		h.outputs["runtime"] = 12.5
		h.outputs["starts"] = 0.0
		h.run(0, 5, temps(0, tt.target, tt.cpu, tt.gpu, tt.soc, tt.ages))
		h.want("hottest", tt.hottest)
		h.want("fan", tt.fan)
		h.want("runtime", tt.runtime)
		h.want("starts", tt.starts)
		if got := h.outputs["temps"].(*Set).Samples()["gpu"].Value; got != tt.gpu {
			t.Errorf("copied gpu: got %v, want %v", got, tt.gpu)
		}
	}

	h := newHarness(t, cooling, "temps target", coolingOutputs...)
	h.outputs["runtime"] = 0.0
	h.outputs["starts"] = 0.0
	for _, tt := range []struct {
		at, age    int
		fan, alarm float64
	}{
		{0, 0, 28, 0},
		{30, 30, 28, 0},
		{35, 35, 100, 0},
		{330, 330, 100, 0},
		{335, 335, 100, 1},
		{340, 0, 28, 0},
	} {
		at := time.Duration(tt.at) * time.Second
		h.run(at, 5, temps(at, 70, 70, 72, 69, [3]int{tt.age, tt.age, tt.age}))
		h.want("hottest", 72.0)
		h.want("fan", tt.fan)
		h.want("alarm", tt.alarm)
		h.want("starts", 1.0)
	}
	if got := h.state["over"]; got != 0.0 {
		t.Errorf("the alarm's memory after it cleared: got %v", got)
	}
}

// held, rising, and falling remember the last run by the name each is called
// with, and an edge counts into an output
func TestMemoryFunctions(t *testing.T) {
	h := newHarness(t, `
out.up    = rising("up", x)
out.down  = falling("down", x)
out.long  = held("long", x, 10 * time.second)
if clear:
    out.count = 0
else:
    out.count += rising("count", x)
`, "x clear", outs("up down long count")...)
	h.outputs["count"] = 0.0

	for i, tt := range []struct {
		at, x, clear          int
		up, down, held, count float64
	}{
		{0, 0, 0, 0, 0, 0, 0},
		{1, 1, 0, 1, 0, 0, 1},
		{5, 1, 0, 0, 0, 0, 1},
		{10, 1, 0, 0, 0, 0, 1},
		{11, 1, 0, 0, 0, 1, 1},
		{12, 0, 0, 0, 1, 0, 1},
		{13, 1, 0, 1, 0, 0, 2},
		{22, 1, 0, 0, 0, 0, 2},
		{23, 1, 1, 0, 0, 1, 0},
		{24, 0, 0, 0, 1, 0, 0},
		{25, 1, 0, 1, 0, 0, 1},
	} {
		h.run(time.Duration(tt.at)*time.Second, 1, nums("x", tt.x, "clear", tt.clear))
		for name, want := range map[string]float64{"up": tt.up, "down": tt.down, "long": tt.held, "count": tt.count} {
			if got := h.outputs[name]; got != want {
				t.Errorf("run %v at %v s, %v: got %v, want %v", i, tt.at, name, got, want)
			}
		}
	}
	if got := h.state["long"]; got != t0.Add(25*time.Second) {
		t.Errorf("held remembers %v", got)
	}

	// a restart that kept the state continues, and one that lost it starts again
	h.run(40*time.Second, 1, nums("x", 1, "clear", 0))
	h.want("long", 1.0)
	h.want("up", 0.0)
	h.state = map[string]any{}
	h.run(41*time.Second, 1, nums("x", 1, "clear", 0))
	h.want("long", 0.0)
	h.want("up", 1.0)
	h.want("count", 2.0)
}

func TestMemoryFunctionErrors(t *testing.T) {
	for src, want := range map[string]string{
		`out.a = rising("a", 1) or rising("a", 1)`:  "",
		`out.a = rising("a", 0) or falling("a", 1)`: `line 1: falling: the name "a" is used twice`,
		`out.a = rising("", 1)`:                     "the name is empty",
		`out.a = rising("a.in", 1)`:                 "letters, digits",
		`out.a = held("a", 1, 5)`:                   "held: for parameter 3",
		`out.a = held("a", 1)`:                      "held: got 2 arguments, want 3",
	} {
		p, err := Compile(src, nil, outs("a"))
		if err != nil {
			t.Errorf("%q: %v", src, err)
			continue
		}
		state := map[string]any{"kept": 1.0}
		_, err = p.Run(Run{Now: t0, State: state})
		if want == "" {
			if err != nil {
				t.Errorf("%q: %v", src, err)
			}
			continue
		}
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: got %v, want %q", src, err, want)
		}
		// a run that fails leaves what was remembered as it was
		if len(state) != 1 || state["kept"] != 1.0 {
			t.Errorf("%q: the state became %v", src, state)
		}
	}
}

func TestHelperFunctionExample(t *testing.T) {
	h := newHarness(t, `
def fan_speed(temp, target, gain=4):
    """Fan speed in percent for a temperature."""
    if temp > 95:
        return 100
    return clamp(20 + (temp - target)*gain, 20, 100)

out.cpu_fan = fan_speed(cpu, target)
out.gpu_fan = fan_speed(gpu, target, gain=6)
`, "cpu gpu target", outs("cpu_fan gpu_fan")...)
	h.run(0, 0, nums("cpu", 72, "gpu", 78, "target", 70))
	h.want("cpu_fan", 28.0)
	h.want("gpu_fan", 68.0)
}

func TestFlowExample(t *testing.T) {
	h := newHarness(t, `
t = time_of("count")

if out.last_time != None and t > out.last_time:
    out.flow = (count - out.last_count) / (t - out.last_time).seconds * 60

out.last_count = count
out.last_time  = t
`, "count", outs("flow last_count last_time")...)

	for _, tt := range []struct {
		at, sampled int
		count       float64
		flow        any
	}{
		{0, 0, 100, nil},
		{10, 10, 102, 12.0},
		{13, 10, 102, 12.0}, // a run that another input caused
		{30, 30, 112, 30.0},
	} {
		h.run(time.Duration(tt.at)*time.Second, 3, map[string]Input{"count": {
			Value: tt.count, Time: t0.Add(time.Duration(tt.sampled) * time.Second)}})
		h.want("flow", tt.flow)
	}
	// nothing of a time is lost
	h.want("last_time", t0.Add(30*time.Second))
}

func TestQuietHoursExample(t *testing.T) {
	h := newHarness(t, `
local = now.in_location(zone)
quiet = local.hour >= 22 or local.hour < 7

out.limit = 40 if quiet else 100
`, "zone", outs("limit")...)
	midnight := t0.Truncate(24 * time.Hour)
	for hour, want := range map[int]float64{2: 100, 3: 40, 11: 40, 12: 100} {
		h.run(midnight.Add(time.Duration(hour)*time.Hour).Sub(t0), 0, nums("zone", "America/New_York"))
		h.want("limit", want)
	}
}

func TestValues(t *testing.T) {
	zs := NewSet(map[string]Sample{
		"a":    {Value: 1.0, Time: t0},
		"b":    {Value: 5.0, Time: t0.Add(-time.Minute)},
		"gone": {Time: t0, Deleted: true},
	})
	in := nums("x", 0, "n", 21.5, "s", "on")
	in["zs"] = Input{Value: zs}
	in["none"] = Input{}

	for expr, want := range map[string]any{
		"1 if x else 2":                     2.0,
		"x == 0 and n > 21":                 1.0,
		"s + '!'":                           "on!",
		"5":                                 5.0,
		"none == None":                      1.0,
		"time_of('none') == None":           1.0,
		"clamp(n, 0, 10)":                   10.0,
		"clamp(-1, 0, 10)":                  0.0,
		"sum([1, 2.5, True])":               4.5,
		"sum(1, 2)":                         3.0,
		"sum([])":                           0.0,
		"avg(zs.values())":                  3.0,
		"avg(1, 2)":                         1.5,
		"avg(3)":                            3.0,
		"round(n)":                          22.0,
		"round(-2.5)":                       -3.0,
		"round(2.346, 2)":                   2.35,
		"round(1234, -2)":                   1200.0,
		"[5, 6, 7][round(0.9)]":             6.0,
		"max(zs.values())":                  5.0,
		"len(zs)":                           2.0,
		"zs['b']":                           5.0,
		"zs.get('c', 7)":                    7.0,
		"'gone' in zs":                      0.0,
		"','.join([k for k in zs])":         "a,b",
		"','.join(zs.keys())":               "a,b",
		"str(zs)":                           `{"a": 1.0, "b": 5.0}`,
		"sum(dict(zs).values())":            6.0,
		"len(pick(zs, 'a', 'c'))":           1.0,
		"1 if pick(zs) else 0":              0.0,
		"since(time_of('zs')).seconds":      0.0,
		"since(time_of('zs', 'b')).seconds": 60.0,
		"time_of('zs', 'c') == None":        1.0,
		"time.now() == now":                 1.0,
		"math.sqrt(16)":                     4.0,
	} {
		h := newHarness(t, "out.r = "+expr, "x n s zs none", outs("r")...)
		h.run(0, 0, in)
		if got := h.outputs["r"]; got != want {
			t.Errorf("%v: got %v, want %v", expr, got, want)
		}
	}
}

func TestSetAssigned(t *testing.T) {
	in := map[string]Input{"zs": {Value: NewSet(map[string]Sample{
		"a": {Value: 1.0, Time: t0}, "b": {Value: 2.0, Time: t0}, "gone": {Time: t0, Deleted: true},
	})}}
	h := newHarness(t, `
out.copy = pick(zs, "a", "gone")
d = {k: v * 2 for k, v in zs.items()}
out.made = d
d["c"] = 9
out.read = len(out.made)
`, "zs", outs("copy made read")...)
	h.run(0, 0, in)

	c := h.outputs["copy"].(*Set).Samples()
	if len(c) != 2 || c["a"] != (Sample{Value: 1.0, Time: t0}) || !c["gone"].Deleted {
		t.Errorf("copy: got %v", c)
	}
	m := h.outputs["made"].(*Set).Samples()
	if len(m) != 2 || m["b"] != (Sample{Value: 4.0}) {
		t.Errorf("made: got %v", m)
	}
	h.want("read", 2.0)
}

func TestCompileErrors(t *testing.T) {
	for src, want := range map[string]string{
		"out.a = 1\nout.b = 2":                      "line 2: there is no output named b",
		"x = 1":                                     "does not set a",
		"out.a = 1\nx = y":                          "line 2: undefined: y",
		"def f():\n    return cpuu\nout.a = 1":      "line 2: undefined: cpuu",
		"out.a = (1":                                "line 1",
		"in1 = 3\nout.a = in1":                      "line 1: in1 is an input and cannot be changed",
		"now = 3\nout.a = now":                      "line 1: now is built in",
		"out = 3":                                   "out is built in",
		"load('x', 'y')\nout.a = 1":                 "line 1: load is not available",
		"while True:\n    out.a = 1":                "while",
		"out.a = 1\n" + strings.Repeat("#", MaxLen): "longer than",
		"out.a = " + strings.Repeat("(", 5000):      "nesting",
	} {
		_, err := Compile(src, []string{"in1"}, outs("a"))
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%.40q: got %v, want %q", src, err, want)
		}
	}

	for _, n := range []string{"", "a b", "1a", "a-b", "if", "class", "max", "clamp", "out", "now", "dt", "time", "é"} {
		if CheckName(n) == nil {
			t.Errorf("name %q was accepted", n)
		}
	}
	for _, n := range []string{"a", "_a1", "fanSpeed", "temps"} {
		if err := CheckName(n); err != nil {
			t.Error(err)
		}
	}
}

func TestRunErrors(t *testing.T) {
	for src, want := range map[string]string{
		"out.a = 1\nout.a = none + 1":                   "line 2: unknown binary op: NoneType + int",
		"def f(n):\n    return f(n)\nout.a = f(1)":      "line 2: function f called recursively",
		"for i in range(1 << 40):\n    pass\nout.a = 1": "too many steps",
		"out.a = None":                         "line 1: output a: cannot be set to a NoneType",
		"out.a = [1]":                          "cannot be set to a list",
		"out.a = float('nan')":                 "not a finite number",
		"out.a = 1 << 2000":                    "",
		"out.a = now + 5":                      "unknown binary op: time.time + int",
		"out.a = since(none)":                  "since: got NoneType, want a time",
		"out.a = time_of('nope') == None":      "there is no input named nope",
		"out.a = time_of('none', 'k') == None": "",
		"out.a = sum(zs)":                      "use .values()",
		"out.a = avg([])":                      "no values",
		"out.a = clamp(1, 5, 2)":               "above high",
		"out.a = {1: 2}":                       "a key is text",
		"zs['a'] = 2\nout.a = 1":               "line 1",
		"out.a = getattr(out, 'zz')":           "no output named zz",
		"out.a = 1 / 0":                        "division by zero",
		"out.a = sum(range(1 << 40))":          "too many items",
	} {
		if want == "" {
			continue
		}
		p, err := Compile(src+"\nx = out.t", []string{"none", "zs"},
			outs("a t"))
		if err != nil {
			t.Errorf("%q: %v", src, err)
			continue
		}
		out, err := p.Run(Run{Now: t0, Inputs: map[string]Input{
			"zs": {Value: NewSet(map[string]Sample{"a": {Value: 1.0}})}}})
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: got %v, want %q", src, err, want)
		}
		if out != nil {
			t.Errorf("%q: outputs returned with an error: %v", src, out)
		}
	}
}

// One operation that takes long cannot be cancelled, but the caller is not
// kept waiting for it, and the script does not run twice at once
func TestTimeLimit(t *testing.T) {
	// a square of a number this large takes seconds
	p, err := Compile("x = 3\nfor i in range(26):\n    x = x * x\nout.a = 1", nil, outs("a"))
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	_, err = p.Run(Run{Now: t0})
	if err == nil || !strings.Contains(err.Error(), "longer than") {
		t.Fatalf("got %v, want a time limit after %v", err, time.Since(start))
	}
	if d := time.Since(start); d > maxTime+cancelGrace+time.Second {
		t.Errorf("returned after %v", d)
	}
}

func TestBusy(t *testing.T) {
	p, err := Compile("out.a = 1", nil, outs("a"))
	if err != nil {
		t.Fatal(err)
	}
	p.busy.Store(true)
	if _, err := p.Run(Run{Now: t0}); err == nil || !strings.Contains(err.Error(), "not finished") {
		t.Errorf("got %v", err)
	}
	p.busy.Store(false)
	if _, err := p.Run(Run{Now: t0}); err != nil {
		t.Error(err)
	}
}

func TestPrint(t *testing.T) {
	p, err := Compile("print('fan', 5)\nout.a = 1", nil, outs("a"))
	if err != nil {
		t.Fatal(err)
	}
	got := ""
	if _, err := p.Run(Run{Now: t0, Print: func(s string) { got = s }}); err != nil || got != "fan 5" {
		t.Errorf("got %q, %v", got, err)
	}
}
