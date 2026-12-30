package client

import (
	"fmt"
	"strings"

	"github.com/nats-io/nats.go"
	"github.com/simpleiot/simpleiot/data"
)

// ApplyOptions controls how a node file is applied.
type ApplyOptions struct {
	// Origin is recorded on every point applied, and is "import" for
	// siot import and "provision:<name>" for a provisioning pass.
	Origin string
	// DryRun plans the work without sending anything.
	DryRun bool
}

// ApplySend is one node the file wants created or updated. For an update,
// Node carries only the points that differ from what the tree already holds.
type ApplySend struct {
	Node    data.NodeEdge
	Key     string
	Created bool
}

// ApplyMirror is one mirror: entry. For a new mirror, Source is the parent of
// the edge the node is mirrored from and EdgePoints are the file's edge points
// for the new edge; for an edge that already exists, EdgePoints carries only
// the ones that differ.
type ApplyMirror struct {
	ID         string
	Type       string
	Key        string
	Source     string
	Parent     string
	ParentKey  string
	EdgePoints data.Points
	Created    bool
}

// ApplyDelete is one node a delete: entry matched.
type ApplyDelete struct {
	ID     string
	Parent string
	Key    string
	Type   string
}

// ApplyPlan is what applying a file will do. A file that has already been
// applied plans nothing, which is what makes applying it repeatedly safe.
type ApplyPlan struct {
	// Root holds the points from the file's root: section that differ from
	// what this instance's device node already holds.
	Root   data.Points
	Send   []ApplySend
	Mirror []ApplyMirror
	Delete []ApplyDelete
	// Errors holds per entry failures. An entry that fails is skipped along
	// with its children; the rest of the file still applies.
	Errors []error
}

// Empty reports whether the plan has nothing to do.
func (p ApplyPlan) Empty() bool {
	return len(p.Root) == 0 && len(p.Send) == 0 && len(p.Mirror) == 0 && len(p.Delete) == 0
}

func (p ApplyPlan) String() string {
	if p.Empty() && len(p.Errors) == 0 {
		return "nothing to do\n"
	}

	var b strings.Builder

	if len(p.Root) > 0 {
		fmt.Fprintf(&b, "update root (%v point(s))\n", len(p.Root))
	}

	for _, s := range p.Send {
		what := "update"
		if s.Created {
			what = "create"
		}

		key := s.Key
		if key == "" {
			key = s.Node.ID
		}

		fmt.Fprintf(&b, "%v %v %v (%v point(s))\n", what, s.Node.Type, key, len(s.Node.Points))
	}

	for _, m := range p.Mirror {
		if m.Created {
			fmt.Fprintf(&b, "mirror %v %v under %v\n", m.Type, m.Key, m.ParentKey)
		} else {
			fmt.Fprintf(&b, "update mirror %v %v under %v (%v edge point(s))\n", m.Type, m.Key, m.ParentKey, len(m.EdgePoints))
		}
	}

	for _, d := range p.Delete {
		fmt.Fprintf(&b, "delete %v %v\n", d.Type, d.Key)
	}

	for _, err := range p.Errors {
		fmt.Fprintf(&b, "error: %v\n", err)
	}

	return b.String()
}

