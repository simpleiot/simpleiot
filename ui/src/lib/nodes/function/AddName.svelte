<script lang="ts">
	// AddName adds an input or output under a name typed here.
	import Button from "#lib/inputs/Button.svelte"
	import { checkName } from "./model.ts"

	let {
		what,
		taken,
		onAdd,
	}: { what: string; taken: readonly string[]; onAdd: (name: string) => void } = $props()

	let name = $state("")
	let problem = $state("")

	function add() {
		problem = checkName(name.trim(), taken)
		if (problem === "") {
			onAdd(name.trim())
			name = ""
		}
	}
</script>

<div class="add">
	<input
		type="text"
		placeholder="name"
		aria-label="New {what} name"
		bind:value={name}
		onkeyup={(e) => {
			if (e.key === "Enter") {
				e.stopPropagation()
				add()
			}
		}}
	/>
	<Button onclick={add}>Add {what}</Button>
	{#if problem !== ""}<span class="problem">{problem}</span>{/if}
</div>

<style>
	.add {
		display: flex;
		flex-wrap: wrap;
		align-items: center;
		gap: 10px;
	}

	.problem {
		color: var(--red);
	}
</style>
