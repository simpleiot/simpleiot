<script lang="ts">
	// ValueInput edits a point that holds a number or text: what reads as a
	// number is stored as one.
	import { blankMagicValue, DataType, get } from "#lib/siot/point.ts"
	import { editTime, inputContext } from "#lib/inputs/context.ts"
	import Label from "#lib/inputs/Label.svelte"

	let { type, key, label }: { type: string; key: string; label: string } = $props()

	const ctx = inputContext()
	const id = $props.id()

	const value = $derived.by(() => {
		const p = get(ctx.node.points, type, key)
		if (!p || p.tombstone % 2 === 1 || p.text === blankMagicValue) {
			return ""
		}
		return p.text === "" && p.dataType !== DataType.String ? String(p.value) : p.text
	})

	function oninput(e: Event & { currentTarget: HTMLInputElement }) {
		// the text is kept while editing, so that "1." survives
		const text = e.currentTarget.value
		const n = Number(text)
		const number = text.trim() !== "" && Number.isFinite(n)
		ctx.onEditPoints([
			{
				type,
				key,
				time: editTime(ctx),
				dataType: number ? DataType.Float : DataType.String,
				value: number ? n : 0,
				text,
				tombstone: 0,
			},
		])
	}
</script>

<Label {label} {id} edited={ctx.edited(type, key)}>
	<input {id} type="text" {value} {oninput} />
</Label>
