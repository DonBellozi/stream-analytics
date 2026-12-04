# Обработка потоковых метрик на Go

Учебный проект МИФИ. HTTP-сервис принимает метрики устройств, сглаживает RPS и CPU по окну из 50 событий, отмечает выбросы RPS, кэширует отчеты в Redis и публикует метрики для Prometheus. Сценарий развертывания рассчитан на Minikube в Docker Desktop и Windows PowerShell 5.1 или PowerShell 7.

## Запуск и проверка в Windows

```powershell
go test -v ./...
go vet ./...
pwsh -NoProfile -File scripts/local.ps1
```

Для local.ps1 нужны Go 1.22+ и PowerShell 7. Последняя команда поднимает сервис на 127.0.0.1:18080, сохраняет сырые метрики, запускает 1100 RPS в течение 30 секунд и 500 RPS в течение пяти минут. Логи записываются в `evidence/`. Длительность TCP-теста считается до получения последнего ответа. Клиент и сервер делят ресурсы одной машины. Для среды с заблокированным TCP предусмотрен контрольный прогон через HTTP/1.1 в памяти:

```powershell
$env:STREAM_PIPE_LOAD = '1'
go test -v -run '^TestOfflineLoad$' -timeout 8m -count=1 . |
    Tee-Object evidence/pipe-load.log
Remove-Item Env:STREAM_PIPE_LOAD
go tool pprof -top -nodecount=12 evidence/pipe-cpu.pprof
```

В режиме net.Pipe профиль CPU включает генератор и сервер. Пропускная способность net.Pipe характеризует HTTP-обработчик и аналитику в одном процессе.

| Запрос | Поведение |
| --- | --- |
| `POST /metrics` | JSON с `timestamp` в RFC3339, `cpu` в 0–100, `rps` в 0–1e9. Возвращает результат аналитики и `X-Pod`. |
| `GET /metrics` | Экспозиция Prometheus в формате 0.0.4 из стандартной библиотеки Go. |
| `GET /analyze` | Последний результат и до 50 событий в порядке обработки. `X-Cache` показывает HIT / MISS / BYPASS. |
| `GET /analyze?cache=off` | Формирует тот же отчет с отключенным кэшем. |
| `GET /healthz` | HTTP 204. |

```powershell
go run .
# В другом окне
$sample = @{timestamp=[DateTimeOffset]::UtcNow.ToString('o');cpu=42;rps=100} | ConvertTo-Json -Compress
Invoke-RestMethod http://127.0.0.1:8080/metrics -Method Post -ContentType 'application/json' -Body $sample
Invoke-RestMethod http://127.0.0.1:8080/analyze
```

## Аналитика и Redis

- Каждый pod хранит собственное кольцо. Goroutine получает события из ограниченного канала, обрабатывает их последовательно и возвращает ответ обработчику HTTP. Полный канал приводит к HTTP 503. Повторный POST считается новым наблюдением.
- Входное событие сравнивается со средним и популяционным стандартным отклонением предыдущих 50 RPS. Аномалия при `abs(z)>2`. При нулевой дисперсии любое отличное значение с учетом допуска 1e-9 отмечается как аномалия, а z-score возвращается как null. Первые 50 событий заполняют окно. Прогноз для следующего события включает текущее событие.
- Timestamp передается в отчете, а окно упорядочено по фактическому порядку обработки. Разные реплики могут вернуть разные результаты. Для отдельных устройств на реальном потоке нужен ключ источника и маршрутизация по нему.
- Redis хранит сериализованный отчет по ключу реплики, запуска и ревизии с TTL 30 секунд и `allkeys-lru`. При сбое Redis отчет формируется в Go. POST обращается только к памяти pod. HIT экономит построение JSON, но добавляет сетевой запрос к кэшу.
- Синтетический прогон использует 5000 значений с фиксированным seed и размеченными выбросами. Прогноз проверяется на штатных точках с допуском ±10%. В логе теста есть матрица ошибок, FPR, полнота и MAPE.

## Minikube

Установите Docker Desktop с Linux containers, Minikube, Helm, kubectl и Windows PowerShell 5.1 или PowerShell 7. Выделите Docker Desktop ресурсы для профиля 2 vCPU и 4 ГБ RAM. Используйте версию Kubernetes, совместимую с F5 NGINX Ingress Controller 5.8.1. Для воспроизводимости сохраните вывод `helm list` и версии образов из развертывания.

```powershell
# Если Minikube и Helm еще не установлены
powershell.exe -NoProfile -ExecutionPolicy RemoteSigned -File scripts/install-tools.ps1
powershell.exe -NoProfile -ExecutionPolicy RemoteSigned -File scripts/deploy.ps1
kubectl --context stream-lab -n stream-lab get 'pods,ingress,hpa'
kubectl --context stream-lab -n stream-lab top pod
```

Скрипт собирает образ, выводит размер в байтах, импортирует его в Minikube и устанавливает NGINX OSS, Redis, Prometheus, Alertmanager и Grafana. Chart Redis запускает standalone Deployment без persistence и без пароля внутри учебного namespace. Chart использует архивный образ Bitnami legacy. В промышленном окружении нужны поддерживаемый образ, TLS и ограничение доступа к Redis, метрикам и административным интерфейсам.

В отдельных терминалах откройте нужные подключения:

