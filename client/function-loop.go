package client

import (
	"fmt"
	"strings"

	"github.com/simpleiot/simpleiot/data"
)

// Functions may read each other's results, so they can form a loop. Inputs and
// outputs are declared, so a loop is found from the configuration, before
// anything runs.

// functionLoopTypes are the point types of a function that decide whether it
// is part of a loop
var functionLoopTypes = []string{
	data.PointTypeInputNode, data.PointTypeInputType, data.PointTypeInputKey,
	data.PointTypeOutputNode, data.PointTypeOutputType, data.PointTypeOutputKey,
	data.PointTypeDisabled,
}

// functionPoint is a point that a function reads or writes. A blank key is one
// that is not known ahead, and matches every key.
type functionPoint struct{ node, typ, key string }

func (p functionPoint) overlaps(o functionPoint) bool {
	return p.node == o.node && p.typ == o.typ && (p.key == o.key || p.key == "" || o.key == "")
}

func (f Function) reads() (ret []functionPoint) {
	for n := range f.InputNode {
		key := mapText(f.InputKey, n, "0")
		if key == data.PointValueAllKeys {
			key = ""
		}
		ret = append(ret, functionPoint{mapText(f.InputNode, n, ""),
			mapText(f.InputType, n, data.PointTypeValue), key})
	}
	for n := range f.InputValue {
		ret = append(ret, functionPoint{f.ID, data.PointTypeInputValue, n})
	}
	return ret
}

func (f Function) writes() (ret []functionPoint) {
	for n := range f.OutputNode {
		ret = append(ret, functionPoint{f.ID, n, ""})
		if node := f.sendsTo(n); node != "" {
			// without a key, the output may be a set
			ret = append(ret, functionPoint{node,
				mapText(f.OutputType, n, data.PointTypeValue), mapText(f.OutputKey, n, "")})
		}
	}
	return ret
}

// leadsTo reports whether g reads something f writes
func (f Function) leadsTo(g Function) bool {
	reads := g.reads()
	for _, w := range f.writes() {
		for _, r := range reads {
			if w.overlaps(r) {
				return true
			}
		}
	}
	return false
}

// findFunctionLoop returns the functions of the shortest loop that f is part
// of, starting with f, or nil
func findFunctionLoop(f Function, all []Function) []Function {
	type step struct {
		fn   Function
		from *step
	}
	visited := map[string]bool{}
	queue := []*step{{fn: f}}

	for len(queue) > 0 {
		s := queue[0]
		queue = queue[1:]
		if s.fn.leadsTo(f) {
			var path []Function
			for ; s != nil; s = s.from {
				path = append([]Function{s.fn}, path...)
			}
			return path
		}
		for _, g := range all {
			if g.ID != f.ID && !g.Disabled && !visited[g.ID] && s.fn.leadsTo(g) {
				visited[g.ID] = true
				queue = append(queue, &step{g, s})
			}
		}
	}
	return nil
}

// checkLoop returns an error that names the functions of a loop this one is
// part of
func (c *FunctionClient) checkLoop() error {
	nodes, err := GetNodes(c.nc, "all", "all", data.NodeTypeFunction, false)
	if err != nil {
		return fmt.Errorf("error looking for loops: %w", err)
	}
	var all []Function
	for _, n := range nodes {
		// one that cannot be read does not run either
		if f, err := decodeFunction(n); err == nil {
			all = append(all, f)
		}
	}

	loop := findFunctionLoop(c.config, all)
	switch len(loop) {
	case 0:
		return nil
	case 1:
		return fmt.Errorf("an output is sent to a point this function reads")
	}
	names := make([]string, 0, len(loop)+1)
	for _, f := range append(loop, loop[0]) {
		name := f.Description
		if name == "" {
			name = f.ID
		}
		names = append(names, name)
	}
	return fmt.Errorf("functions form a loop: %v", strings.Join(names, " > "))
}
