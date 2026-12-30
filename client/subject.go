package client

import (
	"fmt"
	"strings"
)

// create subject strings for various types of messages

// OriginHeader is the NATS message header carrying the root node ID of
// the instance a point originated from. The store sets it when
// re-broadcasting points delivered by a replica stream; a store
// receiving a message tagged with a remote origin merges it into its
// caches and fans it out, but never persists it — the replica stream is
// the persistent copy (single-writer streams, see ADR-7).
const OriginHeader = "Siot-Origin"

// RecordPolicyHeader is the NATS message header a sender uses to say how a
// point is to be stored: data.PointValueRecordSample for a reading, which
// follows the recording policy of its node, or data.PointValueRecordAll or
// data.PointValueRecordNone to decide for this point whatever the policy is.
// A point without it is a setting, and is stored unless the node has a
// policy for its type. See docs/ref/store.md.
const RecordPolicyHeader = "Siot-Record-Policy"

// HistoryStreamName is the name of the stream that keeps the history of a
// boundary and origin pair. Stream names cannot hold dots, so an underscore
// separates the two IDs, which never hold one.
func HistoryStreamName(boundary, origin string) string {
	return "inst_" + boundary + "_" + origin
}

// StateStreamName is the name of the stream that keeps the current value of
// each subject of a boundary and origin pair: the newest message of each
// subject in its history stream, copied there by the NATS server.
func StateStreamName(boundary, origin string) string {
	return "state_" + boundary + "_" + origin
}

// StateSubject turns a storage subject (inst.<boundary>.<origin>.<rest>)
// into the subject its copy has in the state stream.
func StateSubject(storageSubject string) string {
	return "state" + strings.TrimPrefix(storageSubject, "inst")
}

// StorageSubject turns a state stream subject back into the storage subject
// it was copied from.
func StorageSubject(stateSubject string) string {
	return "inst" + strings.TrimPrefix(stateSubject, "state")
}

// SubjectNodePoint constructs a NATS subject for a single node point
func SubjectNodePoint(nodeID, typ, key string) string {
	return fmt.Sprintf("p.%v.%v.%v", nodeID, typ, key)
}

// SubjectNodePoints constructs a NATS subject for node points (without type/key)
func SubjectNodePoints(nodeID string) string {
	return fmt.Sprintf("p.%v", nodeID)
}

// SubjectEdgePoint constructs a NATS subject for a single edge point
func SubjectEdgePoint(nodeID, parentID, typ, key string) string {
	return fmt.Sprintf("ep.%v.%v.%v.%v", nodeID, parentID, typ, key)
}

// SubjectEdgePoints constructs a NATS subject for edge points (without type/key)
func SubjectEdgePoints(nodeID, parentID string) string {
	return fmt.Sprintf("ep.%v.%v", nodeID, parentID)
}

// SubjectNodeAllPoints provides subject for all points for any node
func SubjectNodeAllPoints() string {
	return "p.>"
}

// SubjectEdgeAllPoints provides subject for all edge points for any node
func SubjectEdgeAllPoints() string {
	return "ep.*.*"
}

// SubjectNodeHRPoints constructs a NATS subject for high rate node points
func SubjectNodeHRPoints(nodeID string) string {
	return fmt.Sprintf("phr.%v", nodeID)
}

// Destination indicates the destination for generated points, including the
// point type and key
type Destination struct {
	// NodeID indicating the destination for points; if not specified, the point
	// destination is determined by the Parent field
	NodeID string `point:"nodeID"`
	// Parent is set if points should be sent to the parent node; otherwise,
	// points are send to the origin node.
	Parent bool `point:"parent"`
	// HighRate indicates that points should be sent over the phrup NATS
	// subject. If set, points are never sent to the origin node; rather, it is
	// implied that points will be sent to the NodeID (if set) or the parent
	// node.
	HighRate bool `point:"highRate"`
	// PointType indicates the point type for generated points
	PointType string `point:"pointType"`
	// PointKey indicates the point key for generated points
	PointKey string `point:"pointKey"`
}

// Subject returns the NATS subject on which points for this Destination shall
// be published
func (sd Destination) Subject(originID string, parentID string) string {
	if sd.HighRate {
		// HighRate implies Parent
		destID := parentID
		if sd.NodeID != "" {
			destID = sd.NodeID
		}
		return fmt.Sprintf("phrup.%v.%v", destID, originID)
	}
	destID := originID
	if sd.NodeID != "" {
		destID = sd.NodeID
	} else if sd.Parent {
		destID = parentID
	}
	return SubjectNodePoints(destID)
}
