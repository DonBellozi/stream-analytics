$OutputEncoding = [System.Text.UTF8Encoding]::new($false)
[Console]::OutputEncoding = $OutputEncoding

$projectRoot = Split-Path -Parent $PSScriptRoot
$projectTools = Join-Path $projectRoot '.work/tools'
$helmTools = Join-Path $projectTools 'windows-amd64'
$env:Path = "$projectTools;$helmTools;$env:Path"

function Assert-DeployTools {
    $missing = @('docker', 'kubectl', 'minikube', 'helm' | Where-Object {
        -not (Get-Command $_ -CommandType Application -ErrorAction SilentlyContinue)
    })
    if ($missing) {
        throw "Missing tools: $($missing -join ', '). For Minikube and Helm run .\scripts\install-tools.ps1. Docker and kubectl must be available in PATH."
    }
}

function Invoke-Native {
    $program = $args[0]
    $arguments = @($args | Select-Object -Skip 1)
    & $program @arguments
    if ($LASTEXITCODE -ne 0) {
        throw "$program $($arguments -join ' ') failed with exit code $LASTEXITCODE"
    }
}

function Apply-KubeManifest {
    param([string]$Context, [string[]]$Manifest, [string]$Namespace)
    $arguments = @('--context', $Context)
    if ($Namespace) { $arguments += @('-n', $Namespace) }
    $Manifest | & kubectl @arguments apply -f -
    if ($LASTEXITCODE -ne 0) {
        throw "kubectl apply failed with exit code $LASTEXITCODE"
    }
}