```powershell
kubectl --context stream-lab -n stream-lab port-forward svc/stream-nginx-nginx-ingress-controller 18081:80
kubectl --context stream-lab -n stream-lab port-forward svc/stream-prom-prometheus-server 19090:80
kubectl --context stream-lab -n stream-lab port-forward svc/stream-grafana 13000:80
kubectl --context stream-lab -n stream-lab port-forward svc/stream-prom-alertmanager 19093:9093
```

```powershell
curl.exe -i -H 'Host: stream.test' http://127.0.0.1:18081/analyze
curl.exe -s -H 'Host: stream.test' http://127.0.0.1:18081/metrics
$secret = kubectl --context stream-lab -n stream-lab get secret stream-grafana -o json | ConvertFrom-Json
[Text.Encoding]::UTF8.GetString([Convert]::FromBase64String($secret.data.'admin-password'))
```

Пользователь Grafana – `admin`. Откройте [Grafana](http://127.0.0.1:13000), [Prometheus Targets](http://127.0.0.1:19090/targets), [Prometheus Alerts](http://127.0.0.1:19090/alerts) и [Alertmanager](http://127.0.0.1:19093). Alertmanager использует штатный приемник чарта. Для доставки уведомлений вне кластера настраивается отдельный receiver. Пароль Grafana исключите из скриншотов.

## Нагрузочный тест в Kubernetes

Дождитесь числового значения CPU в HPA. `kubectl top pod` проверяет доступность Metrics Server. Сценарий k6 генерирует стабильный поток из Job к ClusterIP `stream`, чтобы соединения попадали на разные pod. Ingress проверяйте отдельно запросами с заголовком Host. Для скриншота динамики запускайте Grafana до нагрузки.

```powershell
powershell.exe -NoProfile -ExecutionPolicy RemoteSigned -File scripts/cluster-load.ps1 -Scenario 500
powershell.exe -NoProfile -ExecutionPolicy RemoteSigned -File scripts/cluster-load.ps1 -Scenario 1100
kubectl --context stream-lab -n stream-lab describe hpa stream
kubectl --context stream-lab -n stream-lab logs -l app=stream --prefix
```

Критерии для 1100 RPS – минимум 1000 HTTP 200/с, доля успешных ≥99%, p95 <50 мс, ноль отброшенных k6 итераций. Для 500 RPS используйте окно 5 минут. HPA управляет 2–5 pod, цель – четыре под нагрузкой. При недоборе зафиксируйте CPU и причину из `describe hpa`. Оцените стартовый CPU request по формуле `суммарный CPU в mCPU / (0.70 × 3.5)`, повторите тот же сценарий после прогона с новым request и зафиксируйте обе конфигурации. Результат зависит от хоста и распределения соединений между pod.

### Кэш и профилирование

После нагрузки запустите несколько пар сценариев A/B на одном стенде. Данные должны оставаться неизменными в течение пары:

```powershell
powershell.exe -NoProfile -ExecutionPolicy RemoteSigned -File scripts/cluster-load.ps1 -Scenario bypass
powershell.exe -NoProfile -ExecutionPolicy RemoteSigned -File scripts/cluster-load.ps1 -Scenario hit
kubectl --context stream-lab -n stream-lab exec deployment/stream-redis-master -- redis-cli INFO stats
kubectl --context stream-lab -n stream-lab exec deployment/stream-redis-master -- redis-cli CONFIG GET maxmemory-policy
```

Сравните медианы p95 по сериям A/B. Формула выигрыша – `100 × (p95_bypass – p95_hit) / p95_bypass`. Укажите долю HIT и фактический знак разницы. Для малого отчета Redis может увеличить p95. Для pprof во время активного теста используйте `kubectl --context stream-lab -n stream-lab port-forward deployment/stream 16060:6060`, затем `go tool pprof -top http://127.0.0.1:16060/debug/pprof/profile?seconds=30`.

### Кадры для сдачи

| № | Что должно быть видно |
| --- | --- |
| 1 | Версия Go, `go test -v` и метрики классификации |
| 2 | Сборка Docker и `docker image inspect` с размером |
| 3 | `minikube status -p stream-lab`, `kubectl get nodes` |
| 4 | `kubectl -n stream-lab get 'deploy,pods,ingress,hpa'` |
| 5 | Ingress, ответы /analyze и /metrics |
| 6 | Redis, `CONFIG GET maxmemory-policy` и X-Cache HIT |
| 7 | Prometheus Targets, все текущие pod имеют UP |
| 8 | Grafana HTTP, RPS и p95 |
| 9 | Grafana Аналитика и активный alert |
| 10 | Grafana HPA, рост числа реплик |
| 11 | Результаты k6 при 500 и 1100 RPS с p95 |
| 12 | Вывод pprof и сравнение HIT/BYPASS |

Обычная локальная среда использует `minikube start` и `minikube image load`. В Killercoda после входа используйте готовый кластер и загрузите образ в доступный из него реестр. Замените в Deployment имя образа, исключите параметры `--context stream-lab` и `--kube-context stream-lab`, проверьте наличие Metrics Server и выполните те же установки Helm. Для доступа к интерфейсам используйте встроенный прокси лаборатории. Тестовая среда Killercoda требует входа и в этом прогоне не использовалась.

## Git

Репозиторий содержит исходники без логов и бинарников. До публикации создайте пустой репозиторий в выбранном Git-хостинге и добавьте его адрес как `origin`. Загрузите ветку `main`, проверьте доступность ссылки для проверяющего и добавьте ее в отчет. Git bundle из комплекта можно открыть через `git clone stream-analytics.bundle stream-analytics`.
