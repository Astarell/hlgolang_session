# Сервис аналитики IoT

Высоконагруженный сервис на Go для приема метрик IoT и эксплуатации в Kubernetes с полноценным мониторингом.

Сервис принимает JSON-метрики по HTTP, обрабатывает их и отдает метрики Prometheus. Кеширует снимки анализа в Redis и поставляет дашбордам Grafana.

## Архитектура

```mermaid
flowchart LR
    Devices[IoT-устройства / генератор нагрузки] -->|POST /metrics JSON| Ingress[NGINX Ingress]
    Ingress --> API[Go HTTP API]
    API -->|неблокирующая отправка| Queue[(буферный канал<br/>8192)]
    Queue --> Worker[Горутина аналитики]
    Worker --> Window[Кольцевое окно<br/>50 отсчетов]
    Window --> Prediction[Предсказание по<br/>скользящему среднему]
    Window --> ZScore[Z-score по дельтам<br/>порог 2]
    Worker --> Prom[Метрики Prometheus]
    Worker --> Writer[Коалесцирующий writer<br/>100 мс]
    Writer --> Redis[(Redis<br/>latest + history)]
    Prom --> PromServer[Prometheus]
    PromServer --> Grafana[Grafana<br/>3 дашборда]
    PromServer --> Alertmanager[Alertmanager]
    Alertmanager -->|webhook| API
```

### Путь запроса

1. HTTP-обработчик проверяет `Content-Type`, размер тела, структуру JSON, timestamp, CPU и RPS.
2. Метрика нормализуется и отправляется в буферный канал.
3. Горутина аналитики обновляет кольцевой буфер на 50 отсчетов, вычисляет скользящее среднее и z-score и атомарно публикует снимок.
4. По снимку обновляются gauge- и counter-метрики Prometheus.
5. Коалесцирующий writer публикует в Redis только самый свежий снимок каждые 100 мс, поэтому 1000 запросов в секунду не превращаются в 1000 записей в Redis в секунду.
6. `/analyze` читает атомарный снимок из памяти. `/api/v1/cache/latest` читает копию из Redis.

## Аналитика

### Предсказание по скользящему среднему

Предсказание для следующего отсчета - это среднее последних 50 принятых отсчетов:

```text
prediction.cpu = mean(cpu[0..49])
prediction.rps = mean(rps[0..49])
```

Точность измеряется на следующем реальном отсчете с допуском 10% относительной ошибки.

### Детекция аномалий по z-score

```text
delta_cpu = cpu[t] - cpu[t-1]
delta_rps = rps[t] - rps[t-1]
z = (delta - mean(delta_window)) / stddev(delta_window)
```

Окно дельт - скользящее окно на 50 отсчетов. Отсчет считается аномальным, когда z-score и CPU, и RPS превышают порог 2 в одном направлении, либо когда любой из показателей экстремален (`|z| > 4`). 

## API

| Метод | Путь | Назначение |
| --- | --- | --- |
| `POST` | `/metrics` | Принять одну JSON-метрику |
| `GET` | `/metrics` | Экспозиция Prometheus |
| `GET` | `/analyze` | Текущий снимок анализа |
| `GET` | `/api/v1/analyze` | Алиас `/analyze` |
| `GET` | `/api/v1/stats` | Алиас `/analyze` |
| `GET` | `/api/v1/cache/latest` | Последний снимок из Redis |
| `POST` | `/api/v1/alerts` | Webhook от Alertmanager |
| `GET` | `/healthz` | Liveness |
| `GET` | `/readyz` | Readiness |
| `GET` | `/` | Метаданные сервиса |

### Пример `/analyze`

```bash
curl -sS http://127.0.0.1:18080/analyze
```

```json
{
  "window_size": 50,
  "window_count": 50,
  "min_samples": 10,
  "samples_processed": 1200,
  "anomalies_total": 3,
  "anomaly_rate": 0.0025,
  "anomaly": false,
  "anomaly_threshold": 2,
  "last": {"timestamp": "2026-12-03T10:00:00Z", "cpu": 42.5, "rps": 750},
  "rolling_average": {"cpu": 44.1, "rps": 742.3},
  "prediction": {"cpu": 44.1, "rps": 742.3},
  "stddev": {"cpu": 2.8, "rps": 31.4},
  "zscore": {"cpu": 0.4, "rps": -0.2},
  "updated_at": "2026-12-03T10:00:00Z"
}
```

## Быстрый старт с Docker Compose

```bash
docker compose up -d --build
```

