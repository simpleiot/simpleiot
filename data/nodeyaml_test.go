package data_test

import (
	"os"
	"strings"
	"testing"

	yaml "github.com/goccy/go-yaml"
	"github.com/simpleiot/simpleiot/data"
)

// readFixture returns the tree fixture shared with the client and server tests.
func readFixture(t *testing.T) []byte {
	t.Helper()

	b, err := os.ReadFile("../testdata/tree.yaml")
	if err != nil {
		t.Fatalf("error reading fixture: %v", err)
	}

	return b
}

func parseFile(t *testing.T, in string) data.NodeFile {
	t.Helper()

	var f data.NodeFile
	if err := yaml.Unmarshal([]byte(in), &f); err != nil {
		t.Fatalf("error parsing: %v", err)
	}

	return f
}

func findPoint(t *testing.T, points data.Points, typ, key string) data.Point {
	t.Helper()

	p, ok := points.Find(typ, key)
	if !ok {
		t.Fatalf("point %v:%v not found in %v", typ, key, points)
	}

	return p
}

func TestNodeYAMLValueKinds(t *testing.T) {
	f := parseFile(t, `
nodes:
  - modbus:
      description: Modbus sensors
      port: "9600"
      baud: 9600
      scale: 0.5
      debug: true
      off: false
      blank:
`)

	if len(f.Nodes) != 1 {
		t.Fatalf("expected 1 node, got %v", len(f.Nodes))
	}

	n := f.Nodes[0]
	if n.Type != "modbus" {
		t.Fatalf("expected type modbus, got %v", n.Type)
	}

	if got := findPoint(t, n.Points, "description", "").Txt(); got != "Modbus sensors" {
		t.Errorf("description: got %q", got)
	}

	// a quoted number is text, an unquoted one is a value
	port := findPoint(t, n.Points, "port", "")
	if port.Txt() != "9600" {
		t.Errorf("port should be text, got %v", port)
	}
	if port.Val() != 0 {
		t.Errorf("port should have no numeric value, got %v", port.Val())
	}

	baud := findPoint(t, n.Points, "baud", "")
	if baud.Val() != 9600 {
		t.Errorf("baud: got %v", baud.Val())
	}
	if baud.Txt() != "" {
		t.Errorf("baud should not be text, got %q", baud.Txt())
	}

	if got := findPoint(t, n.Points, "scale", "").Val(); got != 0.5 {
		t.Errorf("scale: got %v", got)
	}

	if got := findPoint(t, n.Points, "debug", "").Val(); got != 1 {
		t.Errorf("debug: got %v", got)
	}

	if got := findPoint(t, n.Points, "off", "").Val(); got != 0 {
		t.Errorf("off: got %v", got)
	}

	blank := findPoint(t, n.Points, "blank", "")
	if blank.Val() != 0 || blank.Txt() != "" || len(blank.Data) != 0 {
		t.Errorf("blank should carry no value, got %v", blank)
	}
}

func TestNodeYAMLKeyedPoints(t *testing.T) {
	f := parseFile(t, `
nodes:
  - metrics:
      metricSysCPUFreq:
        cpu0: 1400
        cpu1: 1600
      tag: [alpha, beta]
`)

	n := f.Nodes[0]

	if got := findPoint(t, n.Points, "metricSysCPUFreq", "cpu0").Val(); got != 1400 {
		t.Errorf("cpu0: got %v", got)
	}
	if got := findPoint(t, n.Points, "metricSysCPUFreq", "cpu1").Val(); got != 1600 {
		t.Errorf("cpu1: got %v", got)
	}

	// a sequence is keyed by index
	if got := findPoint(t, n.Points, "tag", "0").Txt(); got != "alpha" {
		t.Errorf("tag 0: got %q", got)
	}
	if got := findPoint(t, n.Points, "tag", "1").Txt(); got != "beta" {
		t.Errorf("tag 1: got %q", got)
	}
}

func TestNodeYAMLChildrenAndIDs(t *testing.T) {
	f := parseFile(t, `
nodes:
  - group:
      description: Sensors
      children:
        - modbus:
            description: Modbus sensors
            children:
              - modbusIo:
                  description: Tank level
  - variable:
      parent: Sensors
      description: Tank level
`)

	if len(f.Nodes) != 2 {
		t.Fatalf("expected 2 top level nodes, got %v", len(f.Nodes))
	}

	group := f.Nodes[0]

	if len(group.Children) != 1 {
		t.Fatalf("expected 1 child, got %v", len(group.Children))
	}

	modbus := group.Children[0]
	if modbus.Type != "modbus" {
		t.Errorf("child type: got %v", modbus.Type)
	}

	if len(modbus.Children) != 1 || modbus.Children[0].Type != "modbusIo" {
		t.Fatalf("expected a modbusIo grandchild, got %v", modbus.Children)
	}

	v := f.Nodes[1]
	if v.Parent != "Sensors" {
		t.Errorf("parent: got %q", v.Parent)
	}
}

