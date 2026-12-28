# Reference

This section lists the rc API objects, command line flags, Helm values, and metadata keys in table form. The field, flag, and value pages are generated from the source, so they list everything the current release accepts.

Use these pages to look up a field, a condition, or a label. For how to use the objects, start with the [Guide](../guide/get-started/README.md). For cluster-wide settings, see [Configuration](../configuration/README.md).

<Cards>

<Card icon="i-lucide-file-code" title="Custom Resources" link="crds/README.md">

Every rc custom resource kind: API group, scope, purpose, main spec fields, status conditions, sample manifests, and Go types files, with a generated field reference page for each kind.

</Card>

<Card icon="i-lucide-square-terminal" title="Command Line" link="cli/README.md">

Every command and flag of `rcctl`, `rc-manager`, and `rc-kube`, generated from their command trees.

</Card>

<Card icon="i-lucide-ship-wheel" title="Helm Values" link="helm-values.md">

Every key of the Helm chart's `values.yaml`, with its type, default, and description, generated from `charts/rc/values.yaml`.

</Card>

<Card icon="i-lucide-sliders-horizontal" title="Manager Configuration" link="manager-config.md">

Every field of the `rc-manager-config` document, with its type, default, matching flag or environment variable, and description.

</Card>

<Card icon="i-lucide-tags" title="Labels & Annotations" link="labels-and-annotations.md">

Every label and annotation that rc reads or writes, generated from `apis/metadata/`.

</Card>

<Card icon="i-lucide-layers" title="EnvSpec" link="envspec.md">

Every field of the EnvSpec file that describes an Environment: platform, base image, system packages, overlays, user space, runtime, and values.

</Card>

</Cards>

> [!NOTE]
> All rc APIs are `v1alpha1` and may change between releases.

## See also

- [Security](../guide/operate/security/README.md)
- [Terms and Concepts](../../../TERMS_AND_CONCEPTS.md)