Запускаются сервисы:

| Сервис | URL |
| --- | --- |
| Приложение | http://127.0.0.1:18080 |
| pprof | http://127.0.0.1:16060/debug/pprof/ |
| Prometheus | http://127.0.0.1:19090 |
| Alertmanager | http://127.0.0.1:19093 |
| Grafana | http://127.0.0.1:13000 (`admin` / `iot-grafana-admin`) |
| Redis | `127.0.0.1:16379` |

## Тесты и бенчмарки

```bash
go test ./... -count=1
go vet ./...
go test ./internal/analytics -run '^$' -bench . -benchmem -count=3
go test ./... -cover
```

### Точность на синтетике

```bash
go run ./cmd/statscheck -points 10000 -seed 42 -noise 4 -anomaly-rate 0.01
go run ./cmd/statscheck -points 50000 -seed 7 -noise 4 -anomaly-rate 0.02
```

Измерено на реализации:

| Датасет | Точек | Внедренных аномалий | Точность | Доля ложных срабатываний | Полнота | Прецизионность |
| --- | ---: | ---: | ---: | ---: | ---: | ---: |
| seed 42, noise 4, 1% аномалий | 10 000 | 103 | **97.93%** | **1.27%** | **100%** | 0.450 |
| seed 7, noise 4, 2% аномалий | 50 000 | 829 | **96.83%** | **1.84%** | **100%** | 0.478 |
| seed 42, noise 4, 0% аномалий | 10 000 | 0 | **99.55%** | **0.42%** | н/д | н/д |

Требования выполнены: точность выше 70%, а доля ложных срабатываний ниже 10%.

### Бенчмарки

```text
BenchmarkSnapshotRead-16  1000000000   0.2372 ns/op   0 B/op   0 allocs/op
BenchmarkEvaluate-16        148802     7553 ns/op     13392 B/op   11 allocs/op
```

`BenchmarkEvaluate` обрабатывает 50 отсчетов, включая обновление кольцевого окна и z-score.

## Docker-образ

```bash
docker build -t iot-analytics:local .
docker images iot-analytics:local
```

Образ собирается в несколько этапов:

- Сборщик: `golang:1.26-alpine`, `CGO_ENABLED=0`, `-trimpath`, `-ldflags="-s -w"`.
- Runtime: `alpine:3.20` только с CA-сертификатами и `wget`.
- Пользователь без root `10001:10001`, совместимость с read-only файловой системой, встроенный healthcheck.

Измеренный размер: **35 MB**.

## Развертывание в Kubernetes

Развертывание рассчитано на Minikube с драйвером Docker. Скрипты используют локальные инструменты из `.tools/bin`, если они есть.

### Требования

- Docker Desktop
- `kubectl`
- Minikube
- Helm 3

### Развертывание одной командой

```powershell
pwsh ./scripts/deploy-k8s.ps1
```

Скрипт:

1. Запускает Minikube с 4 CPU и 8 GB RAM, если он еще не запущен.
2. Включает дополнения `ingress` и `metrics-server`.
3. Собирает образ внутри Minikube через `minikube image build`.
4. Применяет namespace, Secret, ConfigMap, ServiceAccount, Deployment, Service, Ingress, HPA и PDB.
5. Устанавливает чарт Bitnami Redis из OCI-реестра (`oci://registry-1.docker.io/bitnamicharts/redis`) с настройкой вытеснения Redis.
6. Устанавливает `prometheus-community/prometheus` с конфигурацией scrape, правилами алертов и Alertmanager.
7. Устанавливает `grafana/grafana` с datasource Prometheus и sidecar для дашбордов.
8. Создает ConfigMap дашбордов Grafana из `observability/grafana/dashboards`.

### Доступ

```bash
kubectl port-forward -n ingress-nginx svc/ingress-nginx-controller 18080:80
kubectl port-forward -n simple-service svc/grafana 13000:80
kubectl port-forward -n simple-service svc/prometheus-server 19090:80
kubectl port-forward -n simple-service svc/prometheus-alertmanager 19093:9093
```

### HPA

```yaml
apiVersion: autoscaling/v2
kind: HorizontalPodAutoscaler
metadata:
  name: iot-analytics
  namespace: simple-service
spec:
  scaleTargetRef:
    apiVersion: apps/v1
    kind: Deployment
    name: iot-analytics
  minReplicas: 2
  maxReplicas: 5
  metrics:
    - type: Resource
      resource:
        name: cpu
        target:
          type: Utilization
          averageUtilization: 70
```

