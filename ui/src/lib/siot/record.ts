// The recording policy of a node: which of its points the store keeps. The
// store decides (store/record.go); this works out the same answer to show
// where a node's policy comes from.

import { description, edgeRole, isTombstone, pointTypes, type Node } from "./node.ts"
import { get, getText, type Point } from "./point.ts"
import { PointType } from "./schema.ts"

// recordDefaultPeriod is the period in seconds of a policy that sets none
const recordDefaultPeriod = 60

// builtIn is the policy for samples when no node sets one
const builtIn: RecordPolicy = { policy: "slope", period: 600, minChange: 0 }

// recordPolicies are the values recordPolicy takes, with their labels
export const recordPolicies = [
	["all", "store all"],
	["none", "store none"],
	["period", "one per period"],
	["change", "changes"],
	["slope", "steps, peaks, and valleys"],
	["sample", "sample (use default or inherited)"],
] as const

export interface RecordPolicy {
	policy: string
	period: number
	minChange: number
	// from is the node that sets the policy, and unset for the built-in one
	from?: Node
}

function live(points: readonly Point[], type: string, key: string): Point | undefined {
	const p = get(points, type, key)
	return p && p.tombstone % 2 === 0 ? p : undefined
}

// setsRate leaves out "sample", which only says what a type is, and values
// the store does not know
const setsRate = (policy: string) =>
	policy !== "sample" && recordPolicies.some(([value]) => value === policy)

// policyAt reads the policy a node sets under a key, which is a point type or
// "0" for the default.
function policyAt(node: Node, key: string, type: string): RecordPolicy | undefined {
	const policy = live(node.points, PointType.RecordPolicy, key)?.text ?? ""
	if (!setsRate(policy)) {
		return undefined
	}
	const setting = (name: string) =>
		(live(node.points, name, type) ?? live(node.points, name, "0"))?.value ?? 0
	const period = setting(PointType.RecordPeriod)
	return {
		policy,
		period: period > 0 ? Math.max(period, 1) : recordDefaultPeriod,
		minChange: setting(PointType.RecordMinChange),
		from: node,
	}
}

// ancestorLevels fetches the nodes above a node, nearest first, following the
// edges that say where it lives. edgesOf returns a node once for each of its
// parents. The search ends at the root of the instance the node belongs to,
// which isInstance tells from its type, or where the user's access does.
export async function ancestorLevels(
	node: Node,
	edgesOf: (id: string) => Promise<Node[]>,
	isInstance: (type: string) => boolean
): Promise<Node[][]> {
	const levels: Node[][] = []
	const seen = new Set([node.id])
	let level = [node]
	while (level.length > 0) {
		const next: Node[] = []
		for (const n of level) {
			if (isInstance(n.type)) {
				continue
			}
			for (const edge of await edgesOf(n.id)) {
				if (isTombstone(edge) || edgeRole(edge) === "mirror" || seen.has(edge.parent)) {
					continue
				}
				seen.add(edge.parent)
				const up = edge.parent === "root" ? undefined : (await edgesOf(edge.parent))[0]
				if (up) {
					next.push(up)
				}
			}
		}
		if (next.length > 0) {
			levels.push(next.sort((a, b) => (a.id < b.id ? -1 : 1)))
		}
		level = next
	}
	return levels
}

// samplePolicy is the policy for the samples of a type, or with type "0" for
// those of any type not named.
export function samplePolicy(
	node: Node,
	above: readonly (readonly Node[])[],
	type: string
): RecordPolicy {
	for (const level of [[node], ...above]) {
		for (const n of level) {
			const p = policyAt(n, type, type) ?? policyAt(n, "0", type)
			if (p) {
				return p
			}
		}
	}
	return builtIn
}

const same = (a: RecordPolicy, b: RecordPolicy) =>
	a.policy === b.policy &&
	a.period === b.period &&
	a.minChange === b.minChange &&
	a.from?.id === b.from?.id

// recordTypes lists the point types of a node a policy can name, leaving out
// the policy points themselves.
export function recordTypes(node: Node): string[] {
	const own: string[] = [PointType.RecordPolicy, PointType.RecordPeriod, PointType.RecordMinChange]
	return pointTypes(node).filter((t) => !own.includes(t))
}

// policiesInEffect lists the policy for samples in general, under type "0",
// then each of the node's point types that has a different one.
export function policiesInEffect(
	node: Node,
	above: readonly (readonly Node[])[]
): { type: string; policy: RecordPolicy }[] {
	const general = samplePolicy(node, above, "0")
	return [
		{ type: "0", policy: general },
		...recordTypes(node)
			.map((type) => ({ type, policy: samplePolicy(node, above, type) }))
			.filter(({ policy }) => !same(policy, general)),
	]
}

// describePolicy says what a policy stores and, unless it is set on the node
// shown, where it comes from.
export function describePolicy(p: RecordPolicy, id: string): string {
	const every = `one every ${String(p.period)} s`
	const what =
		{
			all: "every point",
			none: "nothing",
			period: every,
			change:
				(p.minChange > 0 ? `changes of ${String(p.minChange)} or more` : "any change") +
				`, and ${every}`,
			slope: `steps, peaks, and valleys, and ${every}`,
		}[p.policy] ?? p.policy
	if (!p.from) {
		return `${what} (built-in default)`
	}
	return p.from.id === id ? what : `${what} (from ${description(p.from) || p.from.id})`
}

// ownPolicyTypes lists the point types a node names a policy for.
export function ownPolicyTypes(node: Node): string[] {
	return node.points
		.filter((p) => p.type === PointType.RecordPolicy && p.key !== "0" && p.tombstone % 2 === 0)
		.map((p) => p.key)
		.sort()
}

// usesSettings reports whether a node's own policy under a key has a period
// and a smallest change to set.
export function usesSettings(node: Node, key: string): { period: boolean; minChange: boolean } {
	const policy = getText(node.points, PointType.RecordPolicy, key)
	return {
		period: policy === "period" || policy === "change" || policy === "slope",
		minChange: policy === "change" || policy === "slope",
	}
}
