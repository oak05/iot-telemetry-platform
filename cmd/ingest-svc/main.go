// ingest-svc subscribes to device telemetry over MQTT, validates each
// message, and writes it to Postgres.
//
// Flow:  MQTT broker ──> onMessage (parse+validate) ──> buffered channel ──> writer ──> Postgres
//
// The buffered channel decouples the MQTT callback from slow DB writes,
// and lets shutdown drain in-flight readings before exiting.
package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	mqtt "github.com/eclipse/paho.mqtt.golang"

	"github.com/pattapon/iot-telemetry-platform/internal/config"
	"github.com/pattapon/iot-telemetry-platform/internal/store"
	"github.com/pattapon/iot-telemetry-platform/internal/telemetry"
)

func main() {
	log := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	if err := run(log); err != nil {
		log.Error("fatal", "err", err)
		os.Exit(1)
	}
}

func run(log *slog.Logger) error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}

	// ctx is cancelled on SIGINT/SIGTERM (Ctrl+C locally, pod shutdown in K8s).
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	// ---- Database ----
	db, err := store.NewPostgres(ctx, cfg.DatabaseURL)
	if err != nil {
		return err
	}
	defer db.Close()

	if err := db.Migrate(ctx); err != nil {
		return err
	}
	log.Info("migrations applied")

	// ---- Writer: drains the buffer into Postgres ----
	readings := make(chan telemetry.Reading, cfg.BufferSize)
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for r := range readings {
			// Use a fresh context so in-flight writes still finish during shutdown.
			wctx, cancel := context.WithTimeout(context.Background(), cfg.WriteTimeout)
			if err := db.InsertReading(wctx, r); err != nil {
				log.Error("insert failed", "device", r.DeviceID, "err", err)
			}
			cancel()
		}
	}()

	// ---- MQTT ----
	// closed + mu guard against a late MQTT callback sending on the channel
	// after shutdown has closed it (which would panic).
	var (
		mqttUp atomic.Bool
		mu     sync.RWMutex
		closed bool
	)
	onMessage := func(_ mqtt.Client, msg mqtt.Message) {
		r, err := telemetry.Parse(msg.Topic(), msg.Payload(), time.Now().UTC())
		if err != nil {
			log.Warn("dropped invalid reading", "topic", msg.Topic(), "err", err)
			return
		}
		mu.RLock()
		defer mu.RUnlock()
		if closed {
			return
		}
		select {
		case readings <- r:
		default:
			// Buffer full: DB is too slow. Dropping beats blocking the MQTT client.
			// (Stage 4: count this with a Prometheus metric and alert on it.)
			log.Warn("buffer full, dropped reading", "device", r.DeviceID)
		}
	}

	opts := mqtt.NewClientOptions().
		AddBroker(cfg.MQTTBroker).
		SetClientID(cfg.MQTTClientID).
		SetAutoReconnect(true).
		SetConnectRetry(true).
		SetConnectRetryInterval(2 * time.Second).
		SetOnConnectHandler(func(c mqtt.Client) {
			// Re-subscribe on every (re)connect.
			if t := c.Subscribe(cfg.MQTTTopic, 1, onMessage); t.Wait() && t.Error() != nil {
				log.Error("subscribe failed", "topic", cfg.MQTTTopic, "err", t.Error())
				return
			}
			mqttUp.Store(true)
			log.Info("subscribed", "broker", cfg.MQTTBroker, "topic", cfg.MQTTTopic)
		}).
		SetConnectionLostHandler(func(_ mqtt.Client, err error) {
			mqttUp.Store(false)
			log.Warn("mqtt connection lost", "err", err)
		})

	client := mqtt.NewClient(opts)
	client.Connect() // with ConnectRetry, this keeps trying in the background

	// ---- Health endpoints (ready for K8s probes in Stage 3) ----
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK) // process is alive
	})
	mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, r *http.Request) {
		pctx, cancel := context.WithTimeout(r.Context(), time.Second)
		defer cancel()
		if !mqttUp.Load() || db.Ping(pctx) != nil {
			http.Error(w, "not ready", http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusOK)
	})
	srv := &http.Server{Addr: cfg.HTTPAddr, Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	go func() {
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Error("http server", "err", err)
			stop()
		}
	}()
	log.Info("ingest-svc started", "http", cfg.HTTPAddr)

	// ---- Wait for shutdown signal ----
	<-ctx.Done()
	log.Info("shutting down")

	// Order matters: stop new input, then drain, then close outputs.
	client.Disconnect(1000) // 1) stop receiving (waits up to 1s for in-flight callbacks)
	mu.Lock()               // 2) no more sends; writer drains what's left
	closed = true
	close(readings)
	mu.Unlock()
	wg.Wait() // 3) wait for the drain

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = srv.Shutdown(shutdownCtx)

	log.Info("bye")
	return nil
}
