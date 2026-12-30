import SquareFunctionIcon from "@lucide/svelte/icons/square-function"
import { NodeType } from "#lib/siot/schema.ts"
import { defineNodeType } from "../registry.ts"
import Editor from "./Editor.svelte"
import { pickTypes } from "./model.ts"

export default defineNodeType({
	type: NodeType.Function,
	label: "Function",
	icon: SquareFunctionIcon,
	parents: [NodeType.Device, NodeType.Group],
	sortKey: "E1",
	editor: Editor,
	widget: "value",
	pointTypes: pickTypes,
})
