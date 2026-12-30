<script lang="ts">
	import NodeEditor from "#lib/components/NodeEditor.svelte"
	import CheckboxInput from "#lib/inputs/CheckboxInput.svelte"
	import KeyValueInput from "#lib/inputs/KeyValueInput.svelte"
	import ListInput from "#lib/inputs/ListInput.svelte"
	import NodeRefInput from "#lib/inputs/NodeRefInput.svelte"
	import NumberInput from "#lib/inputs/NumberInput.svelte"
	import SelectInput from "#lib/inputs/SelectInput.svelte"
	import TextInput from "#lib/inputs/TextInput.svelte"
	import { pointKeys, pointTypes, type Node } from "#lib/siot/node.ts"
	import { getBool, getText } from "#lib/siot/point.ts"
	import { PointType } from "#lib/siot/schema.ts"
	import type { EditorProps } from "../types.ts"
	import CableIcon from "@lucide/svelte/icons/cable"

	let props: EditorProps = $props()

	const points = $derived(props.node.points)
	const error = $derived(getText(points, PointType.Error))
	const disabled = $derived(getBool(points, PointType.Disabled))
	// with an expression, the link calculates a value from its input nodes
	const calculates = $derived(getText(points, PointType.Expression).trim() !== "")
	const nodeId = $derived(getText(points, PointType.NodeID))
	const pointType = $derived(getText(points, PointType.PointType))

	// the source node, from the page or fetched, for its point types and keys
	let resolved = $state<{ id: string; node: Node | undefined } | null>(null)
	const onPage = $derived(nodeId === "" ? undefined : props.findNode(nodeId))
	$effect(() => {
		const id = nodeId
		if (id === "" || onPage || resolved?.id === id) {
			return
		}
		void props.resolveNode(id).then((node) => {
			resolved = { id, node }
		})
	})
	const source = $derived(onPage ?? (resolved?.id === nodeId ? resolved.node : undefined))
</script>

<NodeEditor {props} icon={CableIcon} tone={disabled ? "muted" : error !== "" ? "error" : undefined}>
	<TextInput type={PointType.Description} label="Description" />
	<TextInput
		type={PointType.Expression}
		label="Expression"
		placeholder="blank to copy points, or such as max(a, b)"
	/>
	{#if calculates}
		<NumberInput type={PointType.MinInterval} label="Shortest interval (s)" />
	{:else}
		<NodeRefInput
			type={PointType.NodeID}
			label="Source Node"
			search={props.searchNodes}
			resolve={props.resolveNode}
			findNode={props.findNode}
			suggest={props.copy}
		/>
		<SelectInput
			type={PointType.PointType}
			label="Point Type"
			options={[[PointType.Value, "value"]]}
			extra={source ? pointTypes(source) : []}
		/>
		<ListInput
			type={PointType.PointKey}
			label="Point Keys (none for all)"
			buttonLabel="Add key"
			suggestions={source ? pointKeys(source, pointType) : []}
		/>
	{/if}
	<NodeRefInput
		type={PointType.DestNodeID}
		label="Destination Node"
		search={props.searchNodes}
		resolve={props.resolveNode}
		findNode={props.findNode}
		suggest={props.copy}
	/>
	<TextInput
		type={PointType.DestPointType}
		label="Destination Type"
		placeholder={calculates ? "" : "same as source"}
	/>
	<TextInput
		type={PointType.DestPointKey}
		label="Destination Key"
		placeholder={calculates ? "" : "same as source"}
	/>
	<CheckboxInput type={PointType.SendOnStart} label="Send current values on start" />
	<CheckboxInput type={PointType.Disabled} label="Disabled" />
	<KeyValueInput type={PointType.Tag} label="Tags" buttonLabel="Add Tag" />
	<div class="error-text">{error}</div>
</NodeEditor>

<style>
	.error-text {
		color: var(--red);
	}
</style>
