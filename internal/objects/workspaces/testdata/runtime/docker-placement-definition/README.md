# docker-placement-definition

Docker is enabled on the sysbox runtime. The Docker node pool placement
(`nodeSelector` and `tolerations`) is declared by a RuntimeDefinition that
selects `sysbox-*`, which is how ADR 0016 expresses it: a Runtime Definition
is the only source of placement. The rendered Pod has the same placement as
before.

Before ADR 0016 this case was `legacy-docker-placement`: the manager config
set `docker.nodeSelector` and `docker.tolerations`, and they filled the Pod
placement because the Workspace RuntimeClass equalled `docker.runtimeClass`.
Those manager config fields and the `--docker-node-selector` and
`--docker-tolerations` flags are removed.
