<script lang="ts">
	// Box groups the settings of one input or output under its name, which
	// can be changed.
	import type { Snippet } from "svelte"
	import X from "@lucide/svelte/icons/x"
	import IconButton from "#lib/components/IconButton.svelte"
	import Label from "#lib/inputs/Label.svelte"
	import { checkName } from "./model.ts"

	let {
		what,
		name,
		taken,
		value = "",
		onRename,
		onRemove,
		children,
	}: {
		what: string
		name: string
		// taken are the names in use
		taken: readonly string[]
		// value is shown beside the name
		value?: string
		onRename: (to: string) => void
		onRemove: () => void
		children: Snippet
	} = $props()

	const id = $props.id()
	let problem = $state("")

	function onchange(e: Event & { currentTarget: HTMLInputElement }) {
		const to = e.currentTarget.value.trim()
		problem = to === name ? "" : checkName(to, taken)
		if (to !== name && problem === "") {
			onRename(to)
		}
	}
</script>

<div class="box" role="group" aria-label="{what} {name}">
	<div class="title">
		<span><strong>{name}</strong> <span class="value">{value}</span></span>
		<IconButton label="Remove {what.toLowerCase()} {name}" onclick={onRemove}
			><X size={18} /></IconButton
		>
	</div>
	<Label label="Name" {id}>
		<input {id} type="text" value={name} {onchange} />
		{#if problem !== ""}<span class="problem">{problem}</span>{/if}
	</Label>
	{@render children()}
</div>

<style>
	.box {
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
	}

	.value {
		padding-left: 8px;
		color: var(--muted);
		overflow-wrap: anywhere;
	}

	.problem {
		color: var(--red);
	}
</style>
