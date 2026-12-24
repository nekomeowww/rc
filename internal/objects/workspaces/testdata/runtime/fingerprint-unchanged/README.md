# fingerprint-unchanged

The Workspace matches `runc-default` and recorded the fingerprint that
`runc-default` resolves to. The action is `Keep`. The case pins fingerprint
stability: if the fingerprint of an unchanged plan changes, this case turns
into an Outdated replacement and its `plan.yaml` shows it.
