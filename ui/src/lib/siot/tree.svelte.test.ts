import { expect, test, vi } from "vitest"
import type { SiotConnection } from "simpleiot-js"
import type { Env } from "./connection.ts"
import type { Node } from "./node.ts"
import { getText, newText } from "./point.ts"
import { TreeStore } from "./tree.svelte.ts"

const group = (id: string, parent: string): Node => ({
	id,
	type: "group",
	parent,
	points: [newText("description", "0", id)],
	edgePoints: [],
})

// serve answers node requests from a list the way the server does: the
// nodes asked for, and depth more levels of their descendants.
function serve(nodes: Node[], parent: string, id: string, depth: number): Node[] {
	const below = (level: Node[], left: number): Node[] =>
		left < 0 || level.length === 0
			? []
			: [
					...level,
					...below(
						nodes.filter((n) => level.some((l) => l.id === n.parent)),
						left - 1
					),
				]
	return below(
		nodes.filter((n) => (parent === "all" ? n.id === id : n.parent === parent)),
		depth
	)
}

function env(nodes: Node[]): Env {
	const conn = {
		me: () => Promise.resolve({ userId: "u1", anchors: ["G"], nodes: [] }),
		closed: () => new Promise(() => undefined),
		close: () => Promise.resolve(),
		status: () => ({
			[Symbol.asyncIterator]: () => ({
				next: () => new Promise(() => undefined),
			}),
		}),
		subscribe: () => ({
			unsubscribe: () => undefined,
			[Symbol.asyncIterator]: () => ({
				next: () => new Promise(() => undefined),
			}),
		}),
		getNodes: (_anchor: string, parent: string, id: string, opts: { depth: number }) =>
			Promise.resolve(serve(nodes, parent, id, opts.depth)),
		// the server answers a search with the matches and their ancestors
		searchNodes: (anchor: string, query: string) => {
			const q = query.toLowerCase()
			const byId = new Map(nodes.map((n) => [n.id, n]))
			const out: Node[] = []
			for (const n of nodes) {
				if (n.id === anchor || !getText(n.points, "description").toLowerCase().includes(q)) {
					continue
				}
				out.push(n)
				for (let p = byId.get(n.parent); p && p.id !== anchor; p = byId.get(p.parent)) {
					out.push(p)
				}
			}
			return Promise.resolve(out)
		},
	} as unknown as SiotConnection
	return {
		connect: () => Promise.resolve(conn),
		isAuthError: () => false,
		hidden: () => false,
		onVisibilityChange: () => () => undefined,
		frame: (f) => {
			f()
		},
		setTimeout: () => 1,
		clearTimeout: () => undefined,
		warn: () => undefined,
		version: () => Promise.resolve("v1"),
		reload: () => undefined,
	}
}

test("expanding shows changes made below it while it was collapsed", async () => {
	const nodes = [
		group("G", "root"),
		group("a", "G"),
		group("b", "a"),
		group("c", "b"),
		group("d", "c"),
	]
	const store = new TreeStore(env(nodes))
	store.start("token", () => undefined)
	await vi.waitFor(() => {
		expect(store.ready).toBe(true)
	})
	for (const key of ["G/G", "G/G/a", "G/G/a/b", "G/G/a/b/c"]) {
		await store.expand(key)
	}
	await store.toggleChildren("G/G/a")

	// nothing below a is watched now, so this change arrives only by a fetch
	const d = nodes[4] as Node
	nodes[4] = { ...d, points: [newText("description", "0", "renamed")] }
	await store.toggleChildren("G/G/a")

	const shown = store.find("G/G/a/b/c/d")
	expect(getText(shown?.node.points ?? [], "description")).toBe("renamed")
	await store.stop()
})

