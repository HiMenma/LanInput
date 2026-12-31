<#
.SYNOPSIS
Builds the Windows receiver binaries (service + tray) with the correct PE
subsystem: lan-input-service.exe is a console app (subsystem 3) and
lan-input-tray.exe is a GUI app (subsystem 2) so double-clicking the tray
never opens a black console window. The tray build always passes
-H=windowsgui; the script reads the PE OptionalHeader.Subsystem field of every
output and fails if a binary has the wrong subsystem.

.PARAMETER Arch
amd64, arm64 or all (default: all).

.PARAMETER OutDir
Output directory (default: <repo>\build\windows; relative paths are resolved
from the repository root).

.EXAMPLE
powershell -NoProfile -ExecutionPolicy Bypass -File .\scripts\build-windows.ps1

.EXAMPLE
powershell -NoProfile -ExecutionPolicy Bypass -File .\scripts\build-windows.ps1 -Arch amd64
#>
param(
    [ValidateSet("amd64", "arm64", "all")]
    [string]$Arch = "all",
    [string]$OutDir = ""
)

$ErrorActionPreference = "Stop"

$root = Split-Path -Parent $PSScriptRoot
if ([string]::IsNullOrWhiteSpace($OutDir)) {
    $OutDir = Join-Path $root "build\windows"
} elseif (-not [System.IO.Path]::IsPathRooted($OutDir)) {
    $OutDir = Join-Path $root $OutDir
}
New-Item -ItemType Directory -Force -Path $OutDir | Out-Null

# PE OptionalHeader.Subsystem is a uint16 at e_lfanew + 92 (the PE signature
# and COFF header take 24 bytes, Subsystem sits at offset 68 of the optional
# header for both PE32 and PE32+).
function Get-PESubsystem([string]$Path) {
    $bytes = [System.IO.File]::ReadAllBytes($Path)
    $e_lfanew = [BitConverter]::ToInt32($bytes, 0x3C)
    return [BitConverter]::ToUInt16($bytes, $e_lfanew + 92)
}

function Assert-PESubsystem([string]$Path, [int]$Want, [string]$Name) {
    $got = Get-PESubsystem $Path
    if ($got -ne $Want) {
        [Console]::Error.WriteLine("$Path has PE subsystem $got, want $Want ($Name)")
        [Console]::Error.WriteLine('  tray must be built with -ldflags "-s -w -H=windowsgui" (GUI subsystem 2)')
        exit 1
    }
    Write-Host "built $Path (PE subsystem $got`: $Name)"
}

$arches = if ($Arch -eq "all") { @("amd64", "arm64") } else { @($Arch) }
$savedGOOS = $env:GOOS
$savedGOARCH = $env:GOARCH
$savedCGO = $env:CGO_ENABLED

Push-Location $root
try {
    $env:GOOS = "windows"
    $env:CGO_ENABLED = "0"
    foreach ($a in $arches) {
        $env:GOARCH = $a
        $service = Join-Path $OutDir "lan-input-service-$a.exe"
        $tray = Join-Path $OutDir "lan-input-tray-$a.exe"
        Write-Host "building Windows/$a service..."
        & go build -trimpath -ldflags "-s -w" -o $service ./cmd/lan-input-service
        if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }
        Write-Host "building Windows/$a tray..."
        & go build -trimpath -ldflags "-s -w -H=windowsgui" -o $tray ./cmd/lan-input-tray
        if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }
        Assert-PESubsystem $service 3 "console"
        Assert-PESubsystem $tray 2 "GUI"
    }
} finally {
    $env:GOOS = $savedGOOS
    $env:GOARCH = $savedGOARCH
    $env:CGO_ENABLED = $savedCGO
    Pop-Location
}
