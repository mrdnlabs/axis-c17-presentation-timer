<#
.SYNOPSIS
  Builds the C17 Presenter Timer .eap with Docker (official ACAP Native SDK image).
.EXAMPLE
  ./scripts/build-acap.ps1                          # aarch64, SDK 12.11.1 (AXIS OS 12.11+)
  ./scripts/build-acap.ps1 -SdkVersion 13.0.0 -UbuntuVersion 26.04   # AXIS OS 13
  ./scripts/build-acap.ps1 -Vendor "Your Org" -VendorId 0a1b2c3d4e -AppId 123456   # for signing: values from the ACAP Service Portal
#>
param(
  [ValidateSet('aarch64', 'armv7hf')] [string]$Arch = 'aarch64',
  [string]$SdkVersion = '12.11.1',
  [string]$UbuntuVersion = '24.04',
  [string]$Version = (Get-Content (Join-Path $PSScriptRoot '..\VERSION') -Raw).Trim(),
  [ValidatePattern('^[^/&\\"]+$')] [string]$Vendor = 'Unsigned development build',
  [ValidatePattern('^[0-9a-f]{10}$')] [string]$VendorId = 'c17d000001',
  [ValidatePattern('^[0-9]*$')] [string]$AppId = ''
)
$ErrorActionPreference = 'Stop'
$root = Resolve-Path (Join-Path $PSScriptRoot '..')
$out = Join-Path $root 'dist'
New-Item -ItemType Directory -Force $out | Out-Null
Get-ChildItem $out -Filter '*.eap' | Remove-Item -Force
Push-Location $root
try {
  # Docker writes progress to stderr; judge success by the exit code only.
  $ErrorActionPreference = 'Continue'
  & docker build --no-cache --progress=plain --target export --output "type=local,dest=$out" `
    --build-arg ARCH=$Arch --build-arg SDK_VERSION=$SdkVersion --build-arg UBUNTU_VERSION=$UbuntuVersion `
    --build-arg VERSION=$Version --build-arg "VENDOR=$Vendor" --build-arg VENDOR_ID=$VendorId --build-arg "APP_ID=$AppId" . 2>&1 |
    ForEach-Object { "$_" } | Select-String -Pattern 'ERROR|error|acap-build|eap|DONE \d|test|ok ' -SimpleMatch:$false | ForEach-Object { $_.Line }
  $code = $LASTEXITCODE
  $ErrorActionPreference = 'Stop'
  if ($code -ne 0) { throw "docker build failed ($code)" }
} finally { Pop-Location }
$eap = Get-ChildItem $out -Filter '*.eap' | Select-Object -First 1
if (-not $eap) { throw 'no .eap produced' }
Write-Host "Built $($eap.FullName) ($([math]::Round($eap.Length/1MB,1)) MB)"
Write-Host 'Packaged manifest:'
Get-Content (Join-Path $out 'manifest.packaged.json')