func TestNodeYAMLEdgePointsAndIDPoint(t *testing.T) {
	f := parseFile(t, `
nodes:
  - user:
      firstName: Admin
      id: 7
      edgePoints:
        role: admin
`)

	n := f.Nodes[0]

	if got := findPoint(t, n.Points, "firstName", "").Txt(); got != "Admin" {
		t.Errorf("firstName: got %q", got)
	}

	// id is an ordinary point type, the way Modbus and OneWire nodes use it
	if got := findPoint(t, n.Points, "id", "").Val(); got != 7 {
		t.Errorf("id point: got %v", got)
	}

	// edge points are spelled the same way points are
	if got := findPoint(t, n.EdgePoints, "role", "").Txt(); got != "admin" {
		t.Errorf("role: got %q", got)
	}
}

func TestNodeYAMLIntegerAndFloat(t *testing.T) {
	f := parseFile(t, `
nodes:
  - modbus:
      count: 3
      scale: 1.5
`)

	n := f.Nodes[0]

	count := findPoint(t, n.Points, "count", "")
	if count.DataType != data.PointDataTypeInt || count.Val() != 3 {
		t.Errorf("3 should be an integer point, got %v", count)
	}

	scale := findPoint(t, n.Points, "scale", "")
	if scale.DataType != data.PointDataTypeFloat || scale.Val() != 1.5 {
		t.Errorf("1.5 should be a float point, got %v", scale)
	}

	// an integer and a float of the same value say the same thing
	if !data.SameValue(data.NewPointInt("x", "", 5), data.NewPointFloat("x", "", 5)) {
		t.Error("an integer 5 and a float 5 should compare equal")
	}
}

func TestNodeYAMLOldFormatRejected(t *testing.T) {
	var f data.NodeFile
	err := yaml.Unmarshal([]byte(`
nodes:
  - id: inst1
    type: device
    points:
      - type: description
        text: hi
`), &f)

	if err == nil {
		t.Fatal("expected an error for a file in the old format")
	}

	if !strings.Contains(err.Error(), "old export format") {
		t.Errorf("error should explain the format change, got: %v", err)
	}
}

func TestNodeYAMLMarshalShortForm(t *testing.T) {
	n := data.NodeYAML{
		Type: "modbus",
		Points: data.Points{
			data.NewPointString("description", "", "Modbus sensors"),
			data.NewPointFloat("baud", "", 9600),
			data.NewPointString("port", "", "9600"),
			data.NewPointFloat("scale", "", 0.5),
		},
	}

	out, err := yaml.Marshal(data.NodeFile{Nodes: []data.NodeYAML{n}})
	if err != nil {
		t.Fatal(err)
	}

	got := string(out)

	for _, want := range []string{
		"- modbus:",
		"baud: 9600",
		`port: "9600"`,
		"scale: 0.5",
		"description: Modbus sensors",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("expected %q in:\n%v", want, got)
		}
	}

	// points are ordered by type, so an unchanged tree exports identically
	if i, j := strings.Index(got, "baud:"), strings.Index(got, "description:"); i > j {
		t.Errorf("points should be sorted by type:\n%v", got)
	}
}

