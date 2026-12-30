// The inputs and outputs of a function. Each is a group of points keyed by its
// name, so adding, renaming, or removing one edits the group together. An
// output's name is also the type of the points that hold its value.

import { pointTypes, type Node } from "#lib/siot/node.ts"
import {
	blankMagicValue,
	get,
	newText,
	newTombstone,
	newValue,
	type Point,
} from "#lib/siot/point.ts"
import { PointType, PointValue } from "#lib/siot/schema.ts"

const inputNodeTypes: readonly string[] = [
	PointType.InputNode,
	PointType.InputType,
	PointType.InputKey,
	PointType.InputMaxAge,
	PointType.InputOptional,
]

const inputTypes: readonly string[] = [...inputNodeTypes, PointType.InputValue]

const outputTypes: readonly string[] = [
	PointType.OutputNode,
	PointType.OutputType,
	PointType.OutputKey,
	PointType.OutputInitial,
	PointType.OutputSetting,
	PointType.OutputRepeat,
	PointType.OutputTime,
	PointType.Units,
]

const live = (p: Point) => p.tombstone % 2 === 0

function names(node: Node, types: readonly string[]): string[] {
	const keys = node.points.filter((p) => live(p) && types.includes(p.type)).map((p) => p.key)
	return [...new Set(keys)].sort()
}

export const inputNames = (node: Node) => names(node, [PointType.InputNode, PointType.InputValue])

export const outputNames = (node: Node) => names(node, [PointType.OutputNode])

// isValue reports whether an input is a value entered on the function
export function isValue(node: Node, name: string): boolean {
	const p = get(node.points, PointType.InputNode, name)
	return !p || !live(p)
}

// pickTypes lists the points of a function worth reading or writing from
// elsewhere: its outputs, and its entered values
export function pickTypes(node: Node): string[] {
	const values = pointTypes(node).filter((t) => t === PointType.InputValue)
	return [...outputNames(node), ...values]
}

// checkName says why a name cannot be used, or returns "". The server knows the
// rest of the rules and reports them in the function's error.
export function checkName(name: string, taken: readonly string[]): string {
	if (!/^[A-Za-z_][A-Za-z0-9_]*$/.test(name)) {
		return "A name has letters, digits, and underscores, and does not start with a digit."
	}
	return taken.includes(name) ? `${name} is already used.` : ""
}

export function addInput(name: string, time: string): Point[] {
	return [newText(PointType.InputNode, name, "", time)]
}

export function addOutput(name: string, time: string): Point[] {
	return [newText(PointType.OutputNode, name, PointValue.Self, time)]
}

// setKind changes an input between a node and an entered value, dropping the
// settings of the other kind
export function setKind(node: Node, name: string, value: boolean, time: string): Point[] {
	if (value === isValue(node, name)) {
		return []
	}
	return value
		? [
				...removeAll(node, (p) => p.key === name && inputNodeTypes.includes(p.type), time),
				newValue(PointType.InputValue, name, 0, time),
			]
		: [newTombstone(PointType.InputValue, name, time), ...addInput(name, time)]
}

function removeAll(node: Node, match: (p: Point) => boolean, time: string): Point[] {
	return node.points
		.filter((p) => live(p) && match(p))
		.map((p) => newTombstone(p.type, p.key, time))
}

const inputPoint = (name: string) => (p: Point) => p.key === name && inputTypes.includes(p.type)

const outputPoint = (name: string) => (p: Point) =>
	p.type === name || (p.key === name && outputTypes.includes(p.type))

export const removeInput = (node: Node, name: string, time: string) =>
	removeAll(node, inputPoint(name), time)

export const removeOutput = (node: Node, name: string, time: string) =>
	removeAll(node, outputPoint(name), time)

export function renameInput(node: Node, from: string, to: string, time: string): Point[] {
	return node.points
		.filter((p) => live(p) && inputPoint(from)(p))
		.flatMap((p) => [newTombstone(p.type, p.key, time), { ...p, key: to, time, tombstone: 0 }])
}

// renameOutput carries the output's value along, so a total continues under
// its new name
export function renameOutput(node: Node, from: string, to: string, time: string): Point[] {
	return node.points
		.filter((p) => live(p) && outputPoint(from)(p))
		.flatMap((p) => [
			newTombstone(p.type, p.key, time),
			{ ...p, ...(p.type === from ? { type: to } : { key: to }), time, tombstone: 0 },
		])
}

// outputText shows the current value of an output, "" when it has none
export function outputText(node: Node, name: string): string {
	const units = get(node.points, PointType.Units, name)
	const unit = units && live(units) && units.text !== "" ? ` ${units.text}` : ""
	const isTime = get(node.points, PointType.OutputTime, name)
	const show = (p: Point) => {
		if (p.text !== "") {
			return p.text
		}
		if (isTime && live(isTime) && isTime.value === 1) {
			return new Date(p.value / 1e6).toLocaleString()
		}
		return String(Math.round(p.value * 1000) / 1000) + unit
	}
	const points = node.points.filter((p) => live(p) && p.type === name)
	const only = points[0]
	if (points.length === 1 && only?.key === "0") {
		return show(only)
	}
	return points
		.sort((a, b) => (a.key < b.key ? -1 : 1))
		.map((p) => `${p.key}: ${show(p)}`)
		.join(", ")
}

// optionsText names the options set for an output, to show while they are folded
export function optionsText(node: Node, name: string): string {
	const point = (type: string) => {
		const p = get(node.points, type, name)
		return p && live(p) ? p : undefined
	}
	const initial = point(PointType.OutputInitial)
	const start = initial && (initial.text !== "" ? initial.text : String(initial.value))
	const set = [
		...(start && initial.text !== blankMagicValue ? [`starts at ${start}`] : []),
		...(point(PointType.OutputSetting)?.value === 1 ? ["every change is stored"] : []),
		...(point(PointType.OutputRepeat)?.value === 1 ? ["sent on every run"] : []),
		...(point(PointType.OutputTime)?.value === 1 ? ["holds a time"] : []),
	]
	return set.length > 0 ? `Options: ${set.join(", ")}` : "Options"
}