// Apply makes the tree agree with a node file: nodes it describes are created
// or updated, nodes its delete: list names are removed, and nodes it does not
// mention are left alone. Applying the same file twice does what applying it
// once did, since nodes are matched by description rather than by ID.
func Apply(nc *nats.Conn, f data.NodeFile, o ApplyOptions) (ApplyPlan, error) {
	if f.APIVersion > data.NodeFileAPIVersion {
		return ApplyPlan{}, fmt.Errorf("this file is apiVersion %v, and this version of SIOT understands up to %v",
			f.APIVersion, data.NodeFileAPIVersion)
	}

	root, err := GetRootNode(nc)
	if err != nil {
		return ApplyPlan{}, fmt.Errorf("error getting root node: %w", err)
	}

	tree, err := getTree(nc, root.ID)
	if err != nil {
		return ApplyPlan{}, err
	}

	plan := planApply(f, tree, root.ID)

	if o.DryRun {
		return plan, nil
	}

	if len(plan.Root) > 0 {
		for i := range plan.Root {
			if plan.Root[i].Origin == "" {
				plan.Root[i].Origin = o.Origin
			}
		}

		// points only: the root's edge belongs to the instance, not the file
		if err := SendNodePoints(nc, root.ID, plan.Root, true); err != nil {
			return plan, fmt.Errorf("error sending root points: %w", err)
		}
	}

	for _, s := range plan.Send {
		if err := SendNode(nc, s.Node, o.Origin); err != nil {
			return plan, fmt.Errorf("error sending node %v: %w", s.Node.ID, err)
		}
	}

	// mirrors come after sends, so that a mirror of a node the file creates
	// has a node to mirror
	for _, m := range plan.Mirror {
		if m.Created {
			if err := MirrorNode(nc, m.ID, m.Source, m.Parent, o.Origin); err != nil {
				return plan, fmt.Errorf("error mirroring node %v: %w", m.ID, err)
			}
		}

		if len(m.EdgePoints) == 0 {
			continue
		}

		points := make(data.Points, len(m.EdgePoints))
		copy(points, m.EdgePoints)

		for i := range points {
			if points[i].Origin == "" {
				points[i].Origin = o.Origin
			}
		}

		if err := SendEdgePoints(nc, m.ID, m.Parent, points, true); err != nil {
			return plan, fmt.Errorf("error sending edge points for node %v: %w", m.ID, err)
		}
	}

	for _, d := range plan.Delete {
		if err := DeleteNode(nc, d.ID, d.Parent, o.Origin); err != nil {
			return plan, fmt.Errorf("error deleting node %v: %w", d.ID, err)
		}
	}

	return plan, nil
}

// getTree fetches the subtree below a node, flattened, so that matching can
// work against a snapshot rather than a query per entry.
func getTree(nc *nats.Conn, rootID string) ([]data.NodeEdge, error) {
	root, err := GetNodes(nc, "all", rootID, "", false)
	if err != nil {
		return nil, fmt.Errorf("error getting root node: %w", err)
	}

	if len(root) < 1 {
		return nil, fmt.Errorf("node %v not found", rootID)
	}

	out := []data.NodeEdge{root[0]}
	seen := map[string]bool{}

	var walk func(id string) error
	walk = func(id string) error {
		if seen[id] {
			// a node can be mirrored under more than one parent
			return nil
		}
		seen[id] = true

		children, err := GetNodes(nc, id, "all", "", false)
		if err != nil {
			return fmt.Errorf("error getting children of %v: %w", id, err)
		}

		for _, c := range children {
			out = append(out, c)

			if err := walk(c.ID); err != nil {
				return err
			}
		}

		return nil
	}

	if err := walk(rootID); err != nil {
		return nil, err
	}

	return out, nil
}

// working is the tree a plan is built against: the snapshot plus the nodes the
// plan is going to create, so that an entry can attach to a node an earlier
// entry in the same file described.
type working struct {
	nodes   []data.NodeEdge
	claimed map[string]bool
}

func (w *working) children(parent string) []data.NodeEdge {
	var out []data.NodeEdge

	for _, n := range w.nodes {
		if n.Parent == parent {
			out = append(out, n)
		}
	}

	return out
}

func (w *working) hasID(id string) bool {
	for _, n := range w.nodes {
		if n.ID == id {
			return true
		}
	}

	return false
}

func (w *working) add(n data.NodeEdge) {
	w.nodes = append(w.nodes, n)
}

// edges returns every edge of a node: one per parent it sits under.
func (w *working) edges(id string) []data.NodeEdge {
	var out []data.NodeEdge

	for _, n := range w.nodes {
		if n.ID == id {
			out = append(out, n)
		}
	}

	return out
}

// edge returns the edge of a node under one parent, if there is one.
func (w *working) edge(id, parent string) *data.NodeEdge {
	for _, n := range w.nodes {
		if n.ID == id && n.Parent == parent {
			return &n
		}
	}

	return nil
}

