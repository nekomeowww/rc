# legacy-docker-placement

NOTICE: pins current behavior; ADR 0016 changes it.

Docker is enabled and the manager config sets `docker.nodeSelector` and
`docker.tolerations`. No RuntimeDefinition sets placement, so today the
legacy Docker placement fills in the runtime Pod `nodeSelector` and
`tolerations` because the Workspace RuntimeClass equals
`docker.runtimeClass`.
