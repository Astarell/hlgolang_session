param(
    [string]$Profile = "iot",
    [int]$Cpus = 4,
    [string]$Memory = "8192mb",
    [string]$Image = "iot-analytics:local"
)

$ErrorActionPreference = "Stop"
$env:PATH = (Resolve-Path ".tools\bin").Path + ";" + $env:PATH

$status = & minikube -p $Profile status --format "{{.Host}}" 2>$null
if ($LASTEXITCODE -ne 0 -or $status -notmatch "Running") {
    & minikube start -p $Profile --driver=docker --cpus=$Cpus --memory=$Memory --disk-size=20g
}

& minikube -p $Profile addons enable ingress
& minikube -p $Profile addons enable metrics-server

& minikube -p $Profile image build -t $Image .

& kubectl apply -f deployments/k8s/namespace.yaml
& kubectl apply -f deployments/k8s/redis-secret.yaml
& kubectl apply -f deployments/k8s/app-config.yaml
& kubectl apply -f deployments/k8s/serviceaccount.yaml
& kubectl apply -f deployments/k8s/app-service.yaml

& helm repo add prometheus-community https://prometheus-community.github.io/helm-charts --force-update
& helm repo add grafana https://grafana.github.io/helm-charts --force-update
& helm repo update

& helm upgrade --install redis oci://registry-1.docker.io/bitnamicharts/redis -n simple-service -f deployments/helm/redis-values.yaml --wait --timeout 10m

& kubectl apply -f deployments/k8s/app-deployment.yaml
& kubectl apply -f deployments/k8s/app-ingress.yaml
& kubectl apply -f deployments/k8s/app-hpa.yaml
& kubectl apply -f deployments/k8s/app-pdb.yaml

& helm upgrade --install prometheus prometheus-community/prometheus -n simple-service -f deployments/helm/prometheus-values.yaml --wait --timeout 10m
& helm upgrade --install grafana grafana/grafana -n simple-service -f deployments/helm/grafana-values.yaml --wait --timeout 10m

Get-ChildItem observability/grafana/dashboards/*.json | ForEach-Object {
    $name = "grafana-dashboard-" + $_.BaseName
    & kubectl create configmap $name -n simple-service --from-file="$($_.Name)=$($_.FullName)" --dry-run=client -o yaml | kubectl apply -f -
    & kubectl label configmap $name -n simple-service grafana_dashboard=1 --overwrite
    & kubectl annotate configmap $name -n simple-service grafana_folder=IoT --overwrite
}

& kubectl rollout status deployment/iot-analytics -n simple-service --timeout=300s
& kubectl get pods,svc,hpa,ingress -n simple-service

Write-Output "Ingress: http://iot.local"
Write-Output "Run: kubectl port-forward -n ingress-nginx svc/ingress-nginx-controller 18080:80"
Write-Output "Grafana: kubectl port-forward -n simple-service svc/grafana 13000:80"
Write-Output "Prometheus: kubectl port-forward -n simple-service svc/prometheus-server 19090:80"
Write-Output "Alertmanager: kubectl port-forward -n simple-service svc/prometheus-alertmanager 19093:9093"
