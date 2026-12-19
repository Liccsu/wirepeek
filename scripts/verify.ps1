[CmdletBinding()]
param()

$ErrorActionPreference = 'Stop'
$projectRoot = [IO.Path]::GetFullPath((Join-Path $PSScriptRoot '..'))
Push-Location $projectRoot
try {
    $targets = @('README.md', 'docs/mcp.md', 'docs/verification.md', 'examples/mcp_harness.py', 'mygo.json', 'scripts/build.ps1', 'scripts/verify.ps1')
    $targets += Get-ChildItem -LiteralPath frontend,internal,cmd -Recurse -File |
        Where-Object { $_.Extension -in @('.js', '.css', '.html', '.go') } |
        ForEach-Object { $_.FullName.Substring($projectRoot.Length + 1) }
    $targets += Get-ChildItem -LiteralPath . -Filter '*.go' -File | ForEach-Object { $_.Name }
    $forbidden = @($projectRoot, $env:USERPROFILE)
    foreach ($file in $targets) {
        $body = [IO.File]::ReadAllText((Join-Path $projectRoot $file))
        foreach ($path in $forbidden) {
            if ($path -and ($body.Contains($path) -or $body.Contains($path.Replace('\', '/')))) {
                throw "Local path found in $file"
            }
        }
        if ($body -match '(?m)^\s*[A-Za-z]:\\' -or $body -match '(?i)/(Users|home)/') {
            throw "Absolute user path found in $file"
        }
        if ($body -match 'sk-[A-Za-z0-9]{16,}' -or $body -match '-----BEGIN [A-Z ]*PRIVATE KEY-----') {
            throw "Credential found in $file"
        }
    }
    Write-Output 'Generic path scan: PASS'
    Write-Output 'Credential scan: PASS'
    & (Join-Path $PSScriptRoot 'prepare-openocd.ps1')
    $notices = [IO.File]::ReadAllText((Join-Path $projectRoot 'THIRD_PARTY_NOTICES.txt'))
    foreach ($name in @('openocd.exe', 'libusb-1.0.dll', 'libftdi1.dll')) {
        $hash = (Get-FileHash -LiteralPath "internal/transport/thirdparty/openocd/windows-amd64/$name").Hash.ToLowerInvariant()
        if (-not $notices.Contains("$hash  $name")) { throw "Unexpected backend binary: $name" }
    }
    Write-Output 'OpenOCD checksums: PASS'
    foreach ($file in @('scripts/build.ps1', 'scripts/verify.ps1')) {
        $tokens = $null
        $parseErrors = $null
        [Management.Automation.Language.Parser]::ParseFile((Join-Path $projectRoot $file), [ref]$tokens, [ref]$parseErrors) | Out-Null
        if ($parseErrors.Count -ne 0) { throw "PowerShell parse failed: $file" }
        & powershell.exe -NoProfile -File (Join-Path $projectRoot $file) -? | Out-Null
        if ($LASTEXITCODE -ne 0) { throw "Help unavailable: $file" }
    }
    Write-Output 'PowerShell parser: PASS'
    $buildCommand = Get-Command (Join-Path $projectRoot 'scripts/build.ps1')
    $readme = [IO.File]::ReadAllText((Join-Path $projectRoot 'README.md'))
    foreach ($name in @('TargetOS', 'TargetArch', 'OutputDir')) {
        if (-not $buildCommand.Parameters.ContainsKey($name)) { throw "Missing parameter $name" }
        if (-not $readme.Contains("-$name")) { throw "Undocumented parameter $name" }
    }
    Write-Output 'Build parameters: PASS'
    foreach ($case in @(@('-TargetOS', 'invalid'), @('-TargetArch', 'x32'), @('-OutputDir', '..'), @('-OutputDir', 'go.mod'))) {
        $ErrorActionPreference = 'Continue'
        $invalidOutput = & powershell.exe -NoProfile -File (Join-Path $projectRoot 'scripts/build.ps1') @case 2>&1
        $invalidExit = $LASTEXITCODE
        $ErrorActionPreference = 'Stop'
        if ($invalidExit -eq 0 -or -not $invalidOutput) { throw "Invalid parameter handling: $case" }
    }
    Write-Output 'Invalid input rejection: PASS'
    $freshRoot = Join-Path ([IO.Path]::GetTempPath()) ('wirepeek-verify-' + [Guid]::NewGuid().ToString('N'))
    [IO.Directory]::CreateDirectory($freshRoot) | Out-Null
    foreach ($file in @('go.mod', 'go.sum', 'mygo.json', 'README.md', 'LICENSE', 'THIRD_PARTY_NOTICES.txt')) {
        Copy-Item -LiteralPath (Join-Path $projectRoot $file) -Destination $freshRoot
    }
    Get-ChildItem -LiteralPath $projectRoot -Filter '*.go' -File | Copy-Item -Destination $freshRoot
    foreach ($dir in @('internal', 'frontend', 'cmd', 'scripts', 'examples', 'docs')) {
        Copy-Item -LiteralPath (Join-Path $projectRoot $dir) -Destination $freshRoot -Recurse
    }
    & powershell.exe -NoProfile -File (Join-Path $freshRoot 'scripts/build.ps1') -OutputDir output
    if ($LASTEXITCODE -ne 0) { throw 'Fresh-directory build failed.' }
    $exe = Get-Item -LiteralPath (Join-Path $freshRoot 'output/wirepeek-windows-amd64.exe')
    $meta = Get-Content -Raw -Encoding UTF8 mygo.json | ConvertFrom-Json
    if ($exe.VersionInfo.ProductName -ne $meta.name -or $exe.VersionInfo.FileVersion -ne $meta.version) {
        throw 'Unexpected Windows product name or version.'
    }
    $archive = [IO.Path]::ChangeExtension($exe.FullName, 'zip')
    $hash = (Get-FileHash -LiteralPath $archive).Hash.ToLowerInvariant()
    if ([IO.File]::ReadAllText("$archive.sha256").Trim() -ne "$hash  wirepeek-windows-amd64.zip") {
        throw 'Windows archive checksum mismatch.'
    }
    Add-Type -AssemblyName System.IO.Compression.FileSystem
    $zip = [IO.Compression.ZipFile]::OpenRead($archive)
    try {
        $expected = @('wirepeek.exe', 'README.md', 'LICENSE', 'THIRD_PARTY_NOTICES.txt', 'examples/uart-fault.txt', 'examples/mcp_harness.py', 'docs/mcp.md', 'docs/verification.md')
        if (Compare-Object $expected $zip.Entries.FullName) { throw 'Unexpected Windows archive contents.' }
        foreach ($entry in $zip.Entries) {
            $source = if ($entry.FullName -eq 'wirepeek.exe') { $exe.FullName } else { Join-Path $projectRoot $entry.FullName }
            $stream = $entry.Open()
            try {
                if ((Get-FileHash -InputStream $stream).Hash -ne (Get-FileHash -LiteralPath $source).Hash) {
                    throw "Damaged archive entry: $($entry.FullName)"
                }
            } finally { $stream.Dispose() }
        }
    } finally { $zip.Dispose() }
    Write-Output 'Windows archive: PASS'
    if (Get-Command python -ErrorAction SilentlyContinue) {
        & python (Join-Path $freshRoot 'examples/mcp_harness.py') --wirepeek $exe.FullName --output (Join-Path $freshRoot 'output')
        if ($LASTEXITCODE -ne 0) { throw 'MCP stdio validation failed.' }
        Write-Output 'MCP stdio: PASS'
    } else {
        Write-Output 'MCP stdio: SKIP (Python 3.9+ unavailable)'
    }
    Write-Output 'Fresh-directory build: PASS'
    Write-Output 'Delivery gate: ALLOWED'
    Write-Output "Verification directory: $freshRoot"
} catch {
    Write-Error $_ -ErrorAction Continue
    exit 1
} finally {
    Pop-Location
}
