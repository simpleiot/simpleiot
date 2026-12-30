import VariableIcon from "@lucide/svelte/icons/variable"
import { NodeType } from "#lib/siot/schema.ts"
import { defineNodeType } from "../registry.ts"
import Editor from "./Editor.svelte"

export default defineNodeType({
	type: NodeType.PointLinkInput,
	label: "Input",
	icon: VariableIcon,
	parents: [NodeType.PointLink],
	ownedBy: NodeType.PointLink,
	sortKey: "A",
	editor: Editor,
})
