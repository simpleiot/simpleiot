package server

import (
	"testing"
	"time"

	"github.com/simpleiot/simpleiot/client"
	"github.com/simpleiot/simpleiot/data"
)

// TestStartTimes: after a start, the root node holds how long NATS took to
// open the store and how long the store took to load current values.
func TestStartTimes(t *testing.T) {
	nc, root, stop, err := TestServer()
	if err != nil {
		t.Fatal("Error starting test server: ", err)
	}
	defer stop()

	want := []string{data.PointTypeStoreStartNats, data.PointTypeStoreStartLoad}

	var missing []string
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		nodes, err := client.GetNodes(nc, "all", root.ID, "", false)
		if err != nil {
			t.Fatal("Error getting root node: ", err)
		}
		if len(nodes) != 1 {
			t.Fatalf("got %v root nodes, want 1", len(nodes))
		}

		missing = nil
		for _, typ := range want {
			v, ok := nodes[0].Points.Value(typ, "")
			if !ok {
				missing = append(missing, typ)
				continue
			}
			if v < 0 {
				t.Errorf("%v is %v, want a duration in seconds", typ, v)
			}
		}
		if len(missing) == 0 {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}

	t.Fatalf("root node has no %v after start", missing)
}
