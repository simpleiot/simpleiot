<script lang="ts">
	// Recording is the section of a node editor for its recording policy:
	// what is stored now and which node decides it, then the policies the
	// node itself sets.
	import X from "@lucide/svelte/icons/x"
	import Button from "#lib/inputs/Button.svelte"
	import Indent from "#lib/inputs/Indent.svelte"
	import NumberInput from "#lib/inputs/NumberInput.svelte"
	import SelectInput from "#lib/inputs/SelectInput.svelte"
	import { editTime, inputContext } from "#lib/inputs/context.ts"
	import type { Node } from "#lib/siot/node.ts"
	import { get, newTombstone, newText } from "#lib/siot/point.ts"
	import {
		customPolicies,
		defaultPolicies,
		describePolicy,
		ownPolicyTypes,
		policiesInEffect,
		recordPolicies,
		recordTypes,
		usesSettings,
	} from "#lib/siot/record.ts"
	import { PointType } from "#lib/siot/schema.ts"
	import IconButton from "./IconButton.svelte"

	let { nodesAbove }: { nodesAbove: (node: Node) => Promise<Node[][]> } = $props()

	const ctx = inputContext()
	const listId = $props.id()

	let open = $state(false)
	let above = $state.raw<Node[][]>([])
	let failed = $state(false)
	let newType = $state("")

	// the nodes above are read each time the section is opened
	async function load() {
		failed = false
		try {
			above = await nodesAbove(ctx.node)
		} catch {
			failed = true
		}
	}

	const custom = $derived(customPolicies(ctx.node).length > 0)
	const named = $derived(ownPolicyTypes(ctx.node))
	const inEffect = $derived(policiesInEffect(ctx.node, above))
	const suggestions = $derived(recordTypes(ctx.node).filter((t) => !named.includes(t)))

	function add() {
		const type = newType.trim()
		if (type !== "" && !named.includes(type)) {
			ctx.onEditPoints([newText(PointType.RecordPolicy, type, "all", editTime(ctx))])
		}
		newType = ""
	}

	function remove(type: string) {
		const names = [PointType.RecordPolicy, PointType.RecordPeriod, PointType.RecordMinChange]
		ctx.onEditPoints(
			names
				.filter((name) => get(ctx.node.points, name, type))
				.map((name) => newTombstone(name, type, editTime(ctx)))
		)
	}
</script>

{#snippet policy(key: string, label: string)}
	{@const uses = usesSettings(ctx.node, key)}
	<SelectInput
		type={PointType.RecordPolicy}
		{key}
		{label}
		options={key === "0" ? defaultPolicies : recordPolicies}
		emptyLabel={key === "0" ? "inherited" : "not set"}
	/>
	{#if uses.period}
		<NumberInput type={PointType.RecordPeriod} {key} label="Period (s)" />
	{/if}
	{#if uses.minChange}
		<NumberInput type={PointType.RecordMinChange} {key} label="Smallest change" />
	{/if}
{/snippet}

<details
	bind:open
	ontoggle={() => {
		if (open) {
			void load()
		}
	}}
>
	<summary class:custom>Recording</summary>
	{#if open}
		<div class="section">
			<Indent>
				<ul>
					{#each inEffect as e (e.type)}
						<li>
							{e.type === "0" ? "Samples" : e.type}: {describePolicy(e.policy, ctx.node.id)}
						</li>
					{/each}
				</ul>
				{#if failed}
					<p class="error">
						The nodes above could not be read, so an inherited policy is not shown.
					</p>
				{/if}
			</Indent>
			{@render policy("0", "Default")}
			{#each named as type (type)}
				{@render policy(type, type)}
				<Indent>
					<IconButton
						label="Remove the policy for {type}"
						onclick={() => {
							remove(type)
						}}><X size={20} /></IconButton
					>
				</Indent>
			{/each}
			<Indent>
				<div class="add">
					<input
						type="text"
						aria-label="Point type"
						placeholder="point type"
						list={listId}
						bind:value={newType}
					/>
					<datalist id={listId}>
						{#each suggestions as s (s)}
							<option value={s}></option>
						{/each}
					</datalist>
					<Button onclick={add}>Add policy</Button>
				</div>
			</Indent>
		</div>
	{/if}
</details>

<style>
	summary {
		cursor: pointer;
		color: var(--muted);
	}

	/* the node sets a policy of its own */
	.custom {
		color: var(--blue);
		font-weight: 600;
	}

	.section {
		display: flex;
		flex-direction: column;
		gap: 6px;
		padding-top: 6px;
	}

	ul {
		margin: 0;
		padding: 0;
		list-style: none;
	}

	.error {
		margin: 0;
		color: var(--red);
	}

	.add {
		display: flex;
		flex-wrap: wrap;
		align-items: center;
		gap: 10px;
	}
</style>
