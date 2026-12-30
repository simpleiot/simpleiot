<script lang="ts">
	import NodeEditor from "#lib/components/NodeEditor.svelte"
	import NodeRefInput from "#lib/inputs/NodeRefInput.svelte"
	import NumberInput from "#lib/inputs/NumberInput.svelte"
	import SelectInput from "#lib/inputs/SelectInput.svelte"
	import TextInput from "#lib/inputs/TextInput.svelte"
	import { pointKeys, pointTypes, type Node } from "#lib/siot/node.ts"
	import { getText } from "#lib/siot/point.ts"
	import { PointType } from "#lib/siot/schema.ts"
	import type { EditorProps } from "../types.ts"
	import VariableIcon from "@lucide/svelte/icons/variable"

	let props: EditorProps = $props()

	const points = $derived(props.node.points)
	const name = $derived(getText(points, PointType.Name))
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

<NodeEditor {props} icon={VariableIcon} showDisabled={false}>
	{#snippet header()}<code>{name}</code>{/snippet}
	<TextInput type={PointType.Description} label="Description" />
	<TextInput type={PointType.Name} label="Name" placeholder="name in the expression" />
	<NodeRefInput
		type={PointType.NodeID}
		label="Node"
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
	<TextInput
		type={PointType.PointKey}
		label="Point Key"
		suggestions={source ? pointKeys(source, pointType) : []}
	/>
	<NumberInput type={PointType.MaxAge} label="Oldest value (s)" />
</NodeEditor>
