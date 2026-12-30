package record

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

var graphs = flag.Bool("graphs", false, "draw the graphs of the slope filter in docs/ref/images")

const graphDir = "../../docs/ref/images"

// graph is a signal, sampled every 5 s, and how to draw it
type graph struct {
	title  string
	length float64
	signal func(float64) float64
	// lo and hi are the ends of the value axis
	lo, hi float64
	// minChange is the recordMinChange setting
	minChange float64
}

// TestSlopeGraphs draws the graphs in the store reference: signals from the
// tests, and what the filter stores of them with the built-in settings. Run it
// after a change to the filter:
//
//	go test ./store/record -run SlopeGraphs -graphs
func TestSlopeGraphs(t *testing.T) {
	if !*graphs {
		t.Skip("run with -graphs to draw them")
	}
	n := noise(0.1)
	drawGraphs(t, "slope-shape.svg",
		"four signals and the points slope stores of them: both sides of a step, the top of a peak, "+
			"points along a bend, and each change of an on and off value",
		[]graph{
			{title: "Step", length: 3600, signal: func(at float64) float64 {
				if at >= 1800 {
					return 50 + n()
				}
				return 40 + n()
			}, lo: 35, hi: 55},
			{title: "Peak", length: 2000, signal: func(at float64) float64 {
				return 40 + 20*bump(at) + n()
			}, lo: 35, hi: 65},
			{title: "Bend", length: 7200, signal: func(at float64) float64 {
				return rise(300)(at) + n()
			}, lo: 30, hi: 80},
			{title: "On and off", length: 600, signal: func(at float64) float64 {
				return float64(int(at/5) / 10 % 2)
			}, lo: -0.25, hi: 1.25},
		})
	steady := func() func(float64) float64 {
		n := noise(1)
		return func(float64) float64 { return 40 + n() }
	}
	drawGraphs(t, "slope-noise.svg",
		"a steady, noisy signal stored with and without a smallest change: without one, some of the "+
			"larger swings are stored, and with one, a point each 10 minutes",
		[]graph{
			{title: "Built-in settings", length: 7200, signal: steady(), lo: 30, hi: 50},
			{title: "Smallest change of 8", length: 7200, signal: steady(), lo: 30, hi: 50, minChange: 8},
		})
}

func drawGraphs(t *testing.T, name, label string, gs []graph) {
	t.Helper()
	const panelW, panelH, top = 440, 230, 40
	height := top + (len(gs)+1)/2*panelH

	var b strings.Builder
	fmt.Fprintf(&b, `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 900 %v" width="900" height="%v" role="img" aria-label="%v">`+"\n",
		height, height, label)
	b.WriteString("  <!-- Drawn by TestSlopeGraphs in store/record/graph_test.go. -->\n")
	b.WriteString(graphStyle(t))
	fmt.Fprintf(&b, `  <rect class="bg" width="900" height="%v"/>`+"\n", height)
	b.WriteString(`  <line class="edge" style="stroke: var(--muted); stroke-width: 1" x1="60" y1="20" x2="84" y2="20"/>
  <text class="small" x="92" y="20">samples, one every 5 s</text>
  <line class="edge c-blue" x1="240" y1="20" x2="264" y2="20"/><circle class="head c-blue" cx="252" cy="20" r="3"/>
  <text class="small" x="272" y="20">stored points, and the line a graph draws between them</text>
`)
	for i, g := range gs {
		in, out := slopeRun(t, Settings{Period: 10 * time.Minute, MinChange: g.minChange}, 5, g.length, g.signal)
		t.Logf("%-22v stored %v of %v, error %.2f", g.title, len(out), len(in), maxError(in, out))
		g.draw(&b, float64(10+i%2*panelW), float64(top+i/2*panelH), in, out)
	}
	b.WriteString("</svg>\n")
	if err := os.WriteFile(filepath.Join(graphDir, name), []byte(b.String()), 0o644); err != nil {
		t.Fatal(err)
	}
}

// draw adds one graph, with its corner at x0, y0
func (g graph) draw(b *strings.Builder, x0, y0 float64, in, out []pair) {
	const left, right, top, bottom = 50.0, 425.0, 30.0, 190.0
	px := func(at float64) float64 { return x0 + left + (right-left)*at/g.length }
	py := func(v float64) float64 { return y0 + bottom - (bottom-top)*(v-g.lo)/(g.hi-g.lo) }
	line := func(ps []pair) string {
		var s []string
		for _, p := range ps {
			s = append(s, fmt.Sprintf("%.1f,%.1f", px(p.t), py(p.v)))
		}
		return strings.Join(s, " ")
	}

	fmt.Fprintf(b, `  <text class="bold" x="%v" y="%v">%v</text>`+"\n", x0+left, y0+15, g.title)
	fmt.Fprintf(b, `  <text class="small muted" x="%v" y="%v" text-anchor="end">%v samples, %v stored</text>`+"\n",
		x0+right, y0+15, len(in), len(out))

	ticks := []float64{g.lo, (g.lo + g.hi) / 2, g.hi}
	if g.hi < 2 {
		ticks = []float64{0, 1}
	}
	for _, v := range ticks {
		fmt.Fprintf(b, `  <line x1="%v" y1="%.1f" x2="%v" y2="%.1f" style="stroke: var(--gray-s); stroke-width: 0.5; opacity: 0.5"/>`+"\n",
			x0+left, py(v), x0+right, py(v))
		fmt.Fprintf(b, `  <text class="small muted" x="%v" y="%.1f" text-anchor="end">%v</text>`+"\n",
			x0+left-8, py(v), v)
	}
	step := 30.0
	if g.length < 1200 {
		step = 2
	} else if g.length < 3000 {
		step = 10
	} else if g.length < 7000 {
		step = 15
	}
	for m := 0.0; m*60 <= g.length; m += step {
		unit := ""
		if m == 0 {
			unit = " min"
		}
		fmt.Fprintf(b, `  <text class="small muted" x="%.1f" y="%v" text-anchor="middle">%v%v</text>`+"\n",
			px(m*60), y0+bottom+15, m, unit)
	}

	fmt.Fprintf(b, `  <polyline class="edge" style="stroke: var(--muted); stroke-width: 1" points="%v"/>`+"\n", line(in))
	fmt.Fprintf(b, `  <polyline class="edge c-blue" points="%v"/>`+"\n", line(out))
	for _, p := range out {
		fmt.Fprintf(b, `  <circle class="head c-blue" cx="%.1f" cy="%.1f" r="3"/>`+"\n", px(p.t), py(p.v))
	}
}

// graphStyle returns the style block the diagrams in the documentation share
func graphStyle(t *testing.T) string {
	t.Helper()
	svg, err := os.ReadFile(filepath.Join(graphDir, "store-retention.svg"))
	if err != nil {
		t.Fatal(err)
	}
	s := string(svg)
	from, to := strings.Index(s, "  <style>"), strings.Index(s, "</style>\n")
	if from < 0 || to < from {
		t.Fatal("no style block found")
	}
	return s[from : to+len("</style>\n")]
}