func TestNodeYAMLRoundTrip(t *testing.T) {
	orig := data.NodeFile{
		APIVersion: data.NodeFileAPIVersion,
		Nodes: []data.NodeYAML{
			{
				Type: "group",
				Points: data.Points{
					data.NewPointString("description", "", "Sensors"),
				},
				Children: []data.NodeYAML{
					{
						Type: "modbus",
						Points: data.Points{
							data.NewPointString("description", "", "Modbus sensors"),
							data.NewPointFloat("baud", "", 9600),
							data.NewPointString("port", "", "502"),
							data.NewPointFloat("scale", "", 0.125),
							data.NewPointFloat("metric", "cpu0", 1400),
							data.NewPointFloat("metric", "cpu1", 1600),
							data.NewPointString("tag", "0", "alpha"),
							data.NewPointString("tag", "1", "beta"),
							data.NewPointInt("count", "", 3),
						},
						EdgePoints: data.Points{
							data.NewPointString("role", "", "admin"),
						},
					},
				},
			},
		},
	}

	out, err := yaml.Marshal(orig)
	if err != nil {
		t.Fatal(err)
	}

	var back data.NodeFile
	if err := yaml.Unmarshal(out, &back); err != nil {
		t.Fatalf("error parsing what we wrote: %v\n%v", err, string(out))
	}

	out2, err := yaml.Marshal(back)
	if err != nil {
		t.Fatal(err)
	}

	if string(out) != string(out2) {
		t.Errorf("round trip changed the file:\n--- first ---\n%v\n--- second ---\n%v", string(out), string(out2))
	}

	if back.APIVersion != data.NodeFileAPIVersion {
		t.Errorf("apiVersion: got %v", back.APIVersion)
	}

	if len(back.Nodes) != 1 || len(back.Nodes[0].Children) != 1 {
		t.Fatalf("tree shape changed: %v", back.Nodes)
	}

	origPoints := orig.Nodes[0].Children[0].Points
	backPoints := back.Nodes[0].Children[0].Points

	if len(origPoints) != len(backPoints) {
		t.Fatalf("expected %v points, got %v:\n%v", len(origPoints), len(backPoints), string(out))
	}

	for _, want := range origPoints {
		got := findPoint(t, backPoints, want.Type, want.Key)
		if !data.SameValue(got, want) {
			t.Errorf("%v: got %v, want %v", want.Type, got, want)
		}
	}

	if got := findPoint(t, back.Nodes[0].Children[0].EdgePoints, "role", "").Txt(); got != "admin" {
		t.Errorf("edge point role: got %q", got)
	}
}

func TestNodeYAMLFixtureParses(t *testing.T) {
	// the fixture the import and provisioning tests share
	b := readFixture(t)

	var f data.NodeFile
	if err := yaml.Unmarshal(b, &f); err != nil {
		t.Fatalf("error parsing the shared fixture: %v", err)
	}

	if len(f.Nodes) < 4 {
		t.Fatalf("expected the fixture to carry several nodes, got %v", len(f.Nodes))
	}
}

func TestNodeYAMLOriginIsNotWritten(t *testing.T) {
	// origin says which client last wrote a point, which is provenance rather
	// than configuration, so a file never carries it
	p := data.NewPointString("description", "", "Sensors")
	p.Origin = "some-client"

	out, err := yaml.Marshal(data.NodeFile{
		Nodes: []data.NodeYAML{{Type: "group", Points: data.Points{p}}},
	})
	if err != nil {
		t.Fatal(err)
	}

	if strings.Contains(string(out), "some-client") {
		t.Errorf("origin should not be written:\n%v", string(out))
	}

	if !strings.Contains(string(out), "description: Sensors") {
		t.Errorf("the point should still be written in the short form:\n%v", string(out))
	}
}

func TestNodeYAMLMultiLineText(t *testing.T) {
	// a file node carries the contents of a file, which is the case that needs
	// a block scalar
	contents := "nodes:\n  - group:\n      description: From an upload\n"

	f := parseFile(t, `
nodes:
  - file:
      description: uploaded.yaml
      data: |
        nodes:
          - group:
              description: From an upload
`)

	got := findPoint(t, f.Nodes[0].Points, "data", "").Txt()
	if got != contents {
		t.Errorf("block scalar: got %q, want %q", got, contents)
	}

	// and it survives a round trip
	out, err := yaml.Marshal(data.NodeFile{Nodes: f.Nodes})
	if err != nil {
		t.Fatal(err)
	}

	var back data.NodeFile
	if err := yaml.Unmarshal(out, &back); err != nil {
		t.Fatalf("error parsing what we wrote: %v\n%v", err, string(out))
	}

	if again := findPoint(t, back.Nodes[0].Points, "data", "").Txt(); again != contents {
		t.Errorf("round trip: got %q, want %q\n%v", again, contents, string(out))
	}
}

func TestNodeYAMLRootSection(t *testing.T) {
	f := parseFile(t, `
root:
  description: Pump station 4
  tag: [north, pumps]
nodes:
  - group:
      description: Sensors
`)

	if got := findPoint(t, f.Root.Points, "description", "0").Txt(); got != "Pump station 4" {
		t.Errorf("description: got %q", got)
	}

	if got := findPoint(t, f.Root.Points, "tag", "1").Txt(); got != "pumps" {
		t.Errorf("tag 1: got %q", got)
	}

	if len(f.Nodes) != 1 {
		t.Errorf("expected 1 node, got %v", len(f.Nodes))
	}

	out, err := yaml.Marshal(f)
	if err != nil {
		t.Fatal(err)
	}

	back := parseFile(t, string(out))
	if len(back.Root.Points) != 3 {
		t.Errorf("root points did not round trip:\n%v", string(out))
	}
}

