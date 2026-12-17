# Recover the pinned Windows backend for a source checkout without the binary.
# The shipped executable still embeds all three files and works offline.
[CmdletBinding()]
param([string]$Archive)

$ErrorActionPreference = 'Stop'
$root = Split-Path -Parent $PSScriptRoot
$target = Join-Path $root 'internal/transport/thirdparty/openocd/windows-amd64/openocd.exe'
$exeHash = '0aa3936470f75969138b0ad72ea1496dd5324c59a771b7a7ddf132ff1f10f09e'
$zipHash = 'c57724f87219bafde78f61b54fb7f303f456fed9826a3d0ee2d54d461ad58020'
$libraries = @{
    'libusb-1.0.dll' = '09c23e0242aac0b221172474f8322efc3aa036b651b50b746e308a70fe42a42c'
    'libftdi1.dll' = '6b9a52d52a8377b723fc70e968c7340b35d8afc7a650ce6f962ed0d1587e5f6f'
}
foreach ($name in $libraries.Keys) {
    $library = Join-Path (Split-Path -Parent $target) $name
    if ((Get-FileHash -LiteralPath $library).Hash -ne $libraries[$name]) {
        throw "Unexpected $name SHA-256."
    }
}
if (Test-Path -LiteralPath $target) {
    if ((Get-FileHash -LiteralPath $target).Hash -ne $exeHash) {
        throw 'Unexpected openocd.exe SHA-256. Existing file left unchanged.'
    }
    return
}

$work = Join-Path ([IO.Path]::GetTempPath()) ('wirepeek-backend-' + [guid]::NewGuid().ToString('N'))
[IO.Directory]::CreateDirectory($work) | Out-Null
$download = Join-Path $work 'openocd.zip'
$exe = Join-Path $work 'openocd.exe'
try {
    if (-not $Archive) {
        $Archive = $download
        Invoke-WebRequest -UseBasicParsing -Uri 'https://github.com/xpack-dev-tools/openocd-xpack/releases/download/v0.12.0-6/xpack-openocd-0.12.0-6-win32-x64.zip' -OutFile $download
    }
    if ((Get-FileHash -LiteralPath $Archive).Hash -ne $zipHash) { throw 'Unexpected OpenOCD ZIP SHA-256.' }
    Add-Type -AssemblyName System.IO.Compression.FileSystem
    $zip = [IO.Compression.ZipFile]::OpenRead((Resolve-Path -LiteralPath $Archive).Path)
    try {
        $entries = @($zip.Entries | Where-Object { $_.FullName -match '(^|/)bin/openocd\.exe$' })
        if ($entries.Count -ne 1) { throw 'Expected a single bin/openocd.exe in xPack.' }
        [IO.Compression.ZipFileExtensions]::ExtractToFile($entries[0], $exe)
    } finally {
        $zip.Dispose()
    }
    if ((Get-FileHash -LiteralPath $exe).Hash -ne $exeHash) { throw 'Unexpected openocd.exe SHA-256.' }
    [IO.File]::Copy($exe, $target, $false)
} finally {
    [IO.File]::Delete($exe)
    [IO.File]::Delete($download)
    [IO.Directory]::Delete($work)
}
