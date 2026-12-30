package client

import (
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/simpleiot/simpleiot/data"
)

// This file is the part of the point link client that calculates a value from
// several inputs, for a link with an expression.

// PointLinkInput represents the config of a pointLinkInput node, a child of a
// point link that names one value its expression uses
type PointLinkInput struct {
	ID          string `node:"id"`
	Parent      string `node:"parent"`
	Description string `point:"description"`
	// Name is what the expression calls the value
	Name string `point:"name"`
	// NodeID, PointType, and PointKey are the point to read
	NodeID    string `point:"nodeID"`
	PointType string `point:"pointType"`
	PointKey  string `point:"pointKey"`
	// MaxAge is how old the value may be in seconds; zero is no limit
	MaxAge float64 `point:"maxAge"`
}

func (in PointLinkInput) key() string {
	if in.PointKey == "" {
		return "0"
	}
	return in.PointKey
}

func (in PointLinkInput) maxAge() time.Duration {
	if !(in.MaxAge > 0) {
		return 0
	}
	return pointDuration(in.MaxAge, time.Second, 0, time.Second)
}

// linkValue is the current value of an input
type linkValue struct {
	config PointLinkInput
	// problem says why there is no value, "" when there is one
	problem string
	v       float64
	// time is the point's own, and seen is what its age is measured from
	time, seen time.Time
}

// set takes a point as the current value
func (l *linkValue) set(p data.Point, seen time.Time) {
	l.time, l.seen = p.Time, seen
	l.v = p.Val()
	switch {
	case p.Tombstone%2 == 1:
		l.problem = "has no value"
	case !p.Numeric():
		l.problem = "is not a number"
	default:
		l.problem = ""
	}
}

// expires returns when the value becomes too old, zero for never
func (l *linkValue) expires() time.Time {
	if d := l.config.maxAge(); d > 0 && l.problem == "" {
		return l.seen.Add(d)
	}
	return time.Time{}
}

// linkCalc is the state of a link that calculates
type linkCalc struct {
	expr   *expression
	inputs []linkValue
	// dirty is set when an input changed since the last calculation, at
	// last
	dirty bool
	last  time.Time
	// timer runs at the next time there is something to do
	timer *time.Timer
}

// calculates reports whether the link has an expression, and so calculates a
// value rather than copying points
func (l PointLink) calculates() bool {
	return strings.TrimSpace(l.Expression) != ""
}

// destKey is the key a calculated value is written with
func (l PointLink) destKey() string {
	if l.DestPointKey == "" {
		return "0"
	}
	return l.DestPointKey
}

// validateCalc is validate for a link that calculates
func (l PointLink) validateCalc() (*expression, error) {
	if l.DestNodeID == "" {
		return nil, fmt.Errorf("destination node must be set")
	}
	if l.DestPointType == "" {
		return nil, fmt.Errorf("destination type must be set for an expression")
	}
	if err := data.CheckSubjectToken("destination point type", l.DestPointType); err != nil {
		return nil, err
	}
	if l.DestPointKey != "" {
		if err := data.CheckSubjectToken("destination point key", l.DestPointKey); err != nil {
			return nil, err
		}
	}
	if len(l.Inputs) == 0 {
		return nil, fmt.Errorf("an expression needs at least one input node")
	}

	names := map[string]bool{}
	for _, in := range l.Inputs {
		if err := checkExpressionName(in.Name); err != nil {
			return nil, fmt.Errorf("input name: %w", err)
		}
		if names[in.Name] {
			return nil, fmt.Errorf("two inputs are named %v", in.Name)
		}
		names[in.Name] = true

		if in.NodeID == "" || in.PointType == "" {
			return nil, fmt.Errorf("input %v: node and point type must be set", in.Name)
		}
		if err := data.CheckSubjectToken("point type", in.PointType); err != nil {
			return nil, fmt.Errorf("input %v: %w", in.Name, err)
		}
		if err := data.CheckSubjectToken("point key", in.key()); err != nil {
			return nil, fmt.Errorf("input %v: %w", in.Name, err)
		}
		if data.IsSecretPointType(in.PointType) {
			return nil, fmt.Errorf("input %v: point type %v holds a credential and cannot be read",
				in.Name, in.PointType)
		}
		if in.NodeID == l.DestNodeID && in.PointType == l.DestPointType && in.key() == l.destKey() {
			return nil, fmt.Errorf("input %v is the destination", in.Name)
		}
	}

	return parseExpression(l.Expression, names)
}

