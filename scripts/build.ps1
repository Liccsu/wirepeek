<#
.SYNOPSIS
Test the host, build wirepeek and package the Windows desktop application.
.EXAMPLE
.\scripts\build.ps1 -TargetOS linux -TargetArch amd64 -OutputDir bin
#>
[CmdletBinding()]
param(
    [ValidateSet('windows', 'linux', 'darwin')]
    [string]$TargetOS = 'windows',
    [ValidateSet('amd64', 'arm64')]
    [string]$TargetArch = 'amd64',
    [ValidateNotNullOrEmpty()]
    [ValidateScript({ $_.Trim().Length -gt 0 -and $_ -notmatch '(^|[\\/])\.\.([\\/]|$)' })]
    [string]$OutputDir = 'bin'
)

$ErrorActionPreference = 'Stop'
function New-WirepeekArchive {
    param([string]$Executable, [string]$ArchivePath)
    Add-Type -AssemblyName System.IO.Compression.FileSystem
    $temporary = "$ArchivePath.$([Guid]::NewGuid().ToString('N')).tmp"
    $zip = [IO.Compression.ZipFile]::Open($temporary, 'Create')
    try {
        # Only ship the named executable and public documentation.
        [IO.Compression.ZipFileExtensions]::CreateEntryFromFile($zip, $Executable, 'wirepeek.exe') | Out-Null
        foreach ($file in @('README.md', 'LICENSE', 'THIRD_PARTY_NOTICES.txt', 'examples/uart-fault.txt', 'examples/mcp_harness.py', 'docs/mcp.md', 'docs/verification.md')) {
            $source = Join-Path $projectRoot $file
            [IO.Compression.ZipFileExtensions]::CreateEntryFromFile($zip, $source, $file) | Out-Null
        }
    } finally {
        $zip.Dispose()
    }
    Move-Item -LiteralPath $temporary -Destination $ArchivePath -Force
    $hash = (Get-FileHash -LiteralPath $ArchivePath -Algorithm SHA256).Hash.ToLowerInvariant()
    [IO.File]::WriteAllText("$ArchivePath.sha256", "$hash  $([IO.Path]::GetFileName($ArchivePath))" + [Environment]::NewLine, [Text.Encoding]::ASCII)
    Write-Output $ArchivePath
}

$projectRoot = [IO.Path]::GetFullPath((Join-Path $PSScriptRoot '..'))
if (-not [IO.Path]::IsPathRooted($OutputDir)) {
    $OutputDir = Join-Path $projectRoot $OutputDir
}
$outputPath = [IO.Path]::GetFullPath($OutputDir)
if ([IO.File]::Exists($outputPath)) { throw 'OutputDir must be a directory.' }
$TargetOS = $TargetOS.ToLowerInvariant()
$TargetArch = $TargetArch.ToLowerInvariant()
$savedOS = $env:GOOS
$savedArch = $env:GOARCH
$savedCGO = $env:CGO_ENABLED
Push-Location $projectRoot
try {
    if ($env:OS -eq 'Windows_NT' -or $TargetOS -eq 'windows') {
        & (Join-Path $PSScriptRoot 'prepare-openocd.ps1')
    }
    $env:GOOS = ''
    $env:GOARCH = ''
    & go test ./...
    if ($LASTEXITCODE -ne 0) { throw 'Go tests failed.' }
    $env:CGO_ENABLED = '0'
    [IO.Directory]::CreateDirectory($outputPath) | Out-Null
    $destination = Join-Path $outputPath "wirepeek-$TargetOS-$TargetArch"
    if ($TargetOS -eq 'windows') {
        if ($TargetArch -eq 'amd64') {
            # The 64-bit desktop can also use an installed 32-bit J-Link library.
            $env:GOOS = 'windows'
            $env:GOARCH = '386'
            if ($env:OS -eq 'Windows_NT') {
                & go test ./internal/jlink
                if ($LASTEXITCODE -ne 0) { throw '32-bit J-Link tests failed.' }
            }
            & go build -trimpath -ldflags '-s -w' -o ./internal/transport/jlinkhost/wirepeek-jlink-386.exe ./cmd/jlinkhost
            if ($LASTEXITCODE -ne 0) { throw '32-bit J-Link worker build failed.' }
            $env:GOOS = ''
            $env:GOARCH = ''
            if ($env:OS -eq 'Windows_NT') {
                & go test -count=1 -run '^TestNativeLibraryWorker32$' ./internal/transport
                if ($LASTEXITCODE -ne 0) { throw 'Embedded J-Link worker test failed.' }
            }
        }
        # Run the CLI on the host. MyGo embeds the icon, manifest and version.
        $version = & go list -m -f '{{.Version}}' github.com/egoist/mygo
        if ($LASTEXITCODE -ne 0 -or -not $version) { throw 'MyGo version missing from go.mod.' }
        $stage = Join-Path $outputPath 'mygo'
        & go run "github.com/egoist/mygo/cmd/mygo@$version" build -platform "windows/$TargetArch" -skip-installer -o $stage
        if ($LASTEXITCODE -ne 0) { throw 'MyGo build failed.' }
        $destination += '.exe'
        Copy-Item -LiteralPath (Join-Path $stage "windows-$TargetArch/wirepeek.exe") -Destination $destination -Force
        New-WirepeekArchive -Executable $destination -ArchivePath ([IO.Path]::ChangeExtension($destination, 'zip'))
    } else {
        $env:GOOS = $TargetOS
        $env:GOARCH = $TargetArch
        & go build -trimpath -tags mygo_noinspector,mygo_nodownload -o $destination .
        if ($LASTEXITCODE -ne 0) { throw 'Desktop build failed.' }
    }
    Write-Output $destination
} catch {
    Write-Error $_ -ErrorAction Continue
    exit 1
} finally {
    $env:GOOS = $savedOS
    $env:GOARCH = $savedArch
    $env:CGO_ENABLED = $savedCGO
    Pop-Location
}
