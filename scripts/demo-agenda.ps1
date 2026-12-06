<#
.SYNOPSIS
  Loads a fresh demo agenda that starts now, for hands-on testing.
.DESCRIPTION
  Builds a sample agenda around the server's current time and imports it through
  the API, replacing the schedule and the show history on the target:
    - a talk already running, about seven minutes from its end (wrap-up and final cues soon);
    - a 20-minute demo, a coffee break and a 30-minute panel;
    - an 8-minute gap, then three back-to-back 6-minute lightning talks;
    - open Q&A and a close, about 2 h 20 min in all.
  The agenda stays on today's date: a slot cannot run past midnight, so near
  midnight the slots are cut to fit 00:00-23:59.
  Two presenters are called Mark, so voice can be asked to move "Mark" and
  should ask which one. The armed state is kept: an armed show drives the C17
  from the new schedule at once.
  Loads the local dev server by default; -Device loads the device in
  .env.devices, with the credentials passed to curl through a temporary config
  file (not argv), over HTTP Digest like deploy.ps1 (-Https -Insecure for HTTPS
  with the device's default certificate, which does not name its address).
.EXAMPLE
  .\scripts\demo-agenda.ps1            # local dev server (simulator)
.EXAMPLE
  .\scripts\demo-agenda.ps1 -Device    # the C17 in .env.devices
#>
param(
  [switch]$Device,
  [string]$BaseUrl = 'http://127.0.0.1:8017',
  [string]$EnvFile = (Join-Path $PSScriptRoot '..\.env.devices'),
  [string]$TimeZone = 'America/Chicago',
  [switch]$Https,
  [switch]$Insecure
)
$ErrorActionPreference = 'Stop'
$utf8 = New-Object System.Text.UTF8Encoding $false
$prevEncoding = [Console]::OutputEncoding
$cfg = $null
$curlBase = @('-s', '--max-time', '30')
$opUrl = $null
if ($Device) {
  $vals = @{}
  Get-Content $EnvFile | Where-Object { $_ -match '^\s*[^#].*=' } | ForEach-Object {
    $k, $v = $_ -split '=', 2; $vals[$k.Trim()] = $v.Trim().Trim('"', "'")
  }
  $devHost = $vals['C17_HOST']; if (-not $devHost) { throw "C17_HOST missing in $EnvFile" }
  $scheme = if ($Https) { 'https' } else { 'http' }
  $BaseUrl = "${scheme}://$devHost"
  $opUrl = "https://$devHost/local/c17timer/op/"
  $cfg = New-TemporaryFile
  $p = $vals['C17_PASS'] -replace '\\', '\\' -replace '"', '\"'
  Set-Content -Path $cfg -Value "user = `"$($vals['C17_USER']):$p`"" -Encoding ascii
  $curlBase += @('--anyauth', '-K', $cfg.FullName)
  if ($Insecure) { $curlBase += '-k' }
}
if (-not $opUrl) { $opUrl = "$BaseUrl/local/c17timer/op/" }
$api = "$BaseUrl/local/c17timer/admin/api"   # replacing a running show's schedule needs the admin path

function Invoke-DemoApi([string]$Path, $Body, [string]$Csrf) {
  $a = $curlBase + @()
  $bodyFile = $null
  if ($null -ne $Body) {
    $bodyFile = New-TemporaryFile
    [IO.File]::WriteAllText($bodyFile.FullName, (ConvertTo-Json $Body -Depth 6 -Compress), $utf8)
    $a += @('-X', 'POST', '-H', 'Content-Type: application/json', '-H', "X-CSRF-Token: $Csrf", '--data-binary', "@$($bodyFile.FullName)")
  }
  try { $out = (& curl.exe @a "$api/$Path") -join "`n" }
  finally { if ($bodyFile) { Remove-Item $bodyFile.FullName -Force -ErrorAction SilentlyContinue } }
  try { return ($out | ConvertFrom-Json) }
  catch {
    $snippet = if ($out) { $out.Substring(0, [Math]::Min(300, $out.Length)) } else { '(no answer)' }
    throw "Unexpected answer from $api/$($Path): $snippet"
  }
}

function ConvertTo-CsvField([string]$s) { '"' + ($s -replace '"', '""') + '"' }

try {
  [Console]::OutputEncoding = $utf8
  $session = Invoke-DemoApi 'session'
  if (-not $session.csrf_token) { throw "No CSRF token from $api/session: this account needs the admin role." }
  $snap = Invoke-DemoApi 'snapshot'
  if ($snap.agenda -and $snap.agenda.time_zone) { $TimeZone = $snap.agenda.time_zone }

  # Anchor on the server's clock (agenda time zone), to the minute.
  $now = [DateTimeOffset]::Parse($session.server_time)
  $t0 = New-Object DateTimeOffset($now.Year, $now.Month, $now.Day, $now.Hour, $now.Minute, 0, $now.Offset)
  # A CSV row cannot run past midnight, so the agenda stays inside today:
  # slots are cut to 00:00-23:59 and any left shorter than two minutes are dropped.
  $dayStart = New-Object DateTimeOffset($now.Year, $now.Month, $now.Day, 0, 0, 0, $now.Offset)
  $dayEnd = $dayStart.AddMinutes(23 * 60 + 59)

  # start (minutes from now), length (minutes), title, presenter, type, notes
  $plan = @(
    @(-12, 19, 'Pipeline review', 'Jordan Ellis', 'talk', ''),
    @(  7, 20, 'Live demo: new quoting tool', 'Mark Johnson', 'talk', ''),
    @( 27, 15, 'Coffee break', '', 'break', ''),
    @( 42, 30, 'Customer panel', 'Mark Silva', 'talk', 'Three customers on stage; handheld mics'),
    @( 80,  6, 'Lightning: partner wins', 'Priya Raman', 'talk', ''),
    @( 86,  6, 'Lightning: pricing experiments', 'Rosa Martinez', 'talk', ''),
    @( 92,  6, 'Lightning: support insights', 'Chen Wei', 'talk', ''),
    @( 98, 30, 'Open Q&A', '', 'qa', ''),
    @(128, 10, 'Close and thanks', 'Avery Lindqvist', 'talk', '')
  )
  $slots = @(); $cut = $false
  foreach ($r in $plan) {
    $s = $t0.AddMinutes($r[0]); $e = $s.AddMinutes($r[1])
    if ($s -lt $dayStart) { $s = $dayStart; $cut = $true }
    if ($e -gt $dayEnd) { $e = $dayEnd; $cut = $true }
    if (($e - $s).TotalMinutes -lt 2) { $cut = $true; continue }
    $slots += [pscustomobject]@{ Start = $s; End = $e; Title = $r[2]; Presenter = $r[3]; Type = $r[4]; Notes = $r[5] }
  }
  if (-not ($slots | Where-Object { $_.End -gt $now.AddMinutes(1) })) {
    throw 'Too close to midnight for a demo agenda (a slot cannot run past midnight). Run this again after midnight.'
  }
  $lines = @('date,start,end,title,presenter,type,notes')
  foreach ($x in $slots) {
    $lines += (@($x.Start.ToString('yyyy-MM-dd'), $x.Start.ToString('HH:mm'), $x.End.ToString('HH:mm')) +
      (@($x.Title, $x.Presenter, $x.Type, $x.Notes) | ForEach-Object { ConvertTo-CsvField $_ })) -join ','
  }
  $csv = ($lines -join "`n") + "`n"
  $label = "2027 Sales Strategy Meeting (demo from $($t0.ToString('HH:mm')))"

  $v = Invoke-DemoApi 'cmd/validate_import' @{ csv = $csv; time_zone = $TimeZone; label = $label; filename = 'demo-agenda.csv' } $session.csrf_token
  if (-not $v.ok) { throw "validate_import refused: $($v.error.message)" }
  if (-not $v.result.valid) {
    $v.result.errors | ForEach-Object { Write-Warning "row $($_.row): $($_.message)" }
    throw 'The demo agenda did not validate.'
  }
  $apply = Invoke-DemoApi 'cmd/apply_import' @{ import_token = $v.result.import_token; replace_live = $true; request_id = "demo-$([guid]::NewGuid().ToString('N'))" } $session.csrf_token
  if (-not $apply.ok) { throw "apply_import refused: $($apply.error.message)" }

  Write-Host "$($apply.result.summary) Revision $($apply.result.revision)."
  foreach ($x in $slots) {
    $who = if ($x.Presenter) { " ($($x.Presenter))" } else { '' }
    Write-Host ('  {0}-{1}  {2}{3}' -f $x.Start.ToString('HH:mm'), $x.End.ToString('HH:mm'), $x.Title, $who)
  }
  if ($cut) { Write-Host 'Cut to fit today: a slot cannot run past midnight.' }
  $state = if ($apply.result.runtime.armed) { 'Armed: the C17 follows this schedule now.' } else { 'Disarmed: arm the show to drive the C17.' }
  Write-Host $state
  Write-Host "Moderator: $opUrl"
} finally {
  [Console]::OutputEncoding = $prevEncoding
  if ($cfg) { Remove-Item $cfg -Force -ErrorAction SilentlyContinue }
}
