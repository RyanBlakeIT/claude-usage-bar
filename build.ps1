# Builds ClaudeUsageBar.exe for each requested architecture, fetches the matching
# official WebView2Loader.dll from the Microsoft.Web.WebView2 NuGet package, and
# zips each into dist\ClaudeUsageBar-win-<arch>.zip.
#
#   ./build.ps1                            # x64 and arm64, latest WebView2 SDK
#   ./build.ps1 -Arch arm64                # just one architecture
#   ./build.ps1 -WebView2Version 1.0.2903.40
#   ./build.ps1 -Version 1.2.0             # version stamped into the exe
#
# The app icon and version info come from winres\ and are compiled into
# rsrc_windows_<arch>.syso files with go-winres, which `go build` links in.

param(
    [ValidateSet("x64", "arm64")]
    [string[]]$Arch = @("x64", "arm64"),
    [string]$WebView2Version = "",
    [string]$Version = ""
)

$ErrorActionPreference = "Stop"
$root = $PSScriptRoot
$distRoot = Join-Path $root "dist"
$goArch = @{ "x64" = "amd64"; "arm64" = "arm64" }

if (Test-Path $distRoot) { Remove-Item -Recurse -Force $distRoot }
New-Item -ItemType Directory -Force -Path $distRoot | Out-Null

# Version: -Version, else the tag being built in GitHub Actions, else 0.0.0.
if (-not $Version -and $env:GITHUB_REF_TYPE -eq "tag") { $Version = $env:GITHUB_REF_NAME }
$Version = $Version.TrimStart("v", "V")
if ($Version -notmatch '^\d+(\.\d+){0,3}$') { $Version = "0.0.0" }

Write-Host "Embedding icon and version info ($Version)..."
Get-ChildItem -Path $root -Filter "rsrc_windows_*.syso" | Remove-Item -Force
$goWinres = "github.com/tc-hib/go-winres@v0.3.3"
$winArchs = ($Arch | ForEach-Object { $goArch[$_] }) -join ","
Push-Location $root
try {
    go run $goWinres make --in winres/winres.json --out rsrc --arch $winArchs `
        --product-version $Version --file-version $Version
    if ($LASTEXITCODE -ne 0) { throw "go-winres failed" }
} finally { Pop-Location }

# The NuGet package carries the loader for every architecture; download it once.
Write-Host "Fetching Microsoft.Web.WebView2 from NuGet..."
$url = "https://www.nuget.org/api/v2/package/Microsoft.Web.WebView2"
if ($WebView2Version) { $url += "/$WebView2Version" }
$tmp = Join-Path ([IO.Path]::GetTempPath()) ("wv2-" + [guid]::NewGuid())
New-Item -ItemType Directory -Path $tmp | Out-Null

try {
    $pkgZip = Join-Path $tmp "webview2.zip"
    $pkg = Join-Path $tmp "pkg"
    Invoke-WebRequest -Uri $url -OutFile $pkgZip -UseBasicParsing
    Expand-Archive -Path $pkgZip -DestinationPath $pkg

    foreach ($a in $Arch) {
        $stage = Join-Path $distRoot $a
        $dist = Join-Path $stage "ClaudeUsageBar"
        New-Item -ItemType Directory -Force -Path $dist | Out-Null

        Write-Host "Building ClaudeUsageBar.exe ($a)..."
        $env:GOOS = "windows"; $env:GOARCH = $goArch[$a]; $env:CGO_ENABLED = "0"
        Push-Location $root
        try {
            go build -trimpath -ldflags "-H windowsgui -s -w" -o (Join-Path $dist "ClaudeUsageBar.exe") .
            if ($LASTEXITCODE -ne 0) { throw "go build failed ($a)" }
        } finally { Pop-Location }

        $dll = Join-Path $pkg "runtimes\win-$a\native\WebView2Loader.dll"
        if (-not (Test-Path $dll)) { throw "WebView2Loader.dll ($a) not found in package" }
        Copy-Item $dll $dist
        $lic = Join-Path $pkg "LICENSE.txt"
        if (Test-Path $lic) { Copy-Item $lic (Join-Path $dist "WebView2-LICENSE.txt") }
        Copy-Item (Join-Path $root "README.md"), (Join-Path $root "LICENSE") $dist

        $zip = Join-Path $distRoot "ClaudeUsageBar-win-$a.zip"
        Compress-Archive -Path $dist -DestinationPath $zip -Force
        Write-Host "Done: $zip"
    }
} finally {
    Remove-Item -Recurse -Force $tmp -ErrorAction SilentlyContinue
    Remove-Item Env:GOARCH -ErrorAction SilentlyContinue
}
