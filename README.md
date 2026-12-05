# IoT Telemetry Platform

Production-style backend for the gesture-controlled IoT car: devices publish telemetry over MQTT, a Go service validates it and stores it in Postgres/TimescaleDB, and the whole stack is built to run on Kubernetes.

> **Status: Stage 1 — ingest service.** Stages 2–7 (CI, Kubernetes, observability, Terraform, AI layer) are planned below.

## Architecture (Stage 1)

```
 ESP32 car / fake-car                ingest-svc (Go)                         Postgres / TimescaleDB
 ─────────────────────   MQTT    ┌──────────────────────────────────┐   SQL   ┌──────────────────┐
 telemetry/<device_id> ────────> │ onMessage → Parse + Validate     │ ──────> │ readings         │
       (QoS 1)          Mosquitto│        ↓                         │         │ (device_id, ts)  │
                                 │ buffered channel (BUFFER_SIZE)   │         └──────────────────┘
                                 │        ↓                         │
                                 │ writer goroutine → InsertReading │
                                 │                                  │
                                 │ :8080 /healthz  /readyz          │
                                 └──────────────────────────────────┘
```

## Run it locally

Requires Go 1.24+ and Docker.

```bash
# 0. One-time: replace "pattapon" in go.mod and imports with your GitHub username, then
go mod tidy            # downloads paho.mqtt + pgx and creates go.sum

# 1. Tests
make test

# 2. Start broker + DB + ingest-svc
make up

# 3. In another terminal: publish fake telemetry from 3 cars
make fake-car

# 4. See the rows land
make psql

# Health checks
curl -i localhost:8080/healthz   # liveness: process is up
curl -i localhost:8080/readyz    # readiness: MQTT subscribed AND DB reachable
```

To use the real car, point the ESP32 at this broker and publish JSON to `telemetry/<device_id>`:

```json
{"device_id":"car-01","ts":"2026-12-07T09:59:58Z","gesture":"forward","speed":0.6,"battery":87.5,"rssi":-60}
```

`device_id` can be left out (it's taken from the topic) and `ts` can be left out (server receive time is used). Change the fields in `internal/telemetry/reading.go` to match what your car actually sends.

## Configuration

| Env var | Default | Notes |
|---|---|---|
| `DATABASE_URL` | — (required) | `postgres://user:pass@host:5432/db?sslmode=disable` |
| `MQTT_BROKER` | `tcp://localhost:1883` | |
| `MQTT_TOPIC` | `telemetry/+` | `+` = one level wildcard (any device) |
| `MQTT_CLIENT_ID` | `ingest-svc-<hostname>` | Must be unique per replica, so hostname (= pod name in K8s) |
| `HTTP_ADDR` | `:8080` | Health endpoints |
| `BUFFER_SIZE` | `1000` | Readings queued between MQTT and DB |
| `WRITE_TIMEOUT` | `3s` | Per insert |

## Design decisions & trade-offs

These are the things interviewers ask about — know why each one is here.

- **Buffered channel between MQTT and the DB.** The MQTT callback must return quickly or the client stalls. The channel absorbs bursts; one writer goroutine drains it.
  *Trade-off:* when the buffer is full, readings are **dropped** rather than blocking. For car telemetry, losing a sample is better than freezing ingestion. For payments you would never do this — you'd block, or persist to a durable queue (Kafka) first.
- **QoS 1 (at-least-once).** The broker redelivers if no ack arrives, so duplicates are possible. Fine for telemetry; a later stage can add a unique `(device_id, ts)` constraint to dedupe.
- **Graceful shutdown in a fixed order:** stop MQTT → close channel → drain → stop HTTP. A pod being killed during a deploy loses no in-flight readings. The mutex + `closed` flag stops a late MQTT callback from sending on a closed channel (which would panic).
- **Separate liveness and readiness.** `/healthz` only says the process is alive (restart if not). `/readyz` checks dependencies (stop sending traffic if not). Mixing them up causes restart loops when the DB blips.
- **Config from environment variables** so the same image runs in docker-compose and Kubernetes (ConfigMaps/Secrets) unchanged — 12-factor style.
- **Migrations embedded in the binary** with a tiny runner, so the service can't start against the wrong schema. (Fine for one replica; with several replicas, run migrations as a separate K8s Job instead so they don't race.)
- **Distroless, non-root image.** No shell or package manager → smaller attack surface, smaller image, and Trivy has less to complain about.
- **Single-row inserts.** Simple and correct first. Stage 4's k6 test will likely show this is the bottleneck → batch inserts / `COPY` is the planned fix, with before/after numbers.

## Project layout

```
cmd/ingest-svc/        main: wiring, MQTT, writer, health endpoints, shutdown
cmd/fake-car/          publishes random telemetry (incl. some invalid on purpose)
internal/telemetry/    Reading type + Parse/Validate (unit tested)
internal/config/       env-var config
internal/store/        Postgres access + embedded migrations
deploy/                mosquitto.conf (later: Helm chart, ArgoCD, Terraform)
```

## Roadmap

- [x] **Stage 1** — Go ingest service, validation, tests, migrations, health checks, Docker
- [ ] **Stage 2** — `api-svc` (REST + gRPC), GitHub Actions (lint, test, build, push to GHCR, Trivy)
- [ ] **Stage 3** — k3s on the homelab, Helm chart, probes, HPA
- [ ] **Stage 4** — ArgoCD GitOps, Prometheus + Grafana + Loki, alert + SLO, k6 load test
- [ ] **Stage 5** — Terraform + Ansible for a cloud piece
- [ ] **Stage 6** — Local LLM serving + Q4/Q8 benchmark, RAG with pgvector, MCP agent over the telemetry API
- [ ] **Stage 7** — Write-up, demo GIF, blog post

## Ideas to try next in Stage 1 (good practice)

1. Add `(device_id, ts)` as a unique constraint (`002_…sql`) and `ON CONFLICT DO NOTHING` to dedupe QoS-1 redeliveries.
2. Turn `readings` into a TimescaleDB hypertable (`SELECT create_hypertable('readings', 'ts', migrate_data => true);` — needs the primary key to include `ts`).
3. Batch inserts: collect up to N readings or T ms, then write in one statement.
4. Write an integration test with [testcontainers-go](https://golang.testcontainers.org/) that starts a real Postgres.
