# Builds ClaudeUsageBar.exe, fetches the official x64 WebView2Loader.dll from the
# Microsoft.Web.WebView2 NuGet package, and zips both into dist\.
#
#   ./build.ps1                       # latest WebView2 SDK
#   ./build.ps1 -WebView2Version 1.0.2903.40

param([string]$WebView2Version = "")

$ErrorActionPreference = "Stop"
$root = $PSScriptRoot
$distRoot = Join-Path $root "dist"
$dist = Join-Path $distRoot "ClaudeUsageBar"

if (Test-Path $distRoot) { Remove-Item -Recurse -Force $distRoot }
New-Item -ItemType Directory -Force -Path $dist | Out-Null

Write-Host "Building ClaudeUsageBar.exe..."
$env:GOOS = "windows"; $env:GOARCH = "amd64"; $env:CGO_ENABLED = "0"
Push-Location $root
try {
    go build -trimpath -ldflags "-H windowsgui -s -w" -o (Join-Path $dist "ClaudeUsageBar.exe") .
    if ($LASTEXITCODE -ne 0) { throw "go build failed" }
} finally { Pop-Location }

Write-Host "Fetching WebView2Loader.dll from NuGet..."
$url = "https://www.nuget.org/api/v2/package/Microsoft.Web.WebView2"
if ($WebView2Version) { $url += "/$WebView2Version" }
$tmp = Join-Path ([IO.Path]::GetTempPath()) ("wv2-" + [guid]::NewGuid())
New-Item -ItemType Directory -Path $tmp | Out-Null
try {
    $pkg = Join-Path $tmp "webview2.zip"
    Invoke-WebRequest -Uri $url -OutFile $pkg -UseBasicParsing
    Expand-Archive -Path $pkg -DestinationPath (Join-Path $tmp "pkg")
    $dll = Join-Path $tmp "pkg\runtimes\win-x64\native\WebView2Loader.dll"
    if (-not (Test-Path $dll)) { throw "WebView2Loader.dll not found in package" }
    Copy-Item $dll $dist
    $lic = Join-Path $tmp "pkg\LICENSE.txt"
    if (Test-Path $lic) { Copy-Item $lic (Join-Path $dist "WebView2-LICENSE.txt") }
} finally {
    Remove-Item -Recurse -Force $tmp -ErrorAction SilentlyContinue
}

Copy-Item (Join-Path $root "README.md"), (Join-Path $root "LICENSE") $dist

$zip = Join-Path $distRoot "ClaudeUsageBar-win-x64.zip"
Compress-Archive -Path $dist -DestinationPath $zip -Force
Write-Host "Done: $zip"
