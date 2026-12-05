# IoT Telemetry Platform — context for Claude Code

This project was started in a claude.ai chat (Dec 3–5, 2026) and moved here to continue in Claude Code.

## Why this project exists

Pattapon (CEDT student) is applying for internships for summer 2027 (roughly May–July 2027). This repo is the **one flagship portfolio project** meant to show the skills his top internship targets ask for: Go backend, DevOps/cloud/Kubernetes, and AI systems. See `docs/internship-plan.md` for the target roles and why each one matters.

It builds on his existing IoT course project: a gesture-controlled ESP32 car + Raspberry Pi 5 station (MediaPipe, MQTT, InfluxDB/Grafana, Gemini report). This repo rebuilds the telemetry backend as a production-style platform.

## Current status: Stage 1 runs end to end (verified 2026-12-05)

Done:
- `cmd/ingest-svc`: MQTT subscribe → parse/validate → buffered channel → writer goroutine → Postgres. Health endpoints `/healthz` (liveness) and `/readyz` (MQTT subscribed + DB ping). Graceful shutdown in order: MQTT disconnect → close channel (mutex-guarded against late callbacks) → drain → HTTP shutdown.
- `cmd/fake-car`: publishes random telemetry, ~5% deliberately invalid.
- `internal/telemetry`: `Reading` + `Parse`/`Validate`, table-driven tests (pass).
- `internal/store`: pgxpool, `InsertReading`, tiny embedded migration runner (`migrations/*.sql`, tracked in `schema_migrations`).
- `internal/config`: env vars (see README).
- Dockerfile (multi-stage → distroless nonroot), docker-compose (Mosquitto + TimescaleDB + ingest-svc), Makefile.

Verified on 2026-12-05: `go vet` clean, `make test` passes, `make up` → `make fake-car` → `make psql` shows rows from 3 cars, invalid readings logged and dropped, `/healthz` + `/readyz` return 200, SIGTERM exits 0 with "shutting down" → "bye".
- Module path is `github.com/oak05/iot-telemetry-platform` (from the `gh` login; confirm it matches the public GitHub username).
- Go 1.25+ is required (paho.mqtt v1.5.2 needs it); Dockerfile builds on `golang:1.25-alpine`. The official golang images set `GOTOOLCHAIN=local`, so the builder image version must satisfy `go.mod`.
- Pattapon's `/usr/local/go` is the Intel (amd64) Go 1.23 on an Apple Silicon Mac; it works via auto-downloaded toolchains under Rosetta. Installing the darwin-arm64 build is recommended.

Still open:
- The `Reading` fields (gesture, speed 0–1, battery %, rssi) are guesses — adjust to what the real car publishes.
- `cmd/fake-car` only handles SIGINT, not SIGTERM (fine for a dev tool).

## Next steps (in order)

1. Stage 1 extras from the README: unique `(device_id, ts)` + `ON CONFLICT DO NOTHING`, batch inserts, testcontainers integration test.
2. Stage 2: `api-svc` (REST for dashboard + gRPC between services), GitHub Actions (lint, test, build, push GHCR, Trivy).
3. Stage 3: k3s/k3d on the homelab, Helm chart, probes, HPA.
4. Stage 4: ArgoCD, Prometheus/Grafana/Loki, 1 alert + 1 SLO, k6 load test with before/after numbers.
5. Stage 5: Terraform + Ansible for a small cloud piece (free tier, destroy after).
6. Stage 6: local LLM serving (llama.cpp/Ollama) + Q4 vs Q8 benchmark, RAG with pgvector, MCP server over the telemetry API.
7. Stage 7: README polish, architecture diagram, demo GIF, blog post, resume bullets with numbers.

Progress is tracked week by week in the "Internship Prep Tracker" sheet:
https://claude.ai/artifact/WTWXYVedLzj2UBZqmeanwV

## How to work with Pattapon here

- He's learning: explain the *why* behind design choices (trade-offs are what interviewers ask about), and keep the "Design decisions & trade-offs" section of the README up to date when something changes.
- Prefers "map first, then drill": give the overall picture of a new topic before going deep.
- Keep each stage shippable and committable on its own — every stage should be a resume bullet.
- Use a `SPEC.md` → implement → tests loop for new features (that workflow is itself something SCB TechX asks for).
