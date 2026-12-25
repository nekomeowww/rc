# escape=`

# Native Windows Workspace runtime and development tools.
# Assets are prepared on Windows; no credentials or application source belong here.
# Visual Studio's managed build tools require the .NET Framework base rather
# than bare Server Core. This remains a Windows Server Core LTSC 2025 image.
ARG WINDOWS_IMAGE=mcr.microsoft.com/dotnet/framework/runtime:4.8.1-windowsservercore-ltsc2025

FROM ${WINDOWS_IMAGE} AS runner-base

USER ContainerAdministrator

SHELL ["powershell.exe", "-NoLogo", "-NoProfile", "-Command", `
    "$ErrorActionPreference = 'Stop'; $ProgressPreference = 'SilentlyContinue';"]

COPY assets/node/ C:/rc/node/
COPY assets/git/ C:/rc/git/
COPY assets/fonts/ C:/rc/fonts/
COPY assets/python-amd64.exe C:/rc/python-amd64.exe
COPY assets/cmake-x64.msi C:/rc/cmake-x64.msi
COPY assets/vs_buildtools.exe C:/rc/vs_buildtools.exe
COPY assets/vs-layout/ C:/rc/vs-layout/
COPY assets/vc_redist.x64.exe C:/rc/vc_redist.x64.exe
COPY install-tools.ps1 C:/rc/

RUN powershell.exe -NoProfile -File C:\rc\install-tools.ps1

COPY entrypoint.ps1 register-fonts.ps1 verify-toolchain.ps1 C:/rc/
RUN & C:\rc\register-fonts.ps1 -Install

ENV APPDATA="C:\home\agent\AppData\Roaming" `
    HOME="C:\home\agent" `
    LOCALAPPDATA="C:\home\agent\AppData\Local" `
    NODE_GYP_FORCE_PYTHON="C:\Python3\python.exe" `
    npm_config_msvs_version="2022" `
    npm_config_python="C:\Python3\python.exe" `
    PATH="C:\rc\bin;C:\rc\node;C:\rc\git\cmd;C:\Python3;C:\Program Files\CMake\bin;C:\Windows\system32;C:\Windows;C:\Windows\System32\WindowsPowerShell\v1.0" `
    USERPROFILE="C:\home\agent" `
    XDG_CACHE_HOME="C:\tmp\cache"

# Verify that unprivileged Workspace processes can resolve the portable tools.
# entrypoint.ps1 loads VsDevCmd for runtime commands so cl.exe and MSBuild are
# also available without hard-coding the servicing-dependent MSVC directory.
USER ContainerUser
RUN & C:\rc\entrypoint.ps1 powershell.exe -NoProfile -File C:\rc\verify-toolchain.ps1; `
    if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }

LABEL org.opencontainers.image.source="https://github.com/nekomeowww/rc" `
    org.opencontainers.image.title="Windows Workspace runner"

WORKDIR C:\workspace

ENTRYPOINT ["powershell.exe", "-NoLogo", "-NoProfile", `
    "-ExecutionPolicy", "Bypass", "-File", "C:\\rc\\entrypoint.ps1"]
# The manager always sets the command and the rendered Pod Manifest. This
# default runs the runtime container with an empty manifest: the base64url
# encoding of {"apiVersion":"podmanifest.rc/v1alpha1"}, no Feature enabled.
CMD ["rc-kube.exe", "run", "--container=rc-kube", `
    "--manifest=eyJhcGlWZXJzaW9uIjoicG9kbWFuaWZlc3QucmMvdjFhbHBoYTEifQ"]

FROM runner-base AS runner

USER ContainerAdministrator
COPY assets/rc/ C:/rc/bin/
USER ContainerUser