// findByKey resolves a parent: or mirror: reference, which names a node
// anywhere in the tree by its match key. A mirrored node is one node reached
// from several parents, so it counts once.
func (w *working) findByKey(key string) (string, error) {
	var found []data.NodeEdge
	seen := map[string]bool{}

	for _, n := range w.nodes {
		if n.Points.MatchKey() == key && !seen[n.ID] {
			seen[n.ID] = true
			found = append(found, n)
		}
	}

	switch len(found) {
	case 0:
		return "", fmt.Errorf("no node found with description %q", key)
	case 1:
		return found[0].ID, nil
	default:
		return "", fmt.Errorf("%v nodes have the description %q, so it does not say which one to use", len(found), key)
	}
}

// match finds the node an entry describes among the children of a parent. An
// entry with a match key matches on that; one without matches on node type,
// which is how the singletons -- one metrics node, one serial node -- are
// addressed.
func (w *working) match(entry data.NodeYAML, parent string) (*data.NodeEdge, error) {
	key := entry.Points.MatchKey()

	var found []data.NodeEdge

	for _, n := range w.children(parent) {
		if key != "" {
			if n.Points.MatchKey() == key {
				found = append(found, n)
			}
			continue
		}

		if n.Type == entry.Type {
			found = append(found, n)
		}
	}

	switch len(found) {
	case 0:
		return nil, nil
	case 1:
		n := found[0]

		if n.Type != entry.Type {
			return nil, fmt.Errorf("%q is a %v node here and a %v node in the file. "+
				"Delete it first if the type is meant to change", key, n.Type, entry.Type)
		}

		if w.claimed[n.ID] {
			return nil, fmt.Errorf("two entries in this file describe %q", describe(entry))
		}

		w.claimed[n.ID] = true

		return &n, nil
	default:
		return nil, fmt.Errorf("%v nodes here match %q, so it does not say which one to update",
			len(found), describe(entry))
	}
}

// describe names an entry for an error message.
func describe(entry data.NodeYAML) string {
	if key := entry.Points.MatchKey(); key != "" {
		return key
	}

	return "the " + entry.Type + " node"
}

// resolvedEntry is an entry with its place in the tree worked out.
type resolvedEntry struct {
	entry    data.NodeYAML
	id       string
	parent   string
	existing *data.NodeEdge
}

// mirrorEntry is a mirror: entry with the parent it attaches under worked out.
// The node it mirrors is resolved once the whole file has been walked, so it
// may be one the file creates further down.
type mirrorEntry struct {
	entry  data.NodeYAML
	parent string
}

