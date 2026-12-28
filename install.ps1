# Install the Zod daemon on Windows (PowerShell):
#   irm https://github.com/zodagent/zod-daemon/releases/latest/download/install.ps1 | iex
# It downloads the binary, checks its SHA-256, puts it in %LOCALAPPDATA%\zod-daemon, adds that folder to your PATH, starts it at login and starts it now.
# Options (environment variables): ZOD_DAEMON_VERSION=v0.1.0  ZOD_DAEMON_BASE_URL=<where the files are>  ZOD_DAEMON_NO_AUTOSTART=1  ZOD_DAEMON_NO_EXTENSION=1
$ErrorActionPreference = 'Stop'
$ProgressPreference = 'SilentlyContinue'

$repo = 'zodagent/zod-daemon'
$arch = if ($env:PROCESSOR_ARCHITECTURE -eq 'ARM64') { 'arm64' } else { 'amd64' }
if ($arch -eq 'arm64') { throw 'There is no Windows ARM64 build yet; use an x64 PC.' }
$file = "zod-daemon_windows_$arch.exe"

if ($env:ZOD_DAEMON_BASE_URL) { $base = $env:ZOD_DAEMON_BASE_URL }
elseif ($env:ZOD_DAEMON_VERSION) { $base = "https://github.com/$repo/releases/download/$($env:ZOD_DAEMON_VERSION)" }
else { $base = "https://github.com/$repo/releases/latest/download" }

$dir = Join-Path $env:LOCALAPPDATA 'zod-daemon'
$tmp = Join-Path ([IO.Path]::GetTempPath()) ("zod-daemon-" + [Guid]::NewGuid().ToString('N'))
New-Item -ItemType Directory -Force -Path $tmp, $dir | Out-Null
try {
  Write-Host "Downloading $file ..."
  Invoke-WebRequest -UseBasicParsing "$base/$file" -OutFile (Join-Path $tmp $file)
  Invoke-WebRequest -UseBasicParsing "$base/checksums.txt" -OutFile (Join-Path $tmp 'checksums.txt')

  $line = Get-Content (Join-Path $tmp 'checksums.txt') | Where-Object { $_ -match "\s\*?$([regex]::Escape($file))$" } | Select-Object -First 1
  if (-not $line) { throw "No checksum for $file" }
  $want = ($line -split '\s+')[0].ToLower()
  $got = (Get-FileHash -Algorithm SHA256 (Join-Path $tmp $file)).Hash.ToLower()
  if ($want -ne $got) { throw 'The download does not match its checksum; nothing was installed.' }

  $exe = Join-Path $dir 'zod-daemon.exe'
  if (Test-Path $exe) { try { & $exe stop | Out-Null } catch {} ; Start-Sleep -Milliseconds 500 }
  Copy-Item (Join-Path $tmp $file) $exe -Force
  Write-Host "Installed $exe ($(& $exe version))"

  $userPath = [Environment]::GetEnvironmentVariable('Path', 'User')
  if (($userPath -split ';') -notcontains $dir) {
    [Environment]::SetEnvironmentVariable('Path', ($userPath.TrimEnd(';') + ';' + $dir), 'User')
    Write-Host "Added $dir to your PATH (open a new terminal to use 'zod-daemon' anywhere)."
  }
  if (-not $env:ZOD_DAEMON_NO_AUTOSTART) { & $exe autostart on }
  & $exe start
  if (-not $env:ZOD_DAEMON_NO_OPEN) { try { & $exe open } catch {} }
  if (-not $env:ZOD_DAEMON_NO_EXTENSION) {
    # the Chrome extension: download it, open Chrome at chrome://extensions and put its folder on the clipboard
    try { & $exe extension install } catch { Write-Host 'Could not prepare the extension; later: zod-daemon extension install' }
  }
  # Claude Code: register the daemon as its MCP server once. An entry called zod-browser that points somewhere else is replaced; anything else is left alone.
  # ZOD_DAEMON_NO_CLAUDE=1 skips it.
  if (-not $env:ZOD_DAEMON_NO_CLAUDE) {
    $claude = Get-Command claude -ErrorAction SilentlyContinue
    if ($claude) {
      $have = (& claude mcp get zod-browser 2>$null | Out-String)
      if ($have.Contains($exe)) { Write-Host 'Claude Code already uses this daemon (zod-browser).' }
      else {
        try { & claude mcp remove zod-browser --scope user 2>$null | Out-Null } catch {}
        & claude mcp add --scope user zod-browser -- $exe mcp 2>$null | Out-Null
        if ($LASTEXITCODE -eq 0) { Write-Host 'Registered with Claude Code as zod-browser: start a new Claude Code session to use it.' }
        else { Write-Host "Could not register with Claude Code; run:  claude mcp add --scope user zod-browser -- $exe mcp" }
      }
    } else { Write-Host "Use it from Claude Code:  claude mcp add --scope user zod-browser -- $exe mcp" }
  }
  Write-Host ''
  Write-Host 'The daemon and its extension copy update themselves (zod-daemon autoupdate off to stop that).'
  Write-Host 'Control the daemon with: zod-daemon status | pause | resume | restart | stop | logs | help'
}
finally { Remove-Item -Recurse -Force $tmp -ErrorAction SilentlyContinue }