### Ingress

```yaml
apiVersion: networking.k8s.io/v1
kind: Ingress
metadata:
  name: iot-analytics
  namespace: simple-service
  annotations:
    nginx.ingress.kubernetes.io/proxy-body-size: 64k
    nginx.ingress.kubernetes.io/proxy-connect-timeout: "5"
    nginx.ingress.kubernetes.io/proxy-read-timeout: "15"
    nginx.ingress.kubernetes.io/proxy-send-timeout: "15"
    nginx.ingress.kubernetes.io/limit-rps: "2000"
    nginx.ingress.kubernetes.io/limit-burst-multiplier: "3"
spec:
  ingressClassName: nginx
  rules:
    - host: iot.local
      http:
        paths:
          - path: /metrics
            pathType: Prefix
            backend:
              service:
                name: iot-analytics
                port:
                  name: http
          - path: /analyze
            pathType: Prefix
            backend:
              service:
                name: iot-analytics
                port:
                  name: http
          - path: /api
            pathType: Prefix
            backend:
              service:
                name: iot-analytics
                port:
                  name: http
          - path: /healthz
            pathType: Exact
            backend:
              service:
                name: iot-analytics
                port:
                  name: http
          - path: /readyz
            pathType: Exact
            backend:
              service:
                name: iot-analytics
                port:
                  name: http
```

### Values Redis для Helm

```yaml
architecture: standalone
auth:
  enabled: true
  existingSecret: redis-credentials
  existingSecretPasswordKey: redis-password
master:
  extraFlags:
    - --maxmemory
    - 128mb
    - --maxmemory-policy
    - allkeys-lru
    - --appendonly
    - "no"
```

## Наблюдаемость

### Дашборды Grafana

Из `observability/grafana/dashboards` три дашборда:

1. **IoT Analytics - Overview** (`iot-overview`): RPS приема, запросы в обработке, скрапленные поды, доля 5xx, пропускная способность, коды статусов, горутины, CPU по подам.
2. **IoT Analytics - Latency** (`iot-latency`): p95 задержки приема, p95 аналитики, глубина очереди, доля 5xx, p50/p95/p99, операции Redis, чтения кеша, задержка аналитики.
3. **IoT Analytics - Anomalies** (`iot-anomalies`): доля аномалий, аномалии в минуту, заполнение окна, уведомления Alertmanager, всплески аномалий, z-score, скользящие средние, события webhook.

### Алерты

```yaml
- alert: IoTAnomalyBurst
  expr: sum(increase(iot_anomalies_total[1m])) > 5
  for: 30s
  labels:
    severity: warning
  annotations:
    summary: More than 5 anomalies per minute
```

Alertmanager отправляет уведомления в `POST /api/v1/alerts`; приложение логирует их и увеличивает `iot_alerts_received_total`.


## Результаты

Все числа ниже получены локально на AMD Ryzen 7 7800X3D, 16 GB RAM, Docker Desktop.

### Нагрузочный тест Docker Compose

| Метрика | Цель | Измерено |
| --- | --- | --- |
| Запрошенная интенсивность | 500-1000 RPS | 1000 RPS |
| Длительность | 5 минут | 300.0005 с |
| Запросы | ~300 000 | 299 990 |
| Достигнутый RPS | ~1000 | **999.96 RPS** |
| Успешные | > 99% | **299 980 / 299 990 = 99.997%** |
| Задержка p50 | < 50 мс | **0.535 мс** |
| Задержка p95 | < 50 мс | **1.052 мс** |
| Задержка p99 | < 50 мс | **1.093 мс** |
| Максимальная задержка | справочно | 92.6 мс |
| Доля ошибок | < 1% | **0.0033%** |
| Коды статусов | 2xx | 299 980 × `202` |

## Надежность и доступность

- **Минимум две реплики** и PodDisruptionBudget сохраняют доступность одного пода при добровольных нарушениях.
- **Rolling-обновления** используют `maxUnavailable: 0`, поэтому новые поды становятся готовыми раньше, чем завершаются старые.
- **Graceful shutdown** прекращает прием новой работы, сливает HTTP-соединения с таймаутом 10 секунд, дожидается горутины аналитики и сбрасывает ожидающий снимок в Redis.
- **Liveness и readiness разделены.** `/healthz` проверяет только процесс, `/readyz` дополнительно пингует Redis.
- **Ограниченная очередь** защищает память при перегрузке и возвращает `503` с `Retry-After` вместо деградации.
- **Topology spread** по возможности не размещает обе реплики на одном узле.
- **Переиспользование соединений**.

