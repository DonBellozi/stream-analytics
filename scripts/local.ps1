$ErrorActionPreference = 'Stop'
$PSNativeCommandUseErrorActionPreference = $true
Set-Location (Split-Path -Parent $PSScriptRoot)
$evidence = (New-Item -ItemType Directory -Force evidence).FullName
$bin = (New-Item -ItemType Directory -Force .work).FullName
$env:HTTP_ADDR = '127.0.0.1:18080'
$env:PPROF = '1'
go version | Tee-Object "$evidence/go-version.txt"
go test -v -count=1 ./... | Tee-Object "$evidence/go-test.txt"
go vet ./... 2>&1 | Out-File "$evidence/go-vet.txt"
Add-Content "$evidence/go-vet.txt" "go vet exit code: $LASTEXITCODE"
go build -o "$bin/stream.exe" .
go build -o "$bin/load.exe" ./cmd/load
$goApp = Start-Process -FilePath "$bin/stream.exe" -PassThru -WindowStyle Hidden -RedirectStandardError "$evidence/service.log"
try {
    $base = 'http://127.0.0.1:18080'
    $ready = $false
    for ($i = 0; $i -lt 25; $i++) {
        try {
            $ready = (Invoke-WebRequest -NoProxy "$base/healthz" -TimeoutSec 1).StatusCode -eq 204
            if ($ready) { break }
        } catch { $readinessError = $_.Exception.Message; Start-Sleep -Milliseconds 200 }
    }
    if (!$ready) {
        curl.exe --noproxy '*' -sv --max-time 3 "$base/healthz"
        throw "Local stream service did not become ready. $readinessError"
    }
    $before = Invoke-WebRequest -NoProxy "$base/metrics"
    $before.Content | Set-Content "$evidence/metrics-before.txt"
    $sample = @{timestamp = [DateTimeOffset]::UtcNow.ToString('o'); cpu = 42; rps = 100} | ConvertTo-Json -Compress
    Invoke-RestMethod -NoProxy "$base/metrics" -Method Post -ContentType 'application/json' -Body $sample |
        ConvertTo-Json | Set-Content "$evidence/api-post.json"
    & "$bin/load.exe" -url "$base/metrics" -rps 1100 -duration 30s | Tee-Object "$evidence/load-1100.json"
    (Invoke-WebRequest -NoProxy "$base/metrics").Content | Set-Content "$evidence/metrics-after-1100.txt"
    $profileArgs = @('-s', '-o', "$evidence/cpu.pprof", 'http://127.0.0.1:6060/debug/pprof/profile?seconds=30')
    $profile = Start-Process curl.exe -ArgumentList $profileArgs -PassThru -WindowStyle Hidden
    & "$bin/load.exe" -url "$base/metrics" -rps 500 -duration 5m | Tee-Object "$evidence/load-500.json"
    if ($profile.WaitForExit(35000) -and $profile.ExitCode -eq 0) {
        go tool pprof -top -nodecount=12 "$bin/stream.exe" "$evidence/cpu.pprof" | Tee-Object "$evidence/pprof.txt"
    }
    $response = Invoke-WebRequest -NoProxy "$base/analyze"
    $response.Content | Set-Content "$evidence/api-analyze.json"
    "GET /healthz => $((Invoke-WebRequest -NoProxy "$base/healthz").StatusCode)`nGET /analyze => $($response.StatusCode), X-Cache=$($response.Headers['X-Cache'])" |
        Set-Content "$evidence/http-checks.txt"
    (Invoke-WebRequest -NoProxy "$base/metrics").Content | Set-Content "$evidence/metrics-after.txt"
} finally {
    if (!$goApp.HasExited) { Stop-Process -Id $goApp.Id }
}
