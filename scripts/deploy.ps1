param([string]$Profile = 'stream-lab', [string]$RedisChart = '23.1.3')
$ErrorActionPreference = 'Stop'
. "$PSScriptRoot/native.ps1"
Set-Location (Split-Path -Parent $PSScriptRoot)
$ns = 'stream-lab'
New-Item -ItemType Directory -Force evidence | Out-Null
Start-Transcript -Path evidence/deploy.log
try {
    Assert-DeployTools
    Invoke-Native docker version
    Invoke-Native minikube start -p $Profile --driver=docker --cpus=2 --memory=4096
    Invoke-Native minikube addons enable metrics-server -p $Profile
    $namespaceManifest = Invoke-Native kubectl --context $Profile create namespace $ns --dry-run=client -o yaml
    Apply-KubeManifest $Profile $namespaceManifest
    Invoke-Native docker build -t stream-analytics:1.0.0 .
    Invoke-Native docker image inspect stream-analytics:1.0.0 --format '{{.Size}}'
    Invoke-Native minikube image load stream-analytics:1.0.0 -p $Profile --overwrite=true
    Invoke-Native helm upgrade --install stream-redis oci://registry-1.docker.io/bitnamicharts/redis `
        --version $RedisChart --kube-context $Profile -n $ns -f k8s/redis-values.yaml --wait --timeout 5m
    Invoke-Native helm upgrade --install stream-nginx oci://ghcr.io/nginx/charts/nginx-ingress `
        --version 2.9.1 --kube-context $Profile -n $ns --set controller.service.type=ClusterIP `
        --set controller.ingressClass.name=nginx --set controller.service.name=stream-nginx --wait --timeout 5m
    Invoke-Native kubectl --context $Profile -n $ns apply --dry-run=server -f k8s/app.yaml
    Invoke-Native kubectl --context $Profile -n $ns apply -f k8s/app.yaml
    Invoke-Native kubectl --context $Profile -n $ns rollout status deployment/stream --timeout=180s
    Invoke-Native helm upgrade --install stream-prom oci://ghcr.io/prometheus-community/charts/prometheus `
        --kube-context $Profile -n $ns -f k8s/prometheus-values.yaml --wait --timeout 5m
    $dashboards = Invoke-Native kubectl --context $Profile -n $ns create configmap stream-dashboards `
        --from-file=monitoring/dashboards --dry-run=client -o yaml
    Apply-KubeManifest $Profile $dashboards
    Invoke-Native kubectl --context $Profile -n $ns label configmap stream-dashboards grafana_dashboard=1 --overwrite
    Invoke-Native helm upgrade --install stream-grafana oci://ghcr.io/grafana-community/helm-charts/grafana `
        --kube-context $Profile -n $ns -f k8s/grafana-values.yaml --wait --timeout 5m
    $loadScript = Invoke-Native kubectl --context $Profile -n $ns create configmap stream-k6 `
        --from-file=test.js=load/test.js --dry-run=client -o yaml
    Apply-KubeManifest $Profile $loadScript
    Invoke-Native kubectl --context $Profile -n $ns get 'deployment,pods,service,ingress,hpa' -o wide
    Invoke-Native kubectl --context $Profile get apiservice v1beta1.metrics.k8s.io
    Invoke-Native helm list --kube-context $Profile -n $ns
} finally {
    Stop-Transcript
}
