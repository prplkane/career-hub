# Works independently of Electron and the Go sidecar. The report deliberately
# admits only small technical values, and never reads logs or career records.
[CmdletBinding()]
param(
    [string]$PackageRoot,
    [string]$OutputDirectory = [Environment]::GetFolderPath("Desktop"),
    [switch]$OpenReport
)
Set-StrictMode -Version Latest
$ErrorActionPreference = "Stop"
if (-not $PackageRoot) { $PackageRoot = Split-Path -Parent (Split-Path -Parent $PSScriptRoot) }

function Read-SmallJson([string]$FilePath) {
    try {
        $item = Get-Item -LiteralPath $FilePath -ErrorAction Stop
        if ($item.PSIsContainer -or $item.Length -gt 16384 -or
            ($item.Attributes -band [IO.FileAttributes]::ReparsePoint)) { return $null }
        return (Get-Content -LiteralPath $FilePath -Raw -Encoding UTF8 | ConvertFrom-Json)
    } catch { return $null }
}

function Read-AllowedText($Object, [string]$Name, [string]$Pattern) {
    if ($null -eq $Object) { return "unknown" }
    $property = $Object.PSObject.Properties[$Name]
    if ($null -ne $property -and $property.Value -is [string] -and
        $property.Value.Length -le 80 -and $property.Value -match $Pattern) {
        return $property.Value
    }
    return "unknown"
}

function Describe-PackageFile([string]$FilePath) {
    try {
        $item = Get-Item -LiteralPath $FilePath -ErrorAction Stop
        if ($item.PSIsContainer -or ($item.Attributes -band [IO.FileAttributes]::ReparsePoint)) {
            return "unavailable"
        }
        $size = $item.Length
        if ($size -gt 256MB) { return "$size bytes; SHA-256 not collected" }
        $sha = [Security.Cryptography.SHA256]::Create()
        try {
            $stream = [IO.File]::OpenRead($item.FullName)
            try { $hash = [BitConverter]::ToString($sha.ComputeHash($stream)).Replace("-", "").ToLowerInvariant() }
            finally { $stream.Dispose() }
        } finally { $sha.Dispose() }
        return "$size bytes; SHA-256 $hash"
    } catch { return "unavailable" }
}

$metadata = Read-SmallJson (Join-Path $PackageRoot "resources\career-hub\build-metadata.json")
$version = Read-AllowedText $metadata "app_version" '^\d+\.\d+\.\d+$'
$channel = Read-AllowedText $metadata "channel" '^(dev|stable)$'
$runtime = Read-AllowedText $metadata "sidecar_runtime" '^(go|go-preview)$'

$homeFormat = "unknown"
$homePresent = "unknown"
if ($channel -in @("dev", "stable") -and $runtime -in @("go", "go-preview") -and $env:LOCALAPPDATA) {
    $dataChannel = if ($runtime -eq "go-preview") { "dev-go-preview" } else { $channel }
    $dataDirectory = Join-Path $env:LOCALAPPDATA "CareerHub\$dataChannel"
    try {
        $homePresent = if (Test-Path -LiteralPath $dataDirectory -PathType Container) { "yes" } else { "no" }
        if ($homePresent -eq "yes") {
            $marker = Read-SmallJson (Join-Path $dataDirectory ".career_hub_data_home.json")
            if ($null -ne $marker) {
                $markerApplication = $marker.PSObject.Properties["application"]
                $markerVersion = $marker.PSObject.Properties["format_version"]
                if ($null -ne $markerApplication -and $markerApplication.Value -eq "CareerHub" -and
                    $null -ne $markerVersion -and $markerVersion.Value -is [int] -and
                    $markerVersion.Value -ge 1 -and $markerVersion.Value -le 99) {
                    $homeFormat = [string]$markerVersion.Value
                }
            }
        }
    } catch { $homePresent = "unknown" }
}

$osVersion = [Environment]::OSVersion.Version.ToString()
$osArchitecture = if ([Environment]::Is64BitOperatingSystem) { "64-bit" } else { "32-bit" }
$memoryGiB = "unknown"
try {
    $os = Get-CimInstance -ClassName Win32_OperatingSystem -ErrorAction Stop
    $osVersion = Read-AllowedText $os "Version" '^\d+\.\d+\.\d+(\.\d+)?$'
    $memoryGiB = [string][Math]::Round($os.TotalVisibleMemorySize / 1MB, 1)
} catch { }

$report = @(
    "Career Hub Windows diagnostics (format 1)"
    "Collected UTC: $([DateTime]::UtcNow.ToString('o'))"
    "Windows version: $osVersion"
    "Windows architecture: $osArchitecture"
    "Logical processors: $([Environment]::ProcessorCount)"
    "Visible memory GiB: $memoryGiB"
    "PowerShell version: $($PSVersionTable.PSVersion)"
    "Career Hub version: $version"
    "Channel: $channel"
    "Sidecar runtime: $runtime"
    "Desktop executable: $(Describe-PackageFile (Join-Path $PackageRoot 'career-hub.exe'))"
    "Sidecar executable: $(Describe-PackageFile (Join-Path $PackageRoot 'resources\career-hub-sidecar\career-hub-sidecar.exe'))"
    "Sidecar manifest: $(Describe-PackageFile (Join-Path $PackageRoot 'resources\career-hub-sidecar\sidecar-manifest.json'))"
    "Default Data Home present: $homePresent"
    "Default Data Home format: $homeFormat"
    "Scope: technical metadata only. No career files, logs, credentials, account or computer names, paths, or network requests."
)

if (-not $OutputDirectory -or -not (Test-Path -LiteralPath $OutputDirectory -PathType Container)) {
    throw "Choose an existing folder for the report."
}
$filename = "Career Hub diagnostics " + [DateTime]::UtcNow.ToString("yyyyMMdd-HHmmss") + "-" + [guid]::NewGuid().ToString("N").Substring(0, 8) + ".txt"
$reportPath = Join-Path $OutputDirectory $filename
$stream = [IO.File]::Open($reportPath, [IO.FileMode]::CreateNew, [IO.FileAccess]::Write, [IO.FileShare]::None)
try {
    $writer = New-Object IO.StreamWriter($stream, (New-Object Text.UTF8Encoding($false)))
    try { $writer.WriteLine(($report -join [Environment]::NewLine)) } finally { $writer.Dispose() }
} finally { $stream.Dispose() }

Write-Output $reportPath
if ($OpenReport) { Invoke-Item -LiteralPath $reportPath }
