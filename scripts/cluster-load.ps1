param(
    [ValidateSet('500','1100','bypass','hit')][string]$Scenario,
    [string]$Profile = 'stream-lab'
)
$ErrorActionPreference = 'Stop'
. "$PSScriptRoot/native.ps1"
Set-Location (Split-Path -Parent $PSScriptRoot)
$ns = 'stream-lab'
New-Item -ItemType Directory -Force evidence | Out-Null
$mode = 'ingest'
switch ($Scenario) {
    '500'    { $rate = '500';  $duration = '5m'; $maxSeconds = 420 }
    '1100'   { $rate = '1100'; $duration = '2m'; $maxSeconds = 240 }
    'bypass' { $rate = '150';  $duration = '20s'; $maxSeconds = 120; $mode = 'bypass' }
    'hit'    { $rate = '150';  $duration = '20s'; $maxSeconds = 120; $mode = 'hit' }
    default { throw 'Select -Scenario 500, 1100, bypass or hit' }
}
$id = "k6-$Scenario-$([DateTimeOffset]::UtcNow.ToUnixTimeSeconds())"
$job = @{
    apiVersion = 'batch/v1'; kind = 'Job'; metadata = @{name = $id}
    spec = @{
        backoffLimit = 0; ttlSecondsAfterFinished = 3600; activeDeadlineSeconds = $maxSeconds
        template = @{
            spec = @{
                restartPolicy = 'Never'
                automountServiceAccountToken = $false
                containers = @(@{
                    name = 'k6'; image = 'grafana/k6:1.8.3'; args = @('run','/test/test.js')
                    env = @(
                        @{name = 'RATE'; value = $rate}
                        @{name = 'DURATION'; value = $duration}
                        @{name = 'MODE'; value = $mode}
                    )
                    volumeMounts = @(@{name = 'code'; mountPath = '/test'; readOnly = $true})
                })
                volumes = @(@{name = 'code'; configMap = @{name = 'stream-k6'}})
            }
        }
    }
}
Apply-KubeManifest $Profile ($job | ConvertTo-Json -Depth 15) $ns
$deadline = [DateTimeOffset]::UtcNow.AddSeconds($maxSeconds + 20)
$state = $null
while ([DateTimeOffset]::UtcNow -lt $deadline) {
    [DateTimeOffset]::UtcNow.ToString('o') | Tee-Object "evidence/$id-hpa.log" -Append
    Invoke-Native kubectl --context $Profile -n $ns get hpa stream | Tee-Object "evidence/$id-hpa.log" -Append
    $state = Invoke-Native kubectl --context $Profile -n $ns get job $id -o json | Out-String | ConvertFrom-Json
    if ($state.status.succeeded -or $state.status.failed) { break }
    Start-Sleep -Seconds 10
}
Invoke-Native kubectl --context $Profile -n $ns logs "job/$id" --pod-running-timeout=30s | Tee-Object "evidence/$id.log"
Invoke-Native kubectl --context $Profile -n $ns describe hpa stream | Out-File "evidence/$id-hpa-describe.log"
if (!$state.status.succeeded) { throw "Job $id did not pass. Evidence is in evidence/$id.log" }
