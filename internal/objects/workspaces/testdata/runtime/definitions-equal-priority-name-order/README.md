# definitions-equal-priority-name-order

Two RuntimeDefinitions, `alpha` and `beta`, select the Workspace at the same
highest priority. ADR 0016 applies exactly one definition, so a tie at the top
fails resolution with reason `RuntimeDefinitionTie`, and the message names
both definitions. No Pod is rendered.

Before ADR 0016 both applied in ascending `metadata.name` order, so `beta`
silently won.