Цель по доступности 99% проверена 5-минутным нагрузочным тестом с одновременным rolling restart: доля ошибок генератора осталась ниже 1%.

## Настройка Redis

Redis настроен как ограниченный кеш:

```text
maxmemory 128mb
maxmemory-policy allkeys-lru
appendonly no
```

- `allkeys-lru` удерживает рабочий набор последних снимков и недавней истории в фиксированном лимите памяти.
- У `iot:latest` TTL 5 минут.
- Клиент Redis использует пул из 32 соединений, 4 idle-соединения и 2 повтора.

## Профилирование pprof

pprof работает на отдельном порту.

```bash
kubectl port-forward -n simple-service deploy/iot-analytics 16060:6060
go tool pprof -http=:8081 http://127.0.0.1:16060/debug/pprof/profile?seconds=30
go tool pprof -http=:8081 http://127.0.0.1:16060/debug/pprof/heap
curl -sS http://127.0.0.1:16060/debug/pprof/goroutine?debug=1
```

Снятие профиля во время прогона на 1000 RPS:

```bash
go tool pprof -top -seconds=30 http://127.0.0.1:16060/debug/pprof/profile
```

```text
Fetching profile over HTTP from http://127.0.0.1:16060/debug/pprof/profile?seconds=10
Please wait... (10s)
Saved profile in C:\Users\artem\pprof\pprof.server.samples.cpu.001.pb.gz
File: server
Build ID: f2e1e5993539ab44f71c5d62192e63fbfca664cc
Type: cpu
Time: 2026-12-03 13:47:59 MSK
Duration: 10s, Total samples = 320ms ( 3.20%)
Showing nodes accounting for 320ms, 100% of 320ms total
      flat  flat%   sum%        cum   cum%
     100ms 31.25% 31.25%      100ms 31.25%  runtime.futex
      50ms 15.62% 46.88%       50ms 15.62%  internal/runtime/syscall/linux.Syscall6
      20ms  6.25% 53.12%       20ms  6.25%  runtime.memclrNoHeapPointers
      10ms  3.12% 56.25%       10ms  3.12%  bufio.(*Writer).WriteString
      10ms  3.12% 59.38%       30ms  9.38%  internal/runtime/maps.(*table).reset
      10ms  3.12% 62.50%       10ms  3.12%  internal/runtime/maps.rand
      10ms  3.12% 65.62%       90ms 28.12%  net/http.(*connReader).Read
      10ms  3.12% 68.75%       10ms  3.12%  net/textproto.(*Reader).readContinuedLineSlice
      10ms  3.12% 71.88%       10ms  3.12%  runtime.(*gcControllerState).releaseNextGCMarkWorker
      10ms  3.12% 75.00%       10ms  3.12%  runtime.(*mheap).initSpan
      10ms  3.12% 78.12%       30ms  9.38%  runtime.futexsleep
      10ms  3.12% 81.25%       10ms  3.12%  runtime.gogo
      10ms  3.12% 84.38%       10ms  3.12%  runtime.gopark
      10ms  3.12% 87.50%       10ms  3.12%  runtime.ifaceeq
      10ms  3.12% 90.62%       10ms  3.12%  runtime.mapaccess1_faststr

```

## Структура проекта

```text
.
├── cmd/
│   ├── loadgen/          генератор постоянной нагрузки
│   ├── server/           точка входа сервиса
│   └── statscheck/       отчет о точности на синтетике
├── internal/
│   ├── analytics/        кольцевое окно, z-score, движок, бенчмарки
│   ├── app/              сборка зависимостей и жизненный цикл
│   ├── cache/            хранилище Redis и коалесцирующий writer
│   ├── config/           конфигурация из окружения
│   ├── httpapi/          HTTP-обработчики, middleware, pprof
│   ├── model/            разбор и валидация метрик
│   ├── synth/            детерминированные синтетические данные и оценка
│   └── telemetry/        метрики Prometheus
├── deployments/
│   ├── helm/             values для Redis, Prometheus, Grafana
│   └── k8s/              namespace, deployment, service, ingress, HPA, PDB
├── observability/
│   ├── alertmanager/     маршрутизация webhook
│   ├── grafana/          provisioning и 3 дашборда
│   └── prometheus/       конфигурация scrape и правила алертов
├── loadtest/             нагрузки Locust
├── scripts/              развертывание, удаление, нагрузка, сбор evidence
├── Dockerfile
├── docker-compose.yml
└── Makefile
```