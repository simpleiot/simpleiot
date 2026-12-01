import { SvelteMap } from "svelte/reactivity"

// PathStore is the part of the tree store BoundPaths needs.
export interface PathStore {
	resolvePath(from: string, path: string): Promise<string | undefined>
	readonly pathsVersion: number
}

// BoundPaths holds the nodes a dashboard's relative bindings resolve to,
// for the widgets to read. A path that does not resolve is tried again
// each time the store's pathsVersion moves, which it does when the tree
// changes where such a path stopped and after a reconnect, so a binding
// to a node made after the page loaded fills in without a reload.
export class BoundPaths {
	#ids = new SvelteMap<string, string>()
	// tried is the pathsVersion each path was last looked up at
	#tried = new Map<string, number>()

	constructor(private readonly store: PathStore) {}

	// update looks up the paths not yet resolved from a parent. Call it
	// from an effect, which then reruns as answers arrive and as
	// pathsVersion moves.
	update(from: string, paths: Iterable<string>) {
		const version = this.store.pathsVersion
		for (const p of paths) {
			const k = `${from}|${p}`
			if (this.#ids.has(k) || (this.#tried.get(k) ?? -1) >= version) {
				continue
			}
			this.#tried.set(k, version)
			void this.store.resolvePath(from, p).then((id) => {
				if (id !== undefined) {
					this.#ids.set(k, id)
				}
			})
		}
	}

	// get is the node a path from a parent resolved to, if it has.
	get(from: string, path: string): string | undefined {
		return this.#ids.get(`${from}|${path}`)
	}
}
