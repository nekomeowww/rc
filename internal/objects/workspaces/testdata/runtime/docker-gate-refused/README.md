# docker-gate-refused

The Workspace enables Docker on the default runtime, whose preset provides
Docker only in the `UnsafePrivileged` mode. The manager config does not set
`docker.allowUnsafeDefaultRuntime`, the Feature Gate for that mode, so
resolution fails with reason `FeatureGateRefused` at `spec.docker`, and the
message names the gate. The resolver never picks a weaker mode instead.
