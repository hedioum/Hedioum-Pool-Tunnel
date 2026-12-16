# Pictures of the Windows app for the documentation, on a disposable CI runner: every
# screen from made-up data (the app's "--shots" mode, see apps/mobile/lib/shots.dart: it
# asks the service nothing and changes nothing), then the installer's first page, which
# is closed before it installs anything.
# Usage: windows-shots.ps1 WINDOW_DIR SETUP_EXE OUTDIR NAME   (NAME: windows-2022, …)
param([string]$Window, [string]$Setup, [string]$Out, [string]$Name)
$ErrorActionPreference = "Continue"
if (-not $env:CI -or -not $env:GITHUB_RUN_ID) { throw "only for a disposable CI machine" }
New-Item -ItemType Directory -Force $Out | Out-Null
$Out = (Resolve-Path $Out).Path
$failed = 0

$app = Start-Process (Join-Path (Resolve-Path $Window).Path "Hedioum.exe") -ArgumentList "--shots", "`"$Out`"", "--shots-name", $Name -PassThru
if (-not $app.WaitForExit(20 * 60 * 1000)) { Write-Host "the app's pictures took too long"; Stop-Process -Id $app.Id -Force; $failed = 1 }
$made = (Get-ChildItem $Out -Filter "$Name-*.png").Count
Write-Host "$made pictures from the app"
if ($made -lt 100) { $failed = 1 }

Add-Type -AssemblyName System.Windows.Forms, System.Drawing
function Screen([string]$file) {
	$b = [System.Windows.Forms.Screen]::PrimaryScreen.Bounds
	$bmp = New-Object System.Drawing.Bitmap $b.Width, $b.Height
	[System.Drawing.Graphics]::FromImage($bmp).CopyFromScreen($b.Location, [System.Drawing.Point]::Empty, $b.Size)
	$bmp.Save($file); $bmp.Dispose()
}

# Inno Setup runs its pages from a copy in a temporary folder; both are stopped.
$setup = Start-Process (Resolve-Path $Setup).Path -PassThru
Start-Sleep 10
Screen (Join-Path $Out "$Name-en-light-95-installer.png")
Get-Process | Where-Object { $_.Path -like "$env:TEMP\is-*" } | Stop-Process -Force -ErrorAction SilentlyContinue
Stop-Process -Id $setup.Id -Force -ErrorAction SilentlyContinue
Wait-Process -Id $setup.Id -Timeout 20 -ErrorAction SilentlyContinue
exit $failed
