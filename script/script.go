// Package script runs the Starlark script of a function node. A script reads
// named inputs and assigns named outputs, and has no access to anything else:
// no files, no network, and no other clock than the one it is given. The
// package knows nothing about nodes; see docs/user/function.md for what a
// script can do.
package script

import (
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"sync/atomic"
	"time"
	_ "time/tzdata" // in_location works on an image without time zone data

	"go.starlark.net/lib/math"
	sktime "go.starlark.net/lib/time"
	"go.starlark.net/resolve"
	"go.starlark.net/starlark"
	"go.starlark.net/syntax"
)

const (
	// MaxLen is the longest script in bytes
	MaxLen = 32 * 1024

	// maxSteps bounds how many operations one run may take, and maxTime
	// how long
	maxSteps = 1_000_000
	maxTime  = 3 * time.Second

	// cancelGrace is how long a cancelled run gets to report where it was
	cancelGrace = 100 * time.Millisecond

	fileName = "script"
)

var fileOptions = &syntax.FileOptions{
	Set:             true,
	TopLevelControl: true,
	GlobalReassign:  true,
}

// Output is an output a script can assign
type Output struct {
	Name string
}

// Input is the value of an input for one run
type Input struct {
	// Value is a float64, a string, a time.Time, or a *Set; nil is None
	Value any
	// Time is when a single value was measured
	Time time.Time
}

// Run is what one run of a script works from
type Run struct {
	Now time.Time
	// Dt is the number of seconds since the last run
	Dt     float64
	Inputs map[string]Input
	// Outputs are the current values of the outputs: a float64, a string, a
	// time.Time, or a *Set. One without a value reads as None.
	Outputs map[string]any
	// State is what held, rising, falling, and counter remember between
	// runs, by the name each was called with: a float64 or a time.Time. A
	// run that succeeds updates it, and one that fails leaves it as it was.
	State map[string]any
	// Print receives what the script prints
	Print func(string)
}

// Program is a script that is ready to run
type Program struct {
	prog    *starlark.Program
	inputs  map[string]bool
	outputs map[string]Output
	busy    atomic.Bool
}

var reName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// keywords are the words Starlark keeps, including those it only reserves
var keywords = map[string]bool{}

func init() {
	for _, k := range strings.Fields(`and as async await break class continue
		def del elif else except finally for from global if import in is
		lambda load nonlocal not or pass raise return try while with yield`) {
		keywords[k] = true
	}
}

// CheckName returns an error if an input or output cannot have a name
func CheckName(name string) error {
	switch {
	case name == "":
		return errors.New("name is blank")
	case !reName.MatchString(name):
		return fmt.Errorf("name %q must be letters, digits, and underscores, and not start with a digit", name)
	case keywords[name]:
		return fmt.Errorf("%v is a word of the script language, so it cannot be a name", name)
	case isBuiltin(name):
		return fmt.Errorf("%v is built in, so it cannot be a name", name)
	}
	return nil
}

// isAdded reports whether a name is one this package adds to the language
func isAdded(name string) bool {
	switch name {
	case "out", "now", "dt", "math", "time":
		return true
	}
	return functions[name] != nil
}

func isBuiltin(name string) bool { return isAdded(name) || starlark.Universe.Has(name) }

// Compile checks a script and prepares it to run. It finds a syntax error, a
// name that is not defined, an output that is not declared, and a declared
// output that the script never uses.
func Compile(src string, inputs []string, outputs []Output) (*Program, error) {
	if len(src) > MaxLen {
		return nil, fmt.Errorf("script is longer than %v bytes", MaxLen)
	}

	p := &Program{inputs: map[string]bool{}, outputs: map[string]Output{}}
	for _, n := range inputs {
		if err := CheckName(n); err != nil {
			return nil, fmt.Errorf("input: %w", err)
		}
		p.inputs[n] = true
	}
	for _, o := range outputs {
		if err := CheckName(o.Name); err != nil {
			return nil, fmt.Errorf("output: %w", err)
		}
		p.outputs[o.Name] = o
	}

	f, err := fileOptions.Parse(fileName, src, 0)
	if err != nil {
		return nil, scriptError(err)
	}
	if err := p.checkOutputs(f); err != nil {
		return nil, err
	}
	p.prog, err = starlark.FileProgram(f, func(name string) bool {
		return p.inputs[name] || isAdded(name)
	})
	if err != nil {
		return nil, scriptError(err)
	}

	// a plain name in a script hides an input of the same name, everywhere
	// in the script, which is never what was meant
	for _, b := range f.Module.(*resolve.Module).Globals {
		name, line := b.First.Name, b.First.NamePos.Line
		switch {
		case p.inputs[name]:
			return nil, fmt.Errorf("line %v: %v is an input and cannot be changed", line, name)
		case isBuiltin(name):
			return nil, fmt.Errorf("line %v: %v is built in and cannot be changed", line, name)
		}
	}

	return p, nil
}