func TestNodeYAMLRootSectionLeftOutWhenEmpty(t *testing.T) {
	out, err := yaml.Marshal(data.NodeFile{Nodes: []data.NodeYAML{{Type: "group"}}})
	if err != nil {
		t.Fatal(err)
	}

	if strings.Contains(string(out), "root") {
		t.Errorf("an empty root: section should be left out:\n%v", string(out))
	}
}

func TestNodeYAMLRootSectionRejectsChildren(t *testing.T) {
	var f data.NodeFile
	err := yaml.Unmarshal([]byte(`
root:
  description: Pump station 4
  children:
    - group:
        description: Sensors
`), &f)

	if err == nil || !strings.Contains(err.Error(), "children") {
		t.Errorf("expected an error naming children, got %v", err)
	}
}

func TestNodeYAMLMirrorEntry(t *testing.T) {
	var f data.NodeFile
	err := yaml.Unmarshal([]byte(`
nodes:
  - group:
      description: Site B
      children:
        - modbus:
            mirror: Modbus sensors
            edgePoints:
              role: admin
`), &f)

	if err != nil {
		t.Fatal(err)
	}

	m := f.Nodes[0].Children[0]

	if m.Type != "modbus" || m.Mirror != "Modbus sensors" {
		t.Errorf("mirror entry: got type %q mirror %q", m.Type, m.Mirror)
	}

	if len(m.Points) != 0 {
		t.Errorf("a mirror entry has no points, got %v", m.Points)
	}

	if role, _ := m.EdgePoints.Text("role", ""); role != "admin" {
		t.Errorf("edge points should be read, got role %q", role)
	}

	out, err := yaml.Marshal(f)
	if err != nil {
		t.Fatal(err)
	}

	if !strings.Contains(string(out), "mirror: Modbus sensors") {
		t.Errorf("a mirror entry should be written back:\n%v", string(out))
	}
}

func TestNodeYAMLMirrorEntryRejectsPointsAndChildren(t *testing.T) {
	for _, in := range []string{`
nodes:
  - modbus:
      mirror: Modbus sensors
      baud: 9600
`, `
nodes:
  - modbus:
      mirror: Modbus sensors
      children:
        - variable:
            description: Level
`, `
nodes:
  - modbus:
      mirror: ""
`} {
		var f data.NodeFile
		if err := yaml.Unmarshal([]byte(in), &f); err == nil {
			t.Errorf("expected an error for:\n%v", in)
		}
	}
}

// A quoted key is the text in the quotes. An export quotes a key that looks
// like a number, so a default beside a named key has to survive the round trip.
func TestNodeYAMLQuotedKeys(t *testing.T) {
	for _, in := range []string{
		"nodes:\n  - group:\n      recordPolicy:\n        \"0\": period\n        temp: change\n",
		"nodes:\n  - group:\n      recordPolicy:\n        0: period\n        'temp': change\n",
	} {
		var f data.NodeFile
		if err := yaml.Unmarshal([]byte(in), &f); err != nil {
			t.Fatal(err)
		}
		for range 2 {
			pts := f.Nodes[0].Points
			for key, want := range map[string]string{"0": "period", "temp": "change"} {
				if p, ok := pts.Find("recordPolicy", key); !ok || p.Txt() != want {
					t.Errorf("key %v: got %v, want %v, from:\n%v", key, p.Txt(), want, in)
				}
			}

			out, err := yaml.Marshal(f)
			if err != nil {
				t.Fatal(err)
			}
			in = string(out)
			f = data.NodeFile{}
			if err := yaml.Unmarshal(out, &f); err != nil {
				t.Fatal(err)
			}
		}
	}
}

// An import must not start field mode
func TestNodeYAMLFieldMode(t *testing.T) {
	out, err := yaml.Marshal(data.NodeFile{Nodes: []data.NodeYAML{{Type: "group", Points: data.Points{
		data.NewPointFloat(data.PointTypeFieldMode, "0", 1),
		data.NewPointString(data.PointTypeDescription, "0", "g"),
	}}}})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(out), data.PointTypeFieldMode) || !strings.Contains(string(out), "description") {
		t.Errorf("exported:\n%s", out)
	}
}