// planApply works out what a file will do to a tree. It is pure, so the
// interesting half of applying a file is testable without a server.
func planApply(f data.NodeFile, tree []data.NodeEdge, root string) ApplyPlan {
	w := &working{nodes: append([]data.NodeEdge{}, tree...), claimed: map[string]bool{}}

	plan := ApplyPlan{}

	var resolved []resolvedEntry
	var mirrors []mirrorEntry

	var walk func(entries []data.NodeYAML, parent string, top bool)
	walk = func(entries []data.NodeYAML, parent string, top bool) {
		for _, e := range entries {
			if e.Type == "" {
				plan.Errors = append(plan.Errors, fmt.Errorf("a node needs a type"))
				continue
			}

			id := parent

			if e.Parent != "" {
				if !top {
					plan.Errors = append(plan.Errors, fmt.Errorf("%v: parent: only applies to a top level entry, "+
						"since a child attaches to the node it is nested under", describe(e)))
					continue
				}

				found, err := w.findByKey(e.Parent)
				if err != nil {
					plan.Errors = append(plan.Errors, fmt.Errorf("%v: %w", describe(e), err))
					continue
				}

				id = found
			}

			nodeParent := id

			if e.Mirror != "" {
				mirrors = append(mirrors, mirrorEntry{entry: e, parent: nodeParent})
				continue
			}

			existing, err := w.match(e, nodeParent)
			if err != nil {
				plan.Errors = append(plan.Errors, err)
				continue
			}

			var nodeID string

			if existing != nil {
				nodeID = existing.ID
			} else {
				nodeID = data.NewID()

				// so that a later entry can attach to what this one creates,
				// and so that a reference can name it
				w.add(data.NodeEdge{
					ID:     nodeID,
					Type:   e.Type,
					Parent: nodeParent,
					Points: e.Points,
				})
				w.claimed[nodeID] = true
			}

			resolved = append(resolved, resolvedEntry{entry: e, id: nodeID, parent: nodeParent, existing: existing})

			walk(e.Children, nodeID, false)
		}
	}

	walk(f.Nodes, root, true)

	if len(f.Root.Points) > 0 {
		points, err := resolveRefs(f.Root.Points, w)
		if err != nil {
			plan.Errors = append(plan.Errors, fmt.Errorf("root: %w", err))
		} else {
			var existing data.Points

			for _, n := range w.nodes {
				if n.ID == root {
					existing = n.Points
					break
				}
			}

			plan.Root = changedPoints(points, existing)
		}
	}

	for _, r := range resolved {
		points, err := resolveRefs(r.entry.Points, w)
		if err != nil {
			plan.Errors = append(plan.Errors, fmt.Errorf("%v: %w", describe(r.entry), err))
			continue
		}

		edgePoints, err := resolveRefs(r.entry.EdgePoints, w)
		if err != nil {
			plan.Errors = append(plan.Errors, fmt.Errorf("%v: %w", describe(r.entry), err))
			continue
		}

		created := r.existing == nil

		if !created {
			points = changedPoints(points, r.existing.Points)
			edgePoints = changedPoints(edgePoints, r.existing.EdgePoints)

			if len(points) == 0 && len(edgePoints) == 0 {
				continue
			}
		}

		plan.Send = append(plan.Send, ApplySend{
			Node: data.NodeEdge{
				ID:         r.id,
				Type:       r.entry.Type,
				Parent:     r.parent,
				Points:     points,
				EdgePoints: edgePoints,
			},
			Key:     r.entry.Points.MatchKey(),
			Created: created,
		})
	}

	for _, m := range mirrors {
		mirror, err := planMirror(m, w)
		if err != nil {
			plan.Errors = append(plan.Errors, err)
			continue
		}

		if mirror != nil {
			plan.Mirror = append(plan.Mirror, *mirror)
		}
	}

	for _, e := range f.Delete {
		parent := root

		// a mirror entry in a delete list names the node the way it was
		// mirrored, and matches the edge under its parent like any other entry
		if e.Mirror != "" {
			e.Points = data.Points{data.NewPointString(data.PointTypeDescription, "", e.Mirror)}
		}

		if e.Parent != "" {
			found, err := w.findByKey(e.Parent)
			if err != nil {
				plan.Errors = append(plan.Errors, fmt.Errorf("delete %v: %w", describe(e), err))
				continue
			}

			parent = found
		}

		existing, err := w.match(e, parent)
		if err != nil {
			plan.Errors = append(plan.Errors, fmt.Errorf("delete: %w", err))
			continue
		}

		if existing == nil {
			// already gone, which is what the file asked for
			continue
		}

		plan.Delete = append(plan.Delete, ApplyDelete{
			ID:     existing.ID,
			Parent: existing.Parent,
			Key:    describe(e),
			Type:   existing.Type,
		})
	}

	return plan
}

