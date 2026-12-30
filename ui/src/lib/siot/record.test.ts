import { describe, expect, it } from "vitest"
import type { Node } from "./node.ts"
import { newText, newValue, type Point } from "./point.ts"
import {
	ancestorLevels,
	customPolicies,
	describePolicy,
	fieldModeLeft,
	ownPolicyTypes,
	policiesInEffect,
	samplePolicy,
} from "./record.ts"
import { PointType } from "./schema.ts"

const policy = (type: string, value: string) => newText(PointType.RecordPolicy, type, value)
const period = (type: string, value: number) => newValue(PointType.RecordPeriod, type, value)

const node = (
	id: string,
	parent: string,
	points: Point[] = [],
	edgePoints: Point[] = []
): Node => ({
	id,
	type: "t",
	parent,
	points,
	edgePoints,
})

const edgesOf = (nodes: Node[]) => (id: string) => Promise.resolve(nodes.filter((n) => n.id === id))

describe("ancestorLevels", () => {
	it("follows live edges that are not mirrors, up to the instance's root", async () => {
		const dev = { ...node("dev", "cloud"), type: "instance" }
		const n = node("n", "b")
		const nodes = [
			n,
			node("n", "a"),
			node("n", "m", [], [newValue(PointType.Mirror, "0", 1)]),
			node("n", "x", [], [newValue(PointType.Tombstone, "0", 1)]),
			node("a", "dev"),
			node("b", "dev"),
			node("m", "dev"),
			node("x", "dev"),
			dev,
			node("cloud", "root"),
		]
		const levels = await ancestorLevels(n, edgesOf(nodes), (type) => type === "instance")
		expect(levels.map((l) => l.map((x) => x.id))).toEqual([["a", "b"], ["dev"]])
	})
})

describe("samplePolicy", () => {
	it("takes the nearest policy, a named type before the default", () => {
		const n = node("n", "g", [policy("temp", "sample")])
		const g = node("g", "r", [policy("0", "period"), policy("temp", "none"), period("0", 10)])
		const r = node("r", "root", [policy("volts", "change")])
		expect(samplePolicy(n, [[g], [r]], "temp").policy).toBe("none")
		expect(samplePolicy(n, [[g], [r]], "volts")).toMatchObject({ policy: "period", period: 10 })
	})

	it("falls back to the built-in policy", () => {
		const n = node("n", "g", [policy("temp", "sample")])
		expect(samplePolicy(n, [], "temp")).toEqual({ policy: "slope", period: 600, minChange: 0 })
		expect(describePolicy(samplePolicy(n, [], "temp"), "n")).toBe(
			"the shape (steps, peaks, bends), and one every 600 s (built-in default)"
		)
	})

	it("defaults the period and ignores unknown values", () => {
		expect(samplePolicy(node("n", "r", [policy("0", "change")]), [], "0").period).toBe(60)
		expect(samplePolicy(node("n", "r", [policy("0", "bogus")]), [], "0").from).toBeUndefined()
	})
})

it("policiesInEffect lists the default, and the types that differ", () => {
	const n = node("n", "g", [newValue("temp", "0", 1), newValue("fan", "0", 1)])
	const g = node("g", "r", [
		newText(PointType.Description, "0", "Pumps"),
		policy("0", "period"),
		policy("temp", "none"),
	])
	const got = policiesInEffect(n, [[g]])
	expect(got.map((e) => [e.type, describePolicy(e.policy, "n")])).toEqual([
		["0", "the average of every 60 s (from Pumps)"],
		["temp", "nothing (from Pumps)"],
	])
	expect(ownPolicyTypes(g)).toEqual(["temp"])
})

it("fieldModeLeft counts down from 15 minutes", () => {
	const start = Date.parse("2026-01-01T00:00:00Z")
	const at = (value: number, min: number) =>
		fieldModeLeft(
			node("n", "g", [newValue(PointType.FieldMode, "0", value, new Date(start).toISOString())]),
			start + min * 60_000
		)
	expect([at(1, 0), at(1, 0.5), at(1, 14.5), at(1, 15), at(1, 60)]).toEqual([15, 15, 1, 0, 0])
	// a clock behind the one that turned it on
	expect(at(1, -30)).toBe(15)
	expect(at(0, 1)).toBe(0)
	expect(fieldModeLeft(node("n", "g"), start)).toBe(0)
})

it("customPolicies lists what the node sets itself", () => {
	expect(customPolicies(node("n", "g"))).toEqual([])
	// a policy set back to inherited, and one removed
	const removed = { ...policy("volts", "all"), tombstone: 1 }
	expect(customPolicies(node("n", "g", [policy("0", ""), removed]))).toEqual([])
	expect(customPolicies(node("n", "g", [policy("temp", "change"), policy("0", "all")]))).toEqual([
		"Default: store all",
		"temp: changes",
	])
})

it("describePolicy says that period averages", () => {
	const n = node("n", "g")
	expect(describePolicy({ policy: "period", period: 60, minChange: 0, from: n }, "n")).toBe(
		"the average of every 60 s"
	)
})
