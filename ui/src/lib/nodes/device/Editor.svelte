<script lang="ts">
	import NodeEditor from "#lib/components/NodeEditor.svelte"
	import Value from "#lib/inputs/Value.svelte"
	import CheckboxInput from "#lib/inputs/CheckboxInput.svelte"
	import KeyValueInput from "#lib/inputs/KeyValueInput.svelte"
	import NumberInput from "#lib/inputs/NumberInput.svelte"
	import { description, onlineStatus } from "#lib/siot/node.ts"
	import {
		epoch,
		filterDeleted,
		get,
		getBool,
		getLatest,
		newText,
		sorted,
	} from "#lib/siot/point.ts"
	import { PointType } from "#lib/siot/schema.ts"
	import { durationString } from "#lib/util/duration.ts"
	import { toDateTimeString } from "#lib/util/iso8601.ts"
	import type { EditorProps } from "../types.ts"
	import { filterSpecialPoints, renderPoint2 } from "#lib/siot/point.ts"
	import PointTable from "#lib/components/PointTable.svelte"
	import HardDriveIcon from "@lucide/svelte/icons/hard-drive"
	import Cloud from "@lucide/svelte/icons/cloud"
	import CloudOff from "@lucide/svelte/icons/cloud-off"

	let props: EditorProps = $props()

	// an upstream sets online when the device connects or drops. The point
	// replicates down to the device, where it describes the device itself
	// as seen from the upstream, so the root does not show it.
	const root = $derived(props.node.parent === "root")
	const online = $derived(root ? undefined : get(props.node.points, PointType.Online))
	const status = $derived(root ? "" : onlineStatus(props.node.points, props.now))

	const latestPointTime = $derived(getLatest(props.node.points)?.time ?? epoch)

	function version(type: string, label: string): string {
		const p = get(props.node.points, type)
		return p ? label + ": " + p.text : ""
	}

	const versionHW = $derived(version(PointType.VersionHW, "HW"))
	const versionOS = $derived(version(PointType.VersionOS, "OS"))
	const versionApp = $derived(version(PointType.VersionApp, "App"))

	// the server writes storeHealth on its own root when the store's state
	// changes; it replicates upstream when the store can still write it
	const storeHealth = $derived(get(props.node.points, PointType.StoreHealth)?.text ?? "")

	// how long the store keeps history: the configured age, or the shorter
	// one it set when it was short of space; 0 is no limit
	const storeAge = $derived.by(() => {
		const age = get(props.node.points, PointType.StoreAge)
		if (!age) return ""
		return age.value > 0 ? durationString(age.value * 1000) : "no limit"
	})

	// startTime formats a start-up time in seconds: milliseconds under one
	// second, which is most starts, and seconds above it
	function startTime(seconds: number): string {
		if (seconds < 1) return `${Math.round(seconds * 1000)} ms`
		return seconds.toFixed(1) + " s"
	}

	// how long the last start took: NATS opening the store, then the store
	// loading current values
	const storeStart = $derived.by(() => {
		const parts: string[] = []
		const nats = get(props.node.points, PointType.StoreStartNats)
		if (nats) parts.push("NATS " + startTime(nats.value))
		const load = get(props.node.points, PointType.StoreStartLoad)
		if (load) parts.push("load " + startTime(load.value))
		return parts.join(", ")
	})

	const storeMetrics = $derived(getBool(props.node.points, PointType.StoreMetrics))

	// metricNats* points left over from before store metrics were optional
	// are not updated while store metrics are off, so they are hidden
	const shown = $derived(
		filterSpecialPoints(filterDeleted(sorted(props.node.points))).filter(
			(p) =>
				p.type !== PointType.Tag &&
				p.type !== PointType.Online &&
				(storeMetrics || !p.type.startsWith("metricNats"))
		)
	)

	function oninput(e: Event & { currentTarget: HTMLInputElement }) {
		props.onEditPoints([
			newText(PointType.Description, "0", e.currentTarget.value, new Date(props.now).toISOString()),
		])
	}
</script>

<NodeEditor {props} icon={HardDriveIcon} description="">
	{#snippet header()}
		{#if online?.value === 0}
			<CloudOff size={20} />
		{:else if online?.value === 1}
			<Cloud size={20} />
		{/if}
		<input
			type="text"
			value={description(props.node)}
			placeholder="node description"
			aria-label="node description"
			{oninput}
		/>
	{/snippet}
	{#if status !== ""}
		<Value label="Status">{status}</Value>
	{/if}
	{#if storeHealth !== ""}
		<Value label="Store">{storeHealth}</Value>
	{/if}
	{#if storeAge !== ""}
		<Value label="History kept">{storeAge}</Value>
	{/if}
	{#if storeStart !== ""}
		<Value label="Store start">{storeStart}</Value>
	{/if}
	{#if shown.length > 0}
		<PointTable rows={shown.map(renderPoint2)} label="Point" collapsible />
	{/if}
	<!-- the store metrics are what keep this node's points current -->
	{#if storeMetrics}
		<Value label="Last update">{toDateTimeString(latestPointTime)}</Value>
		<Value label="Since update">{durationString(props.now - Date.parse(latestPointTime))}</Value>
	{/if}
	{#if versionHW !== "" || versionOS !== "" || versionApp !== ""}
		<Value label="Version">{[versionHW, versionOS, versionApp].join(" ").trim()}</Value>
	{/if}
	<KeyValueInput type={PointType.Tag} label="Tags" buttonLabel="Add Tag" />
	<CheckboxInput type={PointType.StoreMetrics} label="Store metrics" />
	{#if storeMetrics}
		<NumberInput type={PointType.StoreMetricsPeriod} label="Metrics period (s)" />
	{/if}
</NodeEditor>
