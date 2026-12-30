import CableIcon from "@lucide/svelte/icons/cable"
import { NodeType } from "#lib/siot/schema.ts"
import { defineNodeType } from "../registry.ts"
import Editor from "./Editor.svelte"

export default defineNodeType({
	type: NodeType.PointLink,
	label: "Point Link",
	icon: CableIcon,
	parents: [NodeType.Device, NodeType.Group],
	hasChildren: true,
	sortKey: "E1",
	editor: Editor,
})
