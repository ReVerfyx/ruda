# RudaMiner one-command installer for Windows.
# Usage:
#   irm https://raw.githubusercontent.com/ReVerfyx/ruda/main/install.ps1 | iex
#   $env:RUDA_ADDRESS="R..."; irm ... | iex
param(
  [string]$Address = $env:RUDA_ADDRESS,
  [string]$Pool = $(if ($env:RUDA_POOL) { $env:RUDA_POOL } else { "pool.ruda.work.gd:3333" }),
  [int]$Threads = [Environment]::ProcessorCount
)
$ErrorActionPreference = "Stop"
$Repo = if ($env:RUDA_REPO) { $env:RUDA_REPO } else { "ReVerfyx/ruda" }
if (-not $Address) { throw "Set RUDA_ADDRESS=R... or pass -Address R..." }
$asset = "ruda-miner-windows-amd64.zip"
$url = "https://github.com/$Repo/releases/latest/download/$asset"
$sumUrl = "https://github.com/$Repo/releases/latest/download/SHA256SUMS.txt"
$tmp = Join-Path $env:TEMP ("ruda-miner-" + [guid]::NewGuid())
New-Item -ItemType Directory -Path $tmp | Out-Null
try {
  Write-Host "RudaMiner: downloading $asset"
  Invoke-WebRequest -UseBasicParsing -Uri $url -OutFile (Join-Path $tmp $asset)
  try {
    Invoke-WebRequest -UseBasicParsing -Uri $sumUrl -OutFile (Join-Path $tmp "SHA256SUMS.txt")
    $line = Get-Content (Join-Path $tmp "SHA256SUMS.txt") | Where-Object { $_ -match [regex]::Escape($asset) } | Select-Object -First 1
    if ($line) {
      $expected = ($line -split '\s+')[0].ToUpper()
      $actual = (Get-FileHash (Join-Path $tmp $asset) -Algorithm SHA256).Hash.ToUpper()
      if ($actual -ne $expected) { throw "SHA-256 mismatch" }
      Write-Host "RudaMiner: SHA-256 OK"
    }
  } catch { Write-Warning "checksum not verified: $_" }
  Expand-Archive -Path (Join-Path $tmp $asset) -DestinationPath $tmp -Force
  $exe = Get-ChildItem $tmp -Recurse -Filter ruda-miner.exe | Select-Object -First 1
  if (-not $exe) { throw "ruda-miner.exe not found in archive" }
  $dest = Join-Path $env:LOCALAPPDATA "RudaMiner"
  New-Item -ItemType Directory -Path $dest -Force | Out-Null
  Copy-Item $exe.FullName (Join-Path $dest "ruda-miner.exe") -Force
  Write-Host "Installed: $dest\ruda-miner.exe"
  Write-Host "Starting miner. Press Ctrl+C to stop."
  & (Join-Path $dest "ruda-miner.exe") -o $Pool -u $Address -t $Threads
} finally {
  Remove-Item $tmp -Recurse -Force -ErrorAction SilentlyContinue
}
