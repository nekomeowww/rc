param(
    [switch]$BuildRunnerBase,
    [switch]$BuildCodexBase,
    [Parameter(Mandatory = $true)][string]$RunnerBaseRef,
    [Parameter(Mandatory = $true)][string]$CodexBaseRef
)

$ErrorActionPreference = 'Stop'

if ($BuildRunnerBase) {
    & docker build --pull -m 4GB --platform windows/amd64 --target runner-base `
        --tag $RunnerBaseRef docker/images/runner-windows
    if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }

    & docker push $RunnerBaseRef
    if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }
}

if ($BuildCodexBase) {
    if (-not $BuildRunnerBase) {
        & docker pull $RunnerBaseRef
        if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }
    }

    & docker build -m 4GB --platform windows/amd64 --target codex-base `
        --build-arg "RUNNER_BASE_IMAGE=$RunnerBaseRef" `
        --tag $CodexBaseRef docker/images/openai-codex-cli-windows
    if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }

    & docker push $CodexBaseRef
    if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }
}
