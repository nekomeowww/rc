param(
    [string]$RCBinaryDirectory = '',
    [Parameter(Mandatory=$true)][string]$NodeDirectory,
    [Parameter(Mandatory=$true)][string]$GitDirectory,
    [string]$OpenaiDirectory = '',
    [string]$CodexAssetsDirectory = (Join-Path (Split-Path $PSScriptRoot -Parent) 'openai-codex-cli-windows\assets'),
    [Parameter(Mandatory=$true)][string]$PythonInstaller,
    [Parameter(Mandatory=$true)][string]$CMakeInstaller,
    [Parameter(Mandatory=$true)][string]$VSBuildToolsBootstrapper,
    [string]$VSBuildToolsLayout = '',
    [Parameter(Mandatory=$true)][string]$VCRuntimeInstaller,
    [string]$FontDirectory = "$env:WINDIR\Fonts"
)
$ErrorActionPreference = 'Stop'
$required = @(
    (Join-Path $NodeDirectory 'node.exe'),
    (Join-Path $GitDirectory 'cmd\git.exe'),
    $PythonInstaller,
    $CMakeInstaller,
    $VSBuildToolsBootstrapper,
    $VCRuntimeInstaller
)
if ($RCBinaryDirectory) {
    $required += @(
        (Join-Path $RCBinaryDirectory 'rc-kube.exe'),
        (Join-Path $RCBinaryDirectory 'rcctl.exe')
    )
}
if ($OpenaiDirectory) {
    $required += Join-Path $OpenaiDirectory 'node_modules\.bin\codex.cmd'
}
foreach ($file in $required) {
    if (-not (Test-Path -LiteralPath $file -PathType Leaf)) { throw "Missing asset: $file" }
}
# The caller selects the Node distribution, as the Linux image does through
# its base-image tag. Check executability without pinning an experiment patch.
& (Join-Path $NodeDirectory 'node.exe') --version
if ($LASTEXITCODE -ne 0) { throw 'Could not execute the supplied Node binary' }
$assets = Join-Path $PSScriptRoot 'assets'
New-Item -ItemType Directory -Force $assets, (Join-Path $assets 'fonts'), (Join-Path $assets 'vs-layout') | Out-Null
function Copy-AssetTree($source, $destination) {
    & robocopy.exe $source $destination /E /R:1 /W:1 /NFL /NDL /NJH /NJS /NP
    if ($LASTEXITCODE -ge 8) { throw "Could not stage $source" }
}
if ($RCBinaryDirectory) {
    $rcAssets = Join-Path $assets 'rc'
    New-Item -ItemType Directory -Force $rcAssets | Out-Null
    Copy-Item (Join-Path $RCBinaryDirectory 'rc-kube.exe'), (Join-Path $RCBinaryDirectory 'rcctl.exe') $rcAssets -Force
}
Copy-AssetTree $NodeDirectory (Join-Path $assets 'node')
Copy-AssetTree $GitDirectory (Join-Path $assets 'git')
if ($OpenaiDirectory) {
    New-Item -ItemType Directory -Force $CodexAssetsDirectory | Out-Null
    Copy-AssetTree $OpenaiDirectory (Join-Path $CodexAssetsDirectory 'openai')
    if ($RCBinaryDirectory) {
        $codexRCAssets = Join-Path $CodexAssetsDirectory 'rc'
        New-Item -ItemType Directory -Force $codexRCAssets | Out-Null
        Copy-Item (Join-Path $RCBinaryDirectory 'rc-kube.exe'), (Join-Path $RCBinaryDirectory 'rcctl.exe') $codexRCAssets -Force
    }
}
Copy-Item -LiteralPath $PythonInstaller -Destination (Join-Path $assets 'python-amd64.exe') -Force
Copy-Item -LiteralPath $CMakeInstaller -Destination (Join-Path $assets 'cmake-x64.msi') -Force
Copy-Item -LiteralPath $VSBuildToolsBootstrapper -Destination (Join-Path $assets 'vs_buildtools.exe') -Force
if ($VSBuildToolsLayout) {
    if (-not (Test-Path (Join-Path $VSBuildToolsLayout 'vs_buildtools.exe') -PathType Leaf)) {
        throw 'VSBuildToolsLayout must contain the offline layout bootstrapper'
    }
    if (-not (Test-Path (Join-Path $VSBuildToolsLayout 'Certificates\MicrosoftWindowsCodeSigningPCA2024.crt') -PathType Leaf)) {
        throw 'Offline layout requires the Microsoft signing intermediate; see README.md'
    }
    Copy-AssetTree $VSBuildToolsLayout (Join-Path $assets 'vs-layout')
}
Copy-Item -LiteralPath $VCRuntimeInstaller -Destination (Join-Path $assets 'vc_redist.x64.exe') -Force
foreach ($file in @('arial.ttf','arialbd.ttf','segoeui.ttf','segoeuib.ttf','tahoma.ttf','tahomabd.ttf','micross.ttf')) {
    Copy-Item -LiteralPath (Join-Path $FontDirectory $file) -Destination (Join-Path $assets "fonts\$file") -Force
}
Write-Output "Prepared image assets in $assets"
if ($OpenaiDirectory) {
    Write-Output "Prepared Codex image assets in $CodexAssetsDirectory"
}
exit 0
