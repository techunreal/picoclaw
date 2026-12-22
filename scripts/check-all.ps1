# Runs every check that a change has to pass and prints a table at the end.
#   powershell -NoProfile -ExecutionPolicy Bypass -File scripts/check-all.ps1
#   ... -Only build,vet,test     only these checks
#   ... -Skip lint,vuln          all but these
#   ... -GoExe C:\path\go.exe    when Go is not on PATH or in ..\temp\go
# Logs: build/check-logs. Exit code 1 when a check fails.
param(
    [string[]]$Only = @(),
    [string[]]$Skip = @(),
    [string]$GoExe = ""
)

$ErrorActionPreference = "Stop"

# One place for the tool versions. golangci-lint must be built with the Go version
# below; older releases cannot read what Go 1.27 writes.
$goToolchain = "go1.27.5"
$golangciVersion = "v2.16.0"
$govulncheckVersion = "v1.11.0"
$tags = "goolm,stdjson"

$root = Split-Path -Parent $PSScriptRoot
$frontend = Join-Path $root "web/frontend"
$logs = Join-Path $root "build/check-logs"

# "-File script.ps1 -Only a,b" passes a single string.
$Only = @($Only | ForEach-Object { $_ -split "," } | Where-Object { $_ })
$Skip = @($Skip | ForEach-Object { $_ -split "," } | Where-Object { $_ })

if (-not $GoExe) {
    $local = Join-Path (Split-Path -Parent $root) "temp/go/bin/go.exe"
    $GoExe = if (Test-Path $local) { $local } else { "go" }
}
$go = (Get-Command $GoExe -ErrorAction SilentlyContinue).Source
if (-not $go) { throw "Go not found. Pass -GoExe <path-to-go.exe> or add Go to PATH." }

