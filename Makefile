.PHONY: test lint run up down fake-car psql

test:            ## Unit tests with the race detector
	go test -race ./...

lint:            ## go vet (add golangci-lint in Stage 2)
	go vet ./...

up:              ## Start broker + DB + ingest-svc in Docker
	docker compose up --build -d

down:            ## Stop everything (add -v to wipe the DB)
	docker compose down

run:             ## Run ingest-svc on the host against the compose broker/DB
	DATABASE_URL=postgres://telemetry:telemetry@localhost:5432/telemetry?sslmode=disable \
	go run ./cmd/ingest-svc

fake-car:        ## Publish fake telemetry from 3 cars
	go run ./cmd/fake-car -devices 3 -interval 500ms

psql:            ## Peek at the latest rows
	docker compose exec db psql -U telemetry -c \
	  "SELECT device_id, ts, gesture, round(speed::numeric,2) speed, round(battery::numeric,1) battery, rssi FROM readings ORDER BY ts DESC LIMIT 10;"
