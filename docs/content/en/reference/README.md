# Reference

Schema, flag, value, and metadata specifications for the current rc release. Field, CLI, Helm value, and metadata tables are generated directly from source.

For workflows, see the [Guide](../guide/get-started/README.md); for cluster configuration, see [Configuration](../configuration/README.md).

<Cards>

<Card icon="i-lucide-file-code" title="Custom Resources" link="crds/README.md">

All 16 rc custom resource kinds: API group, scope, spec/status schemas, conditions, samples, and Go types.

</Card>

<Card icon="i-lucide-square-terminal" title="Command Line" link="cli/README.md">

Generated command and flag trees for `rcctl`, `rc-manager`, and `rc-kube`.

</Card>

<Card icon="i-lucide-ship-wheel" title="Helm Values" link="helm-values.md">

All `charts/rc/values.yaml` keys with types, defaults, and descriptions.

</Card>

<Card icon="i-lucide-sliders-horizontal" title="Manager Configuration" link="manager-config.md">

Every `rc-manager-config` field with type, default, CLI flag or env var, and behavior.

</Card>

<Card icon="i-lucide-tags" title="Labels & Annotations" link="labels-and-annotations.md">

Every label and annotation read or written by rc, generated from `apis/metadata/`.

</Card>

<Card icon="i-lucide-layers" title="EnvSpec" link="envspec.md">

Complete `envspec/v1` schema: platform, base image, system layers, overlays, userSpace, runtime, and values.

</Card>

</Cards>

> [!NOTE]
> All rc APIs are `v1alpha1` and may change between releases.

## See also {#see-also}

- [Security](../guide/operate/security/README.md)
- [Terms and Concepts](../../../TERMS_AND_CONCEPTS.md)
