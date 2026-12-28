import { reactive } from 'vue'

/** The selected label of each named `<VariantTabs>` group, shared by every group on the page. */
export const sharedSelections = reactive<Record<string, string | undefined>>({})
