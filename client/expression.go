package client

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"math"
	"sort"
	"strconv"
	"strings"
)

// expressionMaxLen bounds how large an expression can be. An expression has no
// loops and nothing that grows, so this also bounds how long one runs.
const expressionMaxLen = 1000

// expression is a formula over named numbers, such as max(a, b)*1.8 + 32. It
// is read with Go's own parser, and only what is listed in this file is
// accepted, so it has no access to anything but the values it is given.
type expression struct {
	root ast.Expr
}

// expressionFunc is a function an expression can call. args is how many
// arguments it takes, or 0 for one or more.
type expressionFunc struct {
	args int
	fn   func(a []float64) float64
}

func func1(f func(float64) float64) expressionFunc {
	return expressionFunc{1, func(a []float64) float64 { return f(a[0]) }}
}

var expressionFuncs = map[string]expressionFunc{
	"abs":   func1(math.Abs),
	"ceil":  func1(math.Ceil),
	"exp":   func1(math.Exp),
	"floor": func1(math.Floor),
	"ln":    func1(math.Log),
	"log10": func1(math.Log10),
	"round": func1(math.Round),
	"sqrt":  func1(math.Sqrt),
	"pow":   {2, func(a []float64) float64 { return math.Pow(a[0], a[1]) }},
	// clamp(x, low, high)
	"clamp": {3, func(a []float64) float64 { return math.Max(a[1], math.Min(a[2], a[0])) }},
	// when(condition, then, else); "if" is a word the parser keeps
	"when": {3, func(a []float64) float64 {
		if a[0] != 0 {
			return a[1]
		}
		return a[2]
	}},
	"avg": {0, func(a []float64) float64 {
		sum := 0.0
		for _, v := range a {
			sum += v
		}
		return sum / float64(len(a))
	}},
	"max": {0, func(a []float64) float64 {
		ret := a[0]
		for _, v := range a[1:] {
			ret = math.Max(ret, v)
		}
		return ret
	}},
	"min": {0, func(a []float64) float64 {
		ret := a[0]
		for _, v := range a[1:] {
			ret = math.Min(ret, v)
		}
		return ret
	}},
}

// expressionBinary holds the operators between two values. A comparison is 1
// or 0, and any value but 0 counts as true.
var expressionBinary = map[token.Token]func(a, b float64) float64{
	token.ADD:  func(a, b float64) float64 { return a + b },
	token.SUB:  func(a, b float64) float64 { return a - b },
	token.MUL:  func(a, b float64) float64 { return a * b },
	token.QUO:  func(a, b float64) float64 { return a / b },
	token.REM:  math.Mod,
	token.LSS:  func(a, b float64) float64 { return boolFloat(a < b) },
	token.LEQ:  func(a, b float64) float64 { return boolFloat(a <= b) },
	token.GTR:  func(a, b float64) float64 { return boolFloat(a > b) },
	token.GEQ:  func(a, b float64) float64 { return boolFloat(a >= b) },
	token.EQL:  func(a, b float64) float64 { return boolFloat(a == b) },
	token.NEQ:  func(a, b float64) float64 { return boolFloat(a != b) },
	token.LAND: func(a, b float64) float64 { return boolFloat(a != 0 && b != 0) },
	token.LOR:  func(a, b float64) float64 { return boolFloat(a != 0 || b != 0) },
}

func boolFloat(b bool) float64 {
	if b {
		return 1
	}
	return 0
}

// checkExpressionName returns an error for a name an expression cannot use
// for a value
func checkExpressionName(name string) error {
	if !token.IsIdentifier(name) {
		return fmt.Errorf("%q is not a name: use letters, digits, and underscores", name)
	}
	if _, ok := expressionFuncs[name]; ok {
		return fmt.Errorf("%q is the name of a function", name)
	}
	return nil
}

// parseExpression reads an expression that may use the names given
func parseExpression(s string, names map[string]bool) (*expression, error) {
	if len(s) > expressionMaxLen {
		return nil, fmt.Errorf("expression is longer than %v characters", expressionMaxLen)
	}
	root, err := parser.ParseExpr(s)
	if err != nil {
		return nil, fmt.Errorf("expression cannot be read: %w", err)
	}
	if err := checkExpression(root, names); err != nil {
		return nil, err
	}
	return &expression{root}, nil
}

// checkExpression accepts only what eval handles
func checkExpression(e ast.Expr, names map[string]bool) error {
	switch e := e.(type) {
	case *ast.ParenExpr:
		return checkExpression(e.X, names)

	case *ast.BasicLit:
		if e.Kind == token.INT || e.Kind == token.FLOAT {
			if _, err := strconv.ParseFloat(e.Value, 64); err == nil {
				return nil
			}
		}
		return fmt.Errorf("expression: %v is not a number", e.Value)

	case *ast.Ident:
		if !names[e.Name] {
			known := make([]string, 0, len(names))
			for n := range names {
				known = append(known, n)
			}
			sort.Strings(known)
			return fmt.Errorf("expression: no input named %v; the inputs are: %v",
				e.Name, strings.Join(known, ", "))
		}
		return nil

	case *ast.UnaryExpr:
		if e.Op != token.SUB && e.Op != token.ADD && e.Op != token.NOT {
			return fmt.Errorf("expression: operator %v is not supported", e.Op)
		}
		return checkExpression(e.X, names)

	case *ast.BinaryExpr:
		if _, ok := expressionBinary[e.Op]; !ok {
			return fmt.Errorf("expression: operator %v is not supported", e.Op)
		}
		if err := checkExpression(e.X, names); err != nil {
			return err
		}
		return checkExpression(e.Y, names)

	case *ast.CallExpr:
		name, ok := e.Fun.(*ast.Ident)
		if !ok || e.Ellipsis != token.NoPos {
			return fmt.Errorf("expression: only the listed functions can be called")
		}
		f, ok := expressionFuncs[name.Name]
		if !ok {
			return fmt.Errorf("expression: no function named %v", name.Name)
		}
		if len(e.Args) == 0 || (f.args > 0 && len(e.Args) != f.args) {
			return fmt.Errorf("expression: wrong number of values for %v", name.Name)
		}
		for _, a := range e.Args {
			if err := checkExpression(a, names); err != nil {
				return err
			}
		}
		return nil
	}

	return fmt.Errorf("expression: only numbers, inputs, operators, and functions can be used")
}

// eval returns the result for the values given, one for each name
func (x *expression) eval(values map[string]float64) (float64, error) {
	v := evalExpression(x.root, values)
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0, fmt.Errorf("the result is not a number")
	}
	return v, nil
}

func evalExpression(e ast.Expr, values map[string]float64) float64 {
	switch e := e.(type) {
	case *ast.ParenExpr:
		return evalExpression(e.X, values)
	case *ast.BasicLit:
		v, _ := strconv.ParseFloat(e.Value, 64)
		return v
	case *ast.Ident:
		return values[e.Name]
	case *ast.UnaryExpr:
		v := evalExpression(e.X, values)
		switch e.Op {
		case token.SUB:
			return -v
		case token.NOT:
			return boolFloat(v == 0)
		}
		return v
	case *ast.BinaryExpr:
		return expressionBinary[e.Op](evalExpression(e.X, values), evalExpression(e.Y, values))
	case *ast.CallExpr:
		args := make([]float64, len(e.Args))
		for i, a := range e.Args {
			args[i] = evalExpression(a, values)
		}
		return expressionFuncs[e.Fun.(*ast.Ident).Name].fn(args)
	}
	return math.NaN()
}
