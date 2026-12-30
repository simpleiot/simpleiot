import { describe, expect, test } from "vitest"
import type { Node } from "#lib/siot/node.ts"
import { getText, newText, newValue, updatePoints, type Point } from "#lib/siot/point.ts"
import * as m from "./model.ts"

const node = (points: Point[]): Node => ({
	id: "f",
	type: "function",
	parent: "p",
	points,
	edgePoints: [],
})
const time = "2026-12-30T00:00:00.000Z"

describe("function inputs and outputs", () => {
	const f = node([
		newText("inputNode", "temps", "n1"),
		newText("inputKey", "temps", "*"),
		newValue("inputValue", "target", 70),
		newText("outputNode", "temps", "self"),
		newText("outputNode", "total", "n2"),
		newText("units", "total", "h"),
		newValue("total", "0", 12.5),
		newValue("temps", "cpu", 40),
		newValue("temps", "gpu", 50.12345),
	])
	const edit = (points: Point[]) => node(updatePoints(f.points, points))

	test("lists names", () => {
		expect(m.inputNames(f)).toEqual(["target", "temps"])
		expect(m.outputNames(f)).toEqual(["temps", "total"])
		expect(m.pickTypes(f)).toEqual(["temps", "total", "inputValue"])
	})

	test("renames an input with all of its points, and leaves the output", () => {
		const r = edit(m.renameInput(f, "temps", "zones", time))
		expect(m.inputNames(r)).toEqual(["target", "zones"])
		expect(getText(r.points, "inputKey", "zones")).toBe("*")
		expect(m.outputNames(r)).toEqual(["temps", "total"])
	})

	test("renames an output with its value", () => {
		const r = edit(m.renameOutput(f, "total", "hours", time))
		expect(m.outputNames(r)).toEqual(["hours", "temps"])
		expect(m.outputText(r, "hours")).toBe("12.5 h")
		expect(m.outputText(r, "total")).toBe("")
	})

	test("removes, and adds again", () => {
		const gone = edit(m.removeInput(f, "temps", time))
		expect(m.inputNames(gone)).toEqual(["target"])
		expect(m.outputText(gone, "temps")).toBe("cpu: 40, gpu: 50.123")
		const back = node(updatePoints(gone.points, m.addInput("temps", time)))
		expect(m.inputNames(back)).toEqual(["target", "temps"])
		expect(m.outputNames(edit(m.removeOutput(f, "temps", time)))).toEqual(["total"])
	})

	test("changes between a node and a value", () => {
		const v = edit(m.setKind(f, "temps", true, time))
		expect(m.isValue(v, "temps")).toBe(true)
		expect(getText(v.points, "inputKey", "temps")).toBe("")
		const n = node(updatePoints(v.points, m.setKind(v, "temps", false, time)))
		expect(m.isValue(n, "temps")).toBe(false)
		expect(m.inputNames(n)).toEqual(["target", "temps"])
	})

	test("shows a time as a date", () => {
		const t = node([newValue("outputTime", "at", 1), newValue("at", "0", Date.parse(time) * 1e6)])
		expect(m.outputText(t, "at")).toBe(new Date(time).toLocaleString())
	})

	test("says which options are set", () => {
		expect(m.optionsText(f, "total")).toBe("Options")
		const o = node([newValue("outputInitial", "total", 0), newValue("outputRepeat", "total", 1)])
		expect(m.optionsText(o, "total")).toBe("Options: starts at 0, sent on every run")
	})

	test("checks names", () => {
		expect(m.checkName("over_since", [])).toBe("")
		expect(m.checkName("a", ["a"])).toMatch("already")
		for (const n of ["", "2x", "a b", "a.b"]) {
			expect(m.checkName(n, [])).not.toBe("")
		}
	})
})