test("searchNodes ranks server matches with their path, and resolveNode fetches by ID", async () => {
	const nodes = [
		group("G", "root"),
		group("A", "G"),
		{ ...group("p1", "A"), points: [newText("description", "0", "pump 1")] },
		{ ...group("s", "G"), points: [newText("description", "0", "sump pump")] },
	]
	const store = new TreeStore(env(nodes))
	store.start("t", () => undefined)
	await vi.waitFor(() => {
		expect(store.ready).toBe(true)
	})

	const m = await store.searchNodes("pump")
	expect(m.map((x) => [x.id, x.rank, x.path])).toEqual([
		["p1", 0, ["G", "A"]],
		["s", 1, ["G"]],
	])
	expect(await store.searchNodes("  ")).toEqual([])

	// G is on the page; p1 is not expanded, so it is fetched
	expect((await store.resolveNode("G"))?.id).toBe("G")
	expect(getText((await store.resolveNode("p1"))?.points ?? [], "description")).toBe("pump 1")
	expect(await store.resolveNode("missing")).toBeUndefined()
})

test("resolvePath follows type and description segments from a node", async () => {
	const nodes = [
		group("G", "root"),
		{ ...group("A", "G"), type: "device", points: [newText("description", "0", "Station A")] },
		{ ...group("p1", "A"), type: "modbusIo", points: [newText("description", "0", "pump1")] },
		{ ...group("v", "A"), type: "variable", points: [newText("description", "0", "pump1")] },
	]
	const store = new TreeStore(env(nodes))
	store.start("t", () => undefined)
	await vi.waitFor(() => {
		expect(store.ready).toBe(true)
	})
	expect(await store.resolvePath("G", "device/station a/modbusIo/PUMP1")).toBe("p1")
	expect(await store.resolvePath("A", "variable/pump1")).toBe("v")
	expect(await store.resolvePath("A", "modbusIo/pump2")).toBeUndefined()
	expect(await store.resolvePath("A", "bad")).toBeUndefined()
})

test("a path that stops short is retried once a child arrives where it stopped", async () => {
	const nodes = [
		group("G", "root"),
		{ ...group("A", "G"), type: "device", points: [newText("description", "0", "Station A")] },
	]
	// subscriptions the test can deliver to, by subject
	const subs = new Map<string, (m: unknown) => void>()
	const base = env(nodes)
	const e: Env = {
		...base,
		connect: async (...args: Parameters<Env["connect"]>) => {
			const conn = await base.connect(...args)
			conn.subscribe = ((subject: string) => {
				const queue: unknown[] = []
				let wake: (() => void) | null = null
				subs.set(subject, (m) => {
					queue.push(m)
					wake?.()
				})
				return {
					unsubscribe: () => subs.delete(subject),
					[Symbol.asyncIterator]: () => ({
						next: async () => {
							while (queue.length === 0) {
								await new Promise<void>((r) => (wake = r))
							}
							return { value: queue.shift(), done: false }
						},
					}),
				}
			}) as unknown as typeof conn.subscribe
			return conn
		},
	}
	const store = new TreeStore(e)
	store.start("t", () => undefined)
	await vi.waitFor(() => {
		expect(store.ready).toBe(true)
	})

	expect(await store.resolvePath("G", "device/station a/variable/v")).toBeUndefined()
	const version = store.pathsVersion
	await vi.waitFor(() => {
		expect(subs.has("up.G.*.A.*.*")).toBe(true)
	})

	// the variable is made, and its edge to A arrives
	const v = { ...group("v", "A"), type: "variable", points: [newText("description", "0", "v")] }
	nodes.push(v)
	subs.get("up.G.*.A.*.*")?.({ nodeId: "v", parentId: "A", points: [] })
	await vi.waitFor(() => {
		expect(store.pathsVersion).toBe(version + 1)
	})
	expect(await store.resolvePath("G", "device/station a/variable/v")).toBe("v")
	await store.stop()
})

test("the page reloads when the server comes back with a new version", async () => {
	let version = "v1"
	let reloads = 0
	const e: Env = {
		...env([group("G", "root")]),
		version: () => Promise.resolve(version),
		reload: () => {
			reloads++
		},
	}
	const store = new TreeStore(e)
	const ready = async () => {
		await vi.waitFor(() => {
			expect(store.ready).toBe(true)
		})
	}

	store.start("t", () => undefined)
	await ready()
	// the same version on a later connect leaves the page alone
	await store.stop()
	store.start("t", () => undefined)
	await ready()
	expect(reloads).toBe(0)

	version = "v2"
	await store.stop()
	store.start("t", () => undefined)
	await vi.waitFor(() => {
		expect(reloads).toBe(1)
	})
	await store.stop()
})