// checkOutputs compares the outputs a script names with the declared ones
func (p *Program) checkOutputs(f *syntax.File) error {
	var err error
	used := map[string]bool{}
	// out can also be handed to a function, and then this cannot tell which
	// outputs are used
	uses, dots := 0, 0

	syntax.Walk(f, func(n syntax.Node) bool {
		switch n := n.(type) {
		case *syntax.LoadStmt:
			if err == nil {
				err = fmt.Errorf("line %v: load is not available", n.Load.Line)
			}
		case *syntax.Ident:
			if n.Name == "out" {
				uses++
			}
		case *syntax.DotExpr:
			x, ok := n.X.(*syntax.Ident)
			if !ok || x.Name != "out" {
				break
			}
			dots++
			used[n.Name.Name] = true
			if _, ok := p.outputs[n.Name.Name]; !ok && err == nil {
				err = fmt.Errorf("line %v: there is no output named %v", n.Name.NamePos.Line, n.Name.Name)
			}
		}
		return true
	})
	if err != nil || uses != dots {
		return err
	}

	var unused []string
	for n := range p.outputs {
		if !used[n] {
			unused = append(unused, n)
		}
	}
	if len(unused) > 0 {
		sort.Strings(unused)
		return fmt.Errorf("the script does not set %v", strings.Join(unused, ", "))
	}
	return nil
}

// Run runs the script and returns the outputs it assigned: each a float64, a
// string, a time.Time, or a *Set. After an
// error nothing is returned.
//
// The script runs in its own goroutine, and Run returns after maxTime at the
// latest. A script can only be cancelled between two operations, so one long
// operation continues in the background; the program does not run again until
// it is done.
func (p *Program) Run(r Run) (map[string]any, error) {
	if !p.busy.CompareAndSwap(false, true) {
		return nil, errors.New("the last run has not finished")
	}

	thread := &starlark.Thread{
		Name: fileName,
		Print: func(_ *starlark.Thread, msg string) {
			if r.Print != nil {
				r.Print(msg)
			}
		},
	}
	thread.SetMaxExecutionSteps(maxSteps)
	sktime.SetNow(thread, func() (time.Time, error) { return r.Now.UTC(), nil })

	type result struct {
		out   map[string]any
		state map[string]any
		err   error
	}
	done := make(chan result, 1)

	go func() {
		var res result
		defer func() {
			if e := recover(); e != nil {
				res = result{err: fmt.Errorf("internal error: %v", e)}
			}
			p.busy.Store(false)
			done <- res
		}()
		res.out, res.state, res.err = p.exec(thread, r)
	}()

	// the state is copied back here rather than by the script's goroutine,
	// which may still be running after the time limit
	finish := func(res result) (map[string]any, error) {
		if res.err == nil && r.State != nil {
			clear(r.State)
			for k, v := range res.state {
				r.State[k] = v
			}
		}
		return res.out, res.err
	}

	limit := time.NewTimer(maxTime)
	defer limit.Stop()
	select {
	case res := <-done:
		return finish(res)
	case <-limit.C:
	}

	thread.Cancel(fmt.Sprintf("the script ran longer than %v", maxTime))
	limit.Reset(cancelGrace)
	select {
	case res := <-done:
		return finish(res)
	case <-limit.C:
		return nil, fmt.Errorf("the script ran longer than %v", maxTime)
	}
}

func (p *Program) exec(thread *starlark.Thread, r Run) (out, state map[string]any, err error) {
	o := &outputs{decl: p.outputs, current: map[string]starlark.Value{}, set: map[string]any{}}
	for n := range p.outputs {
		v, err := toStarlark(r.Outputs[n])
		if err != nil {
			return nil, nil, fmt.Errorf("output %v: %w", n, err)
		}
		o.current[n] = v
	}

	env := starlark.StringDict{
		"out":  o,
		"now":  sktime.Time(r.Now.UTC()),
		"dt":   starlark.Float(r.Dt),
		"math": math.Module,
		"time": sktime.Module,
	}
	for n, f := range functions {
		env[n] = starlark.NewBuiltin(n, f)
	}
	for n := range p.inputs {
		v, err := toStarlark(r.Inputs[n].Value)
		if err != nil {
			return nil, nil, fmt.Errorf("input %v: %w", n, err)
		}
		env[n] = v
	}
	i := &runInfo{prog: p, run: r, state: map[string]any{}, used: map[string]bool{}}
	for k, v := range r.State {
		i.state[k] = v
	}
	thread.SetLocal(runKey, i)

	if _, err := p.prog.Init(thread, env); err != nil {
		return nil, nil, scriptError(err)
	}
	return o.set, i.state, nil
}

// scriptError words an error of the interpreter with the line it is about
func scriptError(err error) error {
	var syn syntax.Error
	var res resolve.ErrorList
	var eval *starlark.EvalError

	switch {
	case errors.As(err, &syn):
		return fmt.Errorf("line %v: %v", syn.Pos.Line, syn.Msg)
	case errors.As(err, &res):
		return fmt.Errorf("line %v: %v", res[0].Pos.Line, res[0].Msg)
	case errors.As(err, &eval):
		msg := strings.TrimPrefix(eval.Msg, "Starlark computation cancelled: ")
		if msg == "too many steps" {
			msg = "the script takes too many steps"
		}
		// the innermost frame that is in the script, rather than in a
		// built-in function
		for i := 0; i < len(eval.CallStack); i++ {
			if pos := eval.CallStack.At(i).Pos; pos.Filename() == fileName {
				return fmt.Errorf("line %v: %v", pos.Line, msg)
			}
		}
		return errors.New(msg)
	}
	return err
}
