<script lang="ts">
	// Recording is the section of a node editor for its recording policy:
	// a box for the node's default and one for each point type it names, each
	// with what is stored now and which node decides it.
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
		samplePolicy,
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
	// types without a box here that a node above names
	const inherited = $derived(
		policiesInEffect(ctx.node, above).filter((e) => e.type !== "0" && !named.includes(e.type))
	)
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

{#snippet policy(key: string)}
	{@const uses = usesSettings(ctx.node, key)}
	{@const isDefault = key === "0"}
	{@const title = isDefault ? "Default for samples" : key}
	<div class="policy" role="group" aria-label="Policy: {title}">
		<div class="title">
			<span>{title}</span>
			{#if !isDefault}
				<IconButton
					label="Remove the policy for {key}"
					onclick={() => {
						remove(key)
					}}><X size={18} /></IconButton
				>
			{/if}
		</div>
		<SelectInput
			type={PointType.RecordPolicy}
			{key}
			label="Policy"
			options={isDefault ? defaultPolicies : recordPolicies}
			emptyLabel={isDefault ? "inherited" : "not set"}
		/>
		{#if uses.period}
			<NumberInput type={PointType.RecordPeriod} {key} label="Period (s)" />
		{/if}
		{#if uses.minChange}
			<NumberInput type={PointType.RecordMinChange} {key} label="Smallest change" />
		{/if}
		<Indent>
			<span class="effect"
				>Stores {describePolicy(samplePolicy(ctx.node, above, key), ctx.node.id)}</span
			>
		</Indent>
	</div>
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
			{#if failed}
				<p class="error">The nodes above could not be read, so an inherited policy is not shown.</p>
			{/if}
			<p class="hint">
				Samples are values a client reports, such as a temperature. Settings are always stored; to
				limit one, add a policy for its point type.
			</p>
			{@render policy("0")}
			{#each named as type (type)}
				{@render policy(type)}
			{/each}
			{#if inherited.length > 0}
				<ul>
					{#each inherited as e (e.type)}
						<li>{e.type}: stores {describePolicy(e.policy, ctx.node.id)}</li>
					{/each}
				</ul>
			{/if}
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
		gap: 10px;
		padding-top: 6px;
	}

	.policy {
		display: flex;
		flex-direction: column;
		gap: 6px;
		padding: 6px 10px 10px;
		border: 1px solid var(--border);
		border-radius: 4px;
	}

	.title {
		display: flex;
		align-items: center;
		justify-content: space-between;
		/* as tall with the remove button as without */
		min-height: 28px;
		font-weight: 600;
	}

	.effect,
	.hint,
	ul {
		color: var(--muted);
	}

	.hint {
		margin: 0;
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
