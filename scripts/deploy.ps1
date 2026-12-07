<#
.SYNOPSIS
  Installs the built .eap on the device in .env.devices, starts it and checks health.
.DESCRIPTION
  Uses VAPIX upload.cgi / control.cgi with Digest auth over HTTP (the device's
  default policy), or Basic over HTTPS with -Https. Credentials are read from
  .env.devices and passed to curl through a temporary config file (not argv).
  Unsigned packages need AllowUnsigned=true on AXIS OS 12 (Developer Mode on 13);
  this script never changes that setting.
#>
param(
  [string]$EnvFile = (Join-Path $PSScriptRoot '..\.env.devices'),
  [string]$Eap,
  [switch]$Https,
  [switch]$Insecure
)
$ErrorActionPreference = 'Stop'
$vals = @{}
Get-Content $EnvFile | Where-Object { $_ -match '^\s*[^#].*=' } | ForEach-Object {
  $k, $v = $_ -split '=', 2; $vals[$k.Trim()] = $v.Trim().Trim('"', "'")
}
$devHost = $vals['C17_HOST']; if (-not $devHost) { throw "C17_HOST missing in $EnvFile" }
if (-not $Eap) { $Eap = (Get-ChildItem (Join-Path $PSScriptRoot '..\dist') -Filter '*.eap' | Select-Object -First 1).FullName }
if (-not (Test-Path $Eap)) { throw "No .eap found; run scripts/build-acap.ps1 first" }
$scheme = if ($Https) { 'https' } else { 'http' }
$base = "${scheme}://$devHost"
$cfg = New-TemporaryFile
try {
  $u = $vals['C17_USER']; $p = $vals['C17_PASS'] -replace '\\', '\\' -replace '"', '\"'
  Set-Content -Path $cfg -Value "user = `"${u}:$p`"" -Encoding ascii
  $common = @('-s', '--anyauth', '-K', $cfg.FullName, '--max-time', '120')
  if ($Insecure) { $common += '-k' }
  $allow = & curl.exe @common -X POST "$base/axis-cgi/applications/config.cgi?action=get&name=AllowUnsigned"
  if ($allow -match 'value="false"') {
    Write-Warning 'AllowUnsigned=false on the device: an unsigned .eap will be refused (Error:2). Use a signed package, or enable unsigned apps on this dev unit first.'
  }
  Write-Host "Uploading $(Split-Path $Eap -Leaf) to $base ..."
  $up = & curl.exe @common -F "packfil=@$Eap;type=application/octet-stream" "$base/axis-cgi/applications/upload.cgi"
  Write-Host "upload.cgi: $up"
  if ($up -notmatch '^OK') {
    # The device stops the installed app before it checks the new package, so a
    # refused upload would leave the show stopped: start the installed version again.
    $null = & curl.exe @common "$base/axis-cgi/applications/control.cgi?action=start&package=c17timer"
    $why = ''
    if ($up -match 'Error:\s*27\b') { $why = ' The vendor ID differs from the installed version (unsigned build -> signed package): remove the app first, which deletes its data; see README "Sign".' }
    elseif ($up -match 'Error:\s*2\b') { $why = ' Unsigned package refused: use a signed package, or allow unsigned apps on this dev unit.' }
    throw "upload failed: $up. The installed version was started again.$why"
  }
  $start = & curl.exe @common "$base/axis-cgi/applications/control.cgi?action=start&package=c17timer"
  if ($start -match 'Error:\s*6') { $start = 'already running (upload restarts the app)' }
  Write-Host "start: $start"
  Start-Sleep -Seconds 3
  $list = & curl.exe @common "$base/axis-cgi/applications/list.cgi"
  ($list -split "`n") | Where-Object { $_ -match 'c17timer' } | ForEach-Object { Write-Host $_.Trim() }
  $health = & curl.exe @common "$base/local/c17timer/view/api/health"
  Write-Host "health: $health"
} finally { Remove-Item $cfg -Force -ErrorAction SilentlyContinue }
