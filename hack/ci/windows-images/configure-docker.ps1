# Configure Windows Docker storage on a disposable GitHub Actions runner and
# start the daemon. Prefers an NTFS directory on D:, or an expandable NTFS VHDX
# backed by D: when D: is formatted as ReFS (windows-2025 default), avoiding
# slow multi-minute deletion of unused SDKs on C:.

$ErrorActionPreference = 'Stop'

if ($env:GITHUB_ACTIONS -ne 'true') {
    throw 'Only run on a disposable GitHub Actions runner'
}

function New-DockerNTFSDrive {
    $usedLetters = @(
        Get-Volume | Where-Object DriveLetter | ForEach-Object { [string]$_.DriveLetter }
    )
    $driveLetter = [char[]](70..90) |
        ForEach-Object { [string]$_ } |
        Where-Object { $_ -notin $usedLetters } |
        Select-Object -First 1
    if (-not $driveLetter) {
        throw 'No free drive letter available for NTFS VHDX'
    }

    $vhdxPath = 'D:\docker-data.vhdx'
    if (Test-Path -LiteralPath $vhdxPath) {
        Remove-Item -LiteralPath $vhdxPath -Force
    }

    $diskpartScript = Join-Path $env:RUNNER_TEMP 'docker-vhdx.diskpart'
    $diskpartLines = @(
        "create vdisk file=`"$vhdxPath`" maximum=102400 type=expandable",
        "select vdisk file=`"$vhdxPath`"",
        'attach vdisk',
        'convert gpt',
        'create partition primary',
        'format fs=ntfs quick label=docker',
        "assign letter=$driveLetter"
    )
    Set-Content -LiteralPath $diskpartScript -Value ($diskpartLines -join "`r`n") -Encoding Ascii

    & diskpart.exe /s $diskpartScript
    if ($LASTEXITCODE -ne 0) {
        throw "diskpart failed creating NTFS VHDX: $LASTEXITCODE"
    }

    return $driveLetter
}

function Clear-UnusedHostSDKs {
    $paths = @(
        'C:\Program Files\Microsoft Visual Studio',
        'C:\Program Files (x86)\Microsoft Visual Studio',
        'C:\Program Files (x86)\Windows Kits',
        'C:\Program Files\dotnet',
        'C:\Android'
    )
    foreach ($path in $paths) {
        if (Test-Path -LiteralPath $path) {
            & cmd.exe /c "rmdir /s /q `"$path`""
        }
    }
}

function Set-DockerDataRoot([string]$DataRoot) {
    New-Item -ItemType Directory -Force $DataRoot | Out-Null

    $configDir = 'C:\ProgramData\docker\config'
    $daemonJsonPath = Join-Path $configDir 'daemon.json'
    New-Item -ItemType Directory -Force $configDir | Out-Null

    $config = @{}
    if (Test-Path -LiteralPath $daemonJsonPath -PathType Leaf) {
        $existing = Get-Content -LiteralPath $daemonJsonPath -Raw
        if ($existing.Trim()) {
            $config = $existing | ConvertFrom-Json -AsHashtable
        }
    }
    $config['data-root'] = $DataRoot

    $json = $config | ConvertTo-Json -Depth 10
    [System.IO.File]::WriteAllText($daemonJsonPath, $json, [System.Text.UTF8Encoding]::new($false))
}

if ((Get-Service docker).Status -eq 'Running') {
    Stop-Service docker
}

$dockerRoot = $null
$dVol = Get-Volume -DriveLetter D -ErrorAction SilentlyContinue
if ($dVol -and $dVol.SizeRemaining -ge 60GB) {
    if ($dVol.FileSystemType -eq 'NTFS') {
        $dockerRoot = 'D:\docker'
    } else {
        # Docker's windowsfilter graphdriver rejects ReFS volumes directly.
        $driveLetter = New-DockerNTFSDrive
        $dockerRoot = "${driveLetter}:\docker"
    }
} else {
    Clear-UnusedHostSDKs
}

if ($dockerRoot) {
    Set-DockerDataRoot $dockerRoot
}

Start-Service docker
& docker info
if ($LASTEXITCODE -ne 0) {
    exit $LASTEXITCODE
}
