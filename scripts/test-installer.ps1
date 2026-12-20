# Installs Deskmotive silently, checks everything the installer promises,
# then uninstalls and checks it cleaned up. Runs on a Windows CI runner.
#   pwsh scripts/test-installer.ps1 -Setup dist/Deskmotive-Setup-windows-amd64.exe -Version 1.2.3
param(
  [Parameter(Mandatory)] [string] $Setup,
  [Parameter(Mandatory)] [string] $Version
)
$ErrorActionPreference = 'Stop'
$dir = Join-Path $env:ProgramFiles 'Deskmotive'
$key = 'HKLM:\Software\Microsoft\Windows\CurrentVersion\Uninstall\Deskmotive'
$menu = Join-Path $env:ProgramData 'Microsoft\Windows\Start Menu\Programs\Deskmotive\Deskmotive.lnk'
function Check($ok, $what) { if (-not $ok) { throw "FAILED: $what" } ; Write-Host "ok   $what" }

Write-Host "== install"
$p = Start-Process -FilePath $Setup -ArgumentList '/S' -Wait -PassThru
Check ($p.ExitCode -eq 0) "installer exits 0 (got $($p.ExitCode))"
foreach ($f in 'Deskmotive.exe', 'ffmpeg.exe', 'Uninstall.exe', 'LICENSE.txt', 'FFMPEG-LICENSE.txt', 'FFMPEG-SOURCE.txt') {
  Check (Test-Path (Join-Path $dir $f)) "installed $f"
}
$v = (& (Join-Path $dir 'Deskmotive.exe') --version) -join ''
Check ($v -eq "deskmotive $Version") "version is $Version (got '$v')"
$enc = (& (Join-Path $dir 'ffmpeg.exe') -hide_banner -encoders 2>$null) -join "`n"
foreach ($e in 'libx264', 'h264_amf', 'h264_nvenc', 'h264_qsv', 'h264_mf') { Check ($enc -match $e) "bundled FFmpeg has $e" }
$reg = Get-ItemProperty $key
Check ($reg.DisplayVersion -eq $Version) "Apps & features lists $Version"
Check ($reg.QuietUninstallString -like '*Uninstall.exe*') "quiet uninstall registered"
Check (Test-Path $menu) "Start menu shortcut"
netsh advfirewall firewall show rule name=Deskmotive | Out-Null
Check ($LASTEXITCODE -eq 0) "firewall rule for private networks"

Write-Host "== installed copy finds its FFmpeg (Game mode available)"
$app = Start-Process -FilePath (Join-Path $dir 'Deskmotive.exe') -ArgumentList '--demo', '--no-browser', '--no-mdns', '--no-update-check', '--port', '7799' -PassThru -WindowStyle Hidden
try {
  $info = $null
  for ($i = 0; $i -lt 40 -and -not $info; $i++) {
    Start-Sleep -Milliseconds 250
    try { $info = Invoke-RestMethod http://127.0.0.1:7799/api/info } catch { }
  }
  Check ($null -ne $info) "installed Deskmotive answers on port 7799"
  Check ($info.gameMode -eq $true) "Game mode available from the install folder"
} finally {
  Stop-Process -Id $app.Id -Force -ErrorAction SilentlyContinue
}

Write-Host "== uninstall"
Start-Process -FilePath (Join-Path $dir 'Uninstall.exe') -ArgumentList '/S' -Wait | Out-Null
# The NSIS uninstaller re-runs itself from %TEMP% and returns at once.
for ($i = 0; $i -lt 120 -and (Test-Path (Join-Path $dir 'Deskmotive.exe')); $i++) { Start-Sleep -Milliseconds 500 }
Start-Sleep -Seconds 2
Check (-not (Test-Path (Join-Path $dir 'Deskmotive.exe'))) "files removed"
Check (-not (Test-Path $key)) "Apps & features entry removed"
Check (-not (Test-Path $menu)) "Start menu shortcut removed"
netsh advfirewall firewall show rule name=Deskmotive | Out-Null
Check ($LASTEXITCODE -ne 0) "firewall rule removed"
$global:LASTEXITCODE = 0
Write-Host "Installer test passed."