# Checks in one lane run one after another; the two lanes run at the same time.
# The Go checks share a lane because each of them already uses every core.
$checks = @(
    @{ Name = "build";      Lane = "go";  Dir = $root;     Command = "`"$go`" build -tags $tags ./..." }
    @{ Name = "vet";        Lane = "go";  Dir = $root;     Command = "`"$go`" vet -tags $tags ./..." }
    @{ Name = "test";       Lane = "go";  Dir = $root;     Command = "`"$go`" test -tags $tags ./..." }
    @{ Name = "lint";       Lane = "go";  Dir = $root;     Tool = "github.com/golangci/golangci-lint/v2/cmd/golangci-lint@$golangciVersion"; Arguments = "run ./..." }
    @{ Name = "vuln";       Lane = "go";  Dir = $root;     Tool = "golang.org/x/vuln/cmd/govulncheck@$govulncheckVersion"; Arguments = "-tags $tags ./..." }
    @{ Name = "encoding";   Lane = "web"; Dir = $root;     Command = "powershell -NoProfile -ExecutionPolicy Bypass -File scripts/check-encoding.ps1" }
    @{ Name = "tsc";        Lane = "web"; Dir = $frontend; Command = "pnpm exec tsc -b" }
    @{ Name = "eslint";     Lane = "web"; Dir = $frontend; Command = "pnpm run lint" }
    @{ Name = "prettier";   Lane = "web"; Dir = $frontend; Command = "pnpm run format" }
    @{ Name = "ui-test";    Lane = "web"; Dir = $frontend; Command = "pnpm run test" }
)
foreach ($name in $Only + $Skip) {
    if ($checks.Name -notcontains $name) { throw "Unknown check '$name'. Known: $($checks.Name -join ', ')" }
}
$checks = @($checks | Where-Object { ($Only.Count -eq 0 -or $Only -contains $_.Name) -and $Skip -notcontains $_.Name })

$previousToolchain = $env:GOTOOLCHAIN
$previousBin = $env:GOBIN
$previousPath = $env:PATH
$env:GOTOOLCHAIN = $goToolchain
# govulncheck and golangci-lint call "go" themselves.
$env:PATH = "$(Split-Path -Parent $go);$env:PATH"

try {
    New-Item -ItemType Directory -Force -Path $logs | Out-Null

    # Tools are kept per version outside the repository and built only once.
    $toolRoot = Join-Path (& $go env GOPATH) "picoclaw-tools"
    foreach ($check in $checks | Where-Object { $_.Tool }) {
        $name = ($check.Tool -split "@")[0].Split("/")[-1]
        $env:GOBIN = Join-Path $toolRoot "$name-$(($check.Tool -split '@')[1])-$goToolchain"
        $exe = Join-Path $env:GOBIN "$name.exe"
        if (-not (Test-Path $exe)) {
            Write-Host "Installing $($check.Tool)"
            & $go install $check.Tool
            if ($LASTEXITCODE -ne 0) { throw "Could not install $($check.Tool)." }
        }
        $check.Command = "`"$exe`" $($check.Arguments)"
    }

    if (($checks.Lane -contains "web") -and -not (Test-Path (Join-Path $frontend "node_modules"))) {
        Push-Location $frontend
        try {
            pnpm install --frozen-lockfile
            if ($LASTEXITCODE -ne 0) { throw "pnpm install failed." }
        } finally { Pop-Location }
    }

    $queues = @{}
    foreach ($lane in $checks.Lane | Select-Object -Unique) {
        $queues[$lane] = [System.Collections.Queue]@($checks | Where-Object { $_.Lane -eq $lane })
    }
    $running = @{}
    while ($running.Count -gt 0 -or @($queues.Values | Where-Object { $_.Count -gt 0 }).Count -gt 0) {
        foreach ($lane in @($queues.Keys)) {
            $current = $running[$lane]
            if ($current) {
                if (-not $current.Process.HasExited) { continue }
                $current.Process.WaitForExit()
                $current.Passed = $current.Process.ExitCode -eq 0
                $current.Seconds = [int]$current.Watch.Elapsed.TotalSeconds
                $running.Remove($lane)
                $word = if ($current.Passed) { "passed" } else { "FAILED" }
                Write-Host ("{0,-9} {1} ({2} s)" -f $current.Name, $word, $current.Seconds)
            }
            if ($queues[$lane].Count -eq 0) { continue }
            $next = $queues[$lane].Dequeue()
            $next.Log = Join-Path $logs "$($next.Name).log"
            $info = New-Object System.Diagnostics.ProcessStartInfo
            $info.FileName = $env:ComSpec
            # cmd removes the outer quotes and runs the rest unchanged.
            $info.Arguments = "/d /s /c `"$($next.Command) > `"$($next.Log)`" 2>&1`""
            $info.WorkingDirectory = $next.Dir
            $info.UseShellExecute = $false
            $next.Watch = [System.Diagnostics.Stopwatch]::StartNew()
            $next.Process = [System.Diagnostics.Process]::Start($info)
            $running[$lane] = $next
        }
        Start-Sleep -Milliseconds 200
    }
} finally {
    $env:GOTOOLCHAIN = $previousToolchain
    $env:GOBIN = $previousBin
    $env:PATH = $previousPath
}

$failed = @($checks | Where-Object { -not $_.Passed })
foreach ($check in $failed) {
    Write-Host ""
    Write-Host "--- $($check.Name): $($check.Log)" -ForegroundColor Red
    $lines = @(Get-Content $check.Log -Encoding UTF8)
    # go test prints one line per package; show the failures, not the passes.
    if ($check.Name -eq "test") { $lines = @($lines | Where-Object { $_ -match "FAIL|panic:|_test\.go:\d+:|cannot|undefined" }) }
    $lines | Select-Object -Last 25 | ForEach-Object { Write-Host "  $_" }
}

Write-Host ""
Write-Host "Check      Result   Time"
Write-Host "---------  ------  -----"
foreach ($check in $checks) {
    $color = if ($check.Passed) { "Green" } else { "Red" }
    $word = if ($check.Passed) { "passed" } else { "FAILED" }
    Write-Host ("{0,-9}  {1,-6}  {2,3} s" -f $check.Name, $word, $check.Seconds) -ForegroundColor $color
}
if ($failed.Count -gt 0) { exit 1 }
exit 0
