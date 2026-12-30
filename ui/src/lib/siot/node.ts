// Nodes as the client reads them, ported from the Elm UI's Api/Node.elm.
// The per-type knowledge (labels, where a type may be added, which parent
// owns it) lives in the node type registry, not here.

import { get, getBool, getText, type Point } from "./point.ts"
import { PointType } from "./schema.ts"
import { durationString } from "../util/duration.ts"
import { toDateTimeString } from "../util/iso8601.ts"

// Node is a node reached through one of its edges: points are the node's
// own and edgePoints those of the edge to parent.
export interface Node {
	id: string
	type: string
	parent: string
	points: Point[]
	edgePoints: Point[]
}

// EdgeRole is what an edge means for the node below it. A node that owns
// something outside the tree (a bus, a line, a socket) has one primary edge
// that runs its client, and any number of mirror edges that display it and
// run nothing. A node with no primary location, such as a user, has edges
// with no role.
export type EdgeRole = "none" | "primary" | "mirror"

// edgeRole reads the role of the edge a node was reached through. An edge
// carrying both points reads as a mirror, matching the backend.
export function edgeRole(node: Node): EdgeRole {
	if (getBool(node.edgePoints, PointType.Mirror)) {
		return "mirror"
	}
	if (getBool(node.edgePoints, PointType.Primary)) {
		return "primary"
	}
	return "none"
}

export function description(node: Node): string {
	return getText(node.points, PointType.Description)
}

// pointTypes lists the types of a node's live points, for choosing one.
export function pointTypes(node: Node): string[] {
	return [...new Set(node.points.filter((p) => p.tombstone % 2 === 0).map((p) => p.type))].sort()
}

// pointKeys lists the keys a node's live points of one type carry.
export function pointKeys(node: Node, type: string): string[] {
	return [
		...new Set(
			node.points.filter((p) => p.tombstone % 2 === 0 && p.type === type).map((p) => p.key)
		),
	].sort()
}

// isTombstone is set when the edge to the parent is deleted.
export function isTombstone(node: Node): boolean {
	return getBool(node.edgePoints, PointType.Tombstone)
}

// NodeStatus is how a node is doing, from the points most node types share,
// for a glance at the tree without opening each node.
export type NodeStatus = "ok" | "disabled" | "error" | "offline"

// nodeStatus reads a node's status. A disabled node is only disabled, since
// its error or connection state no longer matters.
export function nodeStatus(node: Node): NodeStatus {
	if (getBool(node.points, PointType.Disabled)) {
		return "disabled"
	}
	if (getText(node.points, PointType.Error) !== "") {
		return "error"
	}
	// the root's online point is the upstream's view of this instance
	if (
		getBool(node.points, PointType.Offline) ||
		(node.parent !== "root" && get(node.points, PointType.Online)?.value === 0)
	) {
		return "offline"
	}
	return "ok"
}

// onlineStatus describes a node's online point, such as "Online since
// 2026-10-29T16:00:58 (5m ago)", or is empty when the node has none. The
// point is written when the connection comes up or drops, so its time is
// when that happened.
export function onlineStatus(points: readonly Point[], now: number): string {
	const p = get(points, PointType.Online)
	if (p === undefined) {
		return ""
	}
	return (
		(p.value === 1 ? "Online" : "Offline") +
		` since ${toDateTimeString(p.time)}` +
		` (${durationString(now - Date.parse(p.time))} ago)`
	)
}
