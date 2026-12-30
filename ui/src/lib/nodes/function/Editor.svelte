<script lang="ts">
	import SquareFunctionIcon from "@lucide/svelte/icons/square-function"
	import NodeEditor from "#lib/components/NodeEditor.svelte"
	import CheckboxInput from "#lib/inputs/CheckboxInput.svelte"
	import CodeInput from "#lib/inputs/CodeInput.svelte"
	import KeyValueInput from "#lib/inputs/KeyValueInput.svelte"
	import Label from "#lib/inputs/Label.svelte"
	import NumberInput from "#lib/inputs/NumberInput.svelte"
	import TextInput from "#lib/inputs/TextInput.svelte"
	import type { Node } from "#lib/siot/node.ts"
	import { getBool, getText } from "#lib/siot/point.ts"
	import { PointType, PointValue } from "#lib/siot/schema.ts"
	import { registry } from "../index.ts"
	import type { EditorProps } from "../types.ts"
	import AddName from "./AddName.svelte"
	import Box from "./Box.svelte"
	import {
		addInput,
		addOutput,
		inputNames,
		isValue,
		optionsText,
		outputNames,
		outputText,
		removeInput,
		removeOutput,
		renameInput,
		renameOutput,
		setKind,
	} from "./model.ts"
	import PointRef from "./PointRef.svelte"
	import ValueInput from "./ValueInput.svelte"

	let props: EditorProps = $props()

	const id = $props.id()
	const node = $derived(props.node)
	const error = $derived(getText(node.points, PointType.Error))
	const disabled = $derived(getBool(node.points, PointType.Disabled))
	const inputs = $derived(inputNames(node))
	const outputs = $derived(outputNames(node))
	const time = $derived(new Date(props.now).toISOString())
</script>

<NodeEditor
	{props}
	icon={SquareFunctionIcon}
	tone={disabled ? "muted" : error !== "" ? "error" : undefined}
>
	<TextInput type={PointType.Description} label="Description" />
	{#if error !== ""}
		<div class="error" role="alert">{error}</div>
	{/if}

	<h4>Inputs</h4>
	{#each inputs as name (name)}
		<Box
			what="Input"
			{name}
			taken={inputs}
			onRename={(to: string) => {
				props.onEditPoints(renameInput(node, name, to, time))
			}}
			onRemove={() => {
				props.onEditPoints(removeInput(node, name, time))
			}}
		>
			<Label label="From" id="{id}-{name}">
				<select
					id="{id}-{name}"
					value={isValue(node, name) ? "value" : "node"}
					onchange={(e) => {
						props.onEditPoints(setKind(node, name, e.currentTarget.value === "value", time))
					}}
				>
					<option value="node">a node</option>
					<option value="value">a value</option>
				</select>
			</Label>
			{#if isValue(node, name)}
				<ValueInput type={PointType.InputValue} key={name} label="Value" />
			{:else}
				<PointRef
					{props}
					{name}
					nodeType={PointType.InputNode}
					pointType={PointType.InputType}
					keyType={PointType.InputKey}
					label="Node"
					allKeys
					pointTypes={(n: Node) => registry.pointTypes(n)}
				/>
				<NumberInput type={PointType.InputMaxAge} key={name} label="Oldest value (s)" />
				<CheckboxInput type={PointType.InputOptional} key={name} label="Optional" />
			{/if}
		</Box>
	{/each}
	<AddName
		what="input"
		taken={inputs}
		onAdd={(name: string) => {
			props.onEditPoints(addInput(name, time))
		}}
	/>

	<h4>Script</h4>
	<CodeInput type={PointType.Script} />
	<NumberInput type={PointType.Period} label="Period (s)" />
	<NumberInput type={PointType.MinInterval} label="Shortest interval (s)" />

	<h4>Outputs</h4>
	{#each outputs as name (name)}
		<Box
			what="Output"
			{name}
			value={outputText(node, name)}
			taken={outputs}
			onRename={(to: string) => {
				props.onEditPoints(renameOutput(node, name, to, time))
			}}
			onRemove={() => {
				props.onEditPoints(removeOutput(node, name, time))
			}}
		>
			<PointRef
				{props}
				{name}
				nodeType={PointType.OutputNode}
				pointType={PointType.OutputType}
				keyType={PointType.OutputKey}
				label="Also send to"
				none={PointValue.Self}
				custom
				pointTypes={(n: Node) => registry.pointTypes(n)}
			/>
			<TextInput type={PointType.Units} key={name} label="Units" />
			<details>
				<summary>{optionsText(node, name)}</summary>
				<div class="options">
					<ValueInput type={PointType.OutputInitial} key={name} label="Initial value" />
					<CheckboxInput type={PointType.OutputSetting} key={name} label="Store every change" />
					<CheckboxInput type={PointType.OutputRepeat} key={name} label="Send on every run" />
					<CheckboxInput type={PointType.OutputTime} key={name} label="Holds a time" />
				</div>
			</details>
		</Box>
	{/each}
	<AddName
		what="output"
		taken={outputs}
		onAdd={(name: string) => {
			props.onEditPoints(addOutput(name, time))
		}}
	/>

	<CheckboxInput type={PointType.Disabled} label="Disabled" />
	<KeyValueInput type={PointType.Tag} label="Tags" buttonLabel="Add Tag" />
</NodeEditor>

<style>
	h4 {
		margin: 8px 0 0;
	}

	summary {
		cursor: pointer;
		color: var(--muted);
	}

	.options {
		display: flex;
		flex-direction: column;
		gap: 6px;
		padding-top: 6px;
	}

	.error {
		color: var(--red);
	}

	select {
		padding: 6px 8px;
		font: inherit;
		color: var(--fg);
		background: var(--input-bg);
		border: 1px solid var(--border);
		border-radius: 4px;
	}
</style>
