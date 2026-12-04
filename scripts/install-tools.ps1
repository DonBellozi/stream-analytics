$ErrorActionPreference = 'Stop'
$ProgressPreference = 'SilentlyContinue'

$projectRoot = Split-Path -Parent $PSScriptRoot
$tools = (New-Item -ItemType Directory -Force (Join-Path $projectRoot '.work/tools')).FullName
$minikube = Join-Path $tools 'minikube.exe'
$minikubeDownload = Join-Path $tools 'minikube.exe.download'
$helmZip = Join-Path $tools 'helm-v3.22.1.zip'
$helm = Join-Path $tools 'windows-amd64/helm.exe'

function Save-VerifiedDownload {
    param([string]$Uri, [string]$Destination, [string]$Sha256)

    if ((Test-Path -LiteralPath $Destination -PathType Leaf) -and
        (Get-FileHash -LiteralPath $Destination -Algorithm SHA256).Hash -eq $Sha256) {
        return
    }

    Write-Host "Downloading $Uri"
    Invoke-WebRequest -UseBasicParsing -Uri $Uri -OutFile $Destination
    $actualSha256 = (Get-FileHash -LiteralPath $Destination -Algorithm SHA256).Hash
    if ($actualSha256 -ne $Sha256) {
        throw "SHA-256 mismatch for $Uri. Expected $Sha256, got $actualSha256."
    }
}

if (-not (Test-Path -LiteralPath $minikube -PathType Leaf)) {
    Save-VerifiedDownload -Uri 'https://github.com/kubernetes/minikube/releases/download/v1.39.0/minikube-windows-amd64.exe' `
        -Destination $minikubeDownload -Sha256 '776386465ded2cf610ae397fe302de32c44d12134b5ce7ce98ab05bd7713b360'
    Move-Item -LiteralPath $minikubeDownload -Destination $minikube
}

if (-not (Test-Path -LiteralPath $helm -PathType Leaf)) {
    Save-VerifiedDownload -Uri 'https://get.helm.sh/helm-v3.22.1-windows-amd64.zip' `
        -Destination $helmZip -Sha256 '32ce9f4509b81782c9740898c43946e1f97c4d93ec5d10222c9b6eeec21ea043'
    Expand-Archive -LiteralPath $helmZip -DestinationPath $tools -Force
}

. "$PSScriptRoot/native.ps1"
Invoke-Native $minikube version
Invoke-Native $helm version --short
