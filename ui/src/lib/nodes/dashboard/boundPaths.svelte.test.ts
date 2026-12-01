import { expect, test, vi } from "vitest"
import { BoundPaths } from "./boundPaths.svelte.ts"

test("a path that did not resolve is looked up again when pathsVersion moves", async () => {
	const tree: { found?: string } = {}
	const store = {
		pathsVersion: 0,
		resolvePath: vi.fn(() => Promise.resolve(tree.found)),
	}
	const bound = new BoundPaths(store)

	bound.update("G", ["variable/v"])
	await Promise.resolve()
	expect(bound.get("G", "variable/v")).toBeUndefined()

	// nothing has changed, so it is not asked again
	bound.update("G", ["variable/v"])
	expect(store.resolvePath).toHaveBeenCalledTimes(1)

	tree.found = "v"
	store.pathsVersion++
	bound.update("G", ["variable/v"])
	await vi.waitFor(() => {
		expect(bound.get("G", "variable/v")).toBe("v")
	})

	// a path that resolved is kept
	store.pathsVersion++
	bound.update("G", ["variable/v"])
	expect(store.resolvePath).toHaveBeenCalledTimes(2)
})
