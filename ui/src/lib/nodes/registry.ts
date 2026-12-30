// The node type registry. Each node type is a directory under
// src/lib/nodes holding its editor and an index.ts that exports a
// descriptor made with defineNodeType; index.ts in this directory collects
// them. The tree page and store ask the registry and name no types.

import type { Component } from "svelte"
import { pointTypes, type Node } from "#lib/siot/node.ts"
import type { EditorProps } from "./types.ts"

export type Icon = Component<{ size?: number | string }>

export interface NodeTypeDescriptor {
	type: string
	// label names the type in the add list and the raw view
	label: string
	icon: Icon
	// parents are the node types it may be added under
	parents: readonly string[]
	// hasChildren is set for types that take child nodes
	hasChildren?: boolean
	// isInstance is set for the type at the root of an instance's own tree
	isInstance?: boolean
	// ownedBy is the parent type the node must live under to work; it may
	// only be mirrored elsewhere
	ownedBy?: string
	// sortKey orders siblings of different types; the type name otherwise
	sortKey?: string
	editor?: Component<EditorProps>
	// widget names the dashboard widget that shows a node of this type
	// when a widget's component is "auto"
	widget?: string
	// writeType is the point type a node of this type accepts a new value
	// on, when it does: the value itself for a variable, a set request for
	// an output. A dashboard widget bound to such a node is a control.
	writeType?: string
	// pointTypes lists the point types worth picking from a node of this
	// type, for one whose own settings would hide them; all of its types
	// otherwise
	pointTypes?: (node: Node) => string[]
}

export function defineNodeType(d: NodeTypeDescriptor): NodeTypeDescriptor {
	return d
}

export interface Registry {
	all: readonly NodeTypeDescriptor[]
	get(type: string): NodeTypeDescriptor | undefined
	editorFor(type: string): Component<EditorProps> | undefined
	// addableUnder lists the types that may be added under a parent type,
	// in sort order
	addableUnder(parentType: string): NodeTypeDescriptor[]
	hasChildren(type: string): boolean
	ownerOf(type: string): string | undefined
	sortKey(type: string): string
	// pointTypes lists the point types to offer when a node is picked
	pointTypes(node: Node): string[]
}

export function createRegistry(descriptors: readonly NodeTypeDescriptor[]): Registry {
	const byType = new Map(descriptors.map((d) => [d.type, d]))
	const sortKey = (type: string) => byType.get(type)?.sortKey ?? type
	const all = descriptors
		.slice()
		.sort((a, b) => cmp(sortKey(a.type), sortKey(b.type)) || cmp(a.label, b.label))
	return {
		all,
		get: (type) => byType.get(type),
		editorFor: (type) => byType.get(type)?.editor,
		addableUnder: (parentType) => all.filter((d) => d.parents.includes(parentType)),
		hasChildren: (type) => byType.get(type)?.hasChildren ?? false,
		ownerOf: (type) => byType.get(type)?.ownedBy,
		sortKey,
		pointTypes: (node) => byType.get(node.type)?.pointTypes?.(node) ?? pointTypes(node),
	}
}

const cmp = (a: string, b: string) => (a < b ? -1 : a > b ? 1 : 0)
