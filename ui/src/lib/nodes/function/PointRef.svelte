<script lang="ts">
	// PointRef picks a node, then a point type and key, offered from what the
	// node has. The three points are keyed by the name of an input or output.
	import NodeRefInput from "#lib/inputs/NodeRefInput.svelte"
	import SelectInput from "#lib/inputs/SelectInput.svelte"
	import TextInput from "#lib/inputs/TextInput.svelte"
	import { pointKeys, type Node } from "#lib/siot/node.ts"
	import { getText } from "#lib/siot/point.ts"
	import { PointType, PointValue } from "#lib/siot/schema.ts"
	import type { EditorProps } from "../types.ts"

	let {
		props,
		name,
		nodeType,
		pointType,
		keyType,
		label,
		none = "",
		custom = false,
		allKeys = false,
		pointTypes,
	}: {
		props: EditorProps
		name: string
		// nodeType, pointType, and keyType are the points that are edited
		nodeType: string
		pointType: string
		keyType: string
		label: string
		none?: string
		// custom allows a point type the node does not have yet
		custom?: boolean
		// allKeys offers every key as a set
		allKeys?: boolean
		pointTypes: (node: Node) => string[]
	} = $props()

	const nodeId = $derived(getText(props.node.points, nodeType, name))
	const chosen = $derived(nodeId !== none && nodeId !== "")

	let resolved = $state<{ id: string; node: Node | undefined } | null>(null)
	const onPage = $derived(chosen ? props.findNode(nodeId) : undefined)
	$effect(() => {
		const id = nodeId
		if (!chosen || onPage || resolved?.id === id) {
			return
		}
		void props.resolveNode(id).then((node) => {
			resolved = { id, node }
		})
	})
	const node = $derived(onPage ?? (resolved?.id === nodeId ? resolved.node : undefined))
	const types = $derived(node ? pointTypes(node) : [])
	const keys = $derived(
		node ? pointKeys(node, getText(props.node.points, pointType, name) || PointType.Value) : []
	)
</script>

<NodeRefInput
	type={nodeType}
	key={name}
	{label}
	{none}
	search={props.searchNodes}
	resolve={props.resolveNode}
	findNode={props.findNode}
	suggest={props.copy}
/>
{#if chosen}
	{#if custom}
		<TextInput
			type={pointType}
			key={name}
			label="Point Type"
			placeholder="value"
			suggestions={types}
		/>
	{:else}
		<SelectInput
			type={pointType}
			key={name}
			label="Point Type"
			options={[]}
			extra={types}
			emptyLabel="value"
		/>
	{/if}
	<TextInput
		type={keyType}
		key={name}
		label="Point Key"
		placeholder={allKeys ? "0, or * for every key" : "0"}
		suggestions={allKeys ? [PointValue.AllKeys, ...keys] : keys}
	/>
{/if}