// planMirror works out what a mirror: entry does: nothing when the edge is
// already there and its edge points agree, an edge point update when they
// differ, and a new mirror edge otherwise. The source edge is the node's
// primary edge when it has one, so that MirrorNode marks the new edge the way
// the UI would.
func planMirror(m mirrorEntry, w *working) (*ApplyMirror, error) {
	e := m.entry

	id, err := w.findByKey(e.Mirror)
	if err != nil {
		return nil, fmt.Errorf("mirror %v: %w", e.Mirror, err)
	}

	edges := w.edges(id)
	node := edges[0]

	if node.Type != e.Type {
		return nil, fmt.Errorf("mirror %v: %q is a %v node, and the file mirrors it as a %v node",
			e.Mirror, e.Mirror, node.Type, e.Type)
	}

	if id == m.parent {
		return nil, fmt.Errorf("mirror %v: a node cannot be mirrored under itself", e.Mirror)
	}

	parentKey := describeID(m.parent, w)

	// the role of the edge is decided by the node, as it is in the UI, so a
	// role in the file is not carried over
	edgePoints := clearEdgeRole(e.EdgePoints)

	if existing := w.edge(id, m.parent); existing != nil {
		edgePoints = changedPoints(edgePoints, existing.EdgePoints)

		if len(edgePoints) == 0 {
			return nil, nil
		}

		return &ApplyMirror{
			ID:         id,
			Type:       node.Type,
			Key:        e.Mirror,
			Parent:     m.parent,
			ParentKey:  parentKey,
			EdgePoints: edgePoints,
		}, nil
	}

	source := edges[0]

	for _, n := range edges {
		if n.EdgeRole() == data.EdgeRolePrimary {
			source = n
			break
		}
	}

	// so that a second entry mirroring the same node under the same parent
	// finds the edge rather than making another
	w.add(data.NodeEdge{
		ID:         id,
		Type:       node.Type,
		Parent:     m.parent,
		Points:     node.Points,
		EdgePoints: edgePoints,
	})

	return &ApplyMirror{
		ID:         id,
		Type:       node.Type,
		Key:        e.Mirror,
		Source:     source.Parent,
		Parent:     m.parent,
		ParentKey:  parentKey,
		EdgePoints: edgePoints,
		Created:    true,
	}, nil
}

// describeID names a node for a plan, by its match key when it has one.
func describeID(id string, w *working) string {
	for _, n := range w.nodes {
		if n.ID != id {
			continue
		}

		if key := n.Points.MatchKey(); key != "" {
			return key
		}

		return "the " + n.Type + " node"
	}

	return id
}

// refTypes are the point types that name another node: a rule's target, a
// function's inputs and outputs (one point per name), a dashboard widget's
// bindings (one point per prop), and a user's home dashboard. A file writes
// them as the description of the node they point at, and an export writes them
// back the same way.
var refTypes = map[string]bool{
	data.PointTypeNodeID:        true,
	data.PointTypeInputNode:     true,
	data.PointTypeOutputNode:    true,
	data.PointTypeBindNode:      true,
	data.PointTypeHomeDashboard: true,
}

// isSelfRef reports whether a reference is the word a function uses for
// itself, which is never the description of a node
func isSelfRef(p data.Point) bool {
	return p.Type == data.PointTypeOutputNode && p.Txt() == data.PointValueSelf
}

// resolveRefs rewrites reference points, which name the node they point at by
// its description, into that node's ID. Resolution happens once the whole file
// has been walked, so a reference may name a node the file creates further
// down, or one that another file created.
func resolveRefs(points data.Points, w *working) (data.Points, error) {
	if len(points) == 0 {
		return nil, nil
	}

	out := make(data.Points, len(points))
	copy(out, points)

	for i, p := range out {
		if !refTypes[p.Type] || isSelfRef(p) {
			continue
		}

		key := p.Txt()

		if key == "" || w.hasID(key) {
			// nothing to resolve, or it already names a node in this tree
			continue
		}

		id, err := w.findByKey(key)
		if err != nil {
			return nil, fmt.Errorf("%v: %w", p.Type, err)
		}

		out[i].PutString(id)
	}

	return out, nil
}

// changedPoints returns the points that differ from what a node already holds.
// Values are compared by what they mean rather than by their stored bytes, so
// that an integer and a float of the same value are not a change and a file
// does not fight a client that writes its points with PutInt.
//
// A point with no value at all is ignored here: it says nothing to assert, and
// treating it as "clear this" would wipe a value the file never mentioned.
func changedPoints(points, existing data.Points) data.Points {
	var out data.Points

	for _, p := range points {
		if empty(p) {
			continue
		}

		e, ok := existing.Find(p.Type, p.Key)
		if ok && data.SameValue(e, p) {
			continue
		}

		out = append(out, p)
	}

	return out
}

// empty reports whether a point carries no value.
func empty(p data.Point) bool {
	return p.DataType == data.PointDataTypeUnknown && len(p.Data) == 0
}
