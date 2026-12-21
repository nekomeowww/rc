# escape=`

# Derived Windows Codex Workspace runtime.
# Extends the verified Windows Workspace runner base with Codex CLI, pnpm, and
# Bun. Local full builds can target `codex`; CI builds `codex-base` only when
# tool versions change and appends `rc-kube.exe`/`rcctl.exe` on Linux.
ARG RUNNER_BASE_IMAGE=ghcr.io/nekomeowww/rc/runner-windows:latest

FROM ${RUNNER_BASE_IMAGE} AS codex-base

# renovate: datasource=npm depName=@openai/codex
ARG CODEX_VERSION=0.179.0
# renovate: datasource=npm depName=pnpm
ARG PNPM_VERSION=12.30.1
# renovate: datasource=npm depName=bun
ARG BUN_VERSION=1.4.5

USER ContainerAdministrator

SHELL ["powershell.exe", "-NoLogo", "-NoProfile", "-Command", `
    "$ErrorActionPreference = 'Stop'; $ProgressPreference = 'SilentlyContinue';"]

COPY assets/openai/ C:/rc/openai/

ENV PATH="C:\rc\openai\node_modules\.bin;${PATH}" `
    pnpm_config_store_dir="C:\tmp\cache\pnpm\store"

LABEL org.opencontainers.image.title="Windows Codex Workspace runtime" `
    org.opencontainers.image.version="${CODEX_VERSION}"

# Use the native Codex executable so process commands preserve their arguments.
# Batch shims require cmd.exe and cannot preserve arbitrary arguments safely.
RUN $codex = @(Get-ChildItem C:\rc\openai\node_modules\@openai -Recurse -Filter codex.exe); `
    if ($codex.Count -ne 1) { throw 'Expected one Windows Codex executable' }; `
    Copy-Item (Join-Path $codex[0].DirectoryName '*') C:\rc\bin -Recurse -Force; `
    $ripgrep = @(Get-ChildItem C:\rc\openai\node_modules\@openai -Recurse -Filter rg.exe); `
    if ($ripgrep.Count -eq 1) { Copy-Item $ripgrep[0].FullName C:\rc\bin\rg.exe }

USER ContainerUser

RUN if ((& codex.exe --version) -ne ('codex-cli ' + $env:CODEX_VERSION)) { throw 'Unexpected Codex version' }; `
    if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }; `
    if ((& pnpm.cmd --version) -ne $env:PNPM_VERSION) { throw 'Unexpected pnpm version' }; `
    if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }; `
    if ((& bun.cmd --version) -ne $env:BUN_VERSION) { throw 'Unexpected Bun version' }; `
    if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }

FROM codex-base AS codex

USER ContainerAdministrator
COPY assets/rc/ C:/rc/bin/
USER ContainerUser