// startCalc listens to the inputs and reads their current values
func (c *PointLinkClient) startCalc() error {
	expr, err := c.config.validateCalc()
	if err != nil {
		return err
	}

	calc := &linkCalc{expr: expr, timer: time.NewTimer(time.Hour)}
	calc.timer.Stop()
	c.calc = calc
	for i, in := range c.config.Inputs {
		calc.inputs = append(calc.inputs, linkValue{config: in, problem: "has no value"})
		if err := c.listen(in.NodeID, in.PointType, in.key(), i); err != nil {
			return err
		}
	}

	// read after subscribing, so no value falls between the two
	for i := range calc.inputs {
		in := &calc.inputs[i]
		nodes, err := GetNodes(c.nc, "all", in.config.NodeID, "", false)
		if err != nil {
			return fmt.Errorf("error reading input %v: %w", in.config.Name, err)
		}
		if len(nodes) == 0 {
			continue
		}
		p, ok := nodes[0].Points.Find(in.config.PointType, in.config.key())
		if ok && !c.fromLink(p) {
			in.set(p, p.Time)
		}
	}

	if c.config.SendOnStart {
		calc.dirty = true
		c.runCalc()
	} else {
		c.setError(calc.problem(time.Now()))
		c.scheduleCalc()
	}
	return nil
}

// calcInput takes a point that arrived for an input
func (c *PointLinkClient) calcInput(input int, points data.Points) {
	in := &c.calc.inputs[input]
	for _, p := range points {
		// a value read at the start can also arrive here
		if !p.Time.After(in.time) || c.fromLink(p) {
			continue
		}
		in.set(p, time.Now())
		c.calc.dirty = true
	}
	c.runCalc()
}

// problem says why nothing can be calculated, "" when it can
func (k *linkCalc) problem(now time.Time) string {
	for _, in := range k.inputs {
		if in.problem != "" {
			return fmt.Sprintf("input %v %v", in.config.Name, in.problem)
		}
		if e := in.expires(); !e.IsZero() && !now.Before(e) {
			return fmt.Sprintf("input %v is older than %v", in.config.Name, in.config.maxAge())
		}
	}
	return ""
}

// calcDue returns the time of the next calculation
func (c *PointLinkClient) calcDue() time.Time {
	return c.calc.last.Add(pointDuration(c.config.MinInterval, time.Second, 0, 0))
}

// runCalc calculates and publishes the result if an input changed and the
// minimum interval has passed, and reports an input that has become too old
func (c *PointLinkClient) runCalc() {
	now := time.Now()
	k := c.calc

	if problem := k.problem(now); problem != "" {
		k.dirty = false
		c.setError(problem)
	} else if k.dirty && !now.Before(c.calcDue()) {
		k.dirty = false
		k.last = now
		c.publishCalc(now)
	}

	c.scheduleCalc()
}

func (c *PointLinkClient) publishCalc(now time.Time) {
	values := make(map[string]float64, len(c.calc.inputs))
	for _, in := range c.calc.inputs {
		values[in.config.Name] = in.v
	}

	v, err := c.calc.expr.eval(values)
	if err != nil {
		c.setError(err.Error())
		return
	}

	p := data.NewPointFloat(c.config.DestPointType, c.config.destKey(), v)
	p.Time = now
	p.Origin = c.config.ID
	if err := c.send(p); err != nil {
		log.Printf("Point link %v: error sending point: %v", c.config.Description, err)
		return
	}
	c.setError("")
}

// scheduleCalc sets the timer for the next calculation that is waiting, or
// the next input to become too old
func (c *PointLinkClient) scheduleCalc() {
	var next time.Time
	if c.calc.dirty {
		next = c.calcDue()
	}
	now := time.Now()
	for i := range c.calc.inputs {
		e := c.calc.inputs[i].expires()
		if !e.IsZero() && e.After(now) && (next.IsZero() || e.Before(next)) {
			next = e
		}
	}

	c.calc.timer.Stop()
	if !next.IsZero() {
		c.calc.timer.Reset(time.Until(next))
	}
}

// calcTimer is the channel of the calculation timer, nil when the link copies
func (c *PointLinkClient) calcTimer() <-chan time.Time {
	if c.calc == nil {
		return nil
	}
	return c.calc.timer.C
}
