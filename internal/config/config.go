// Package config loads service settings from environment variables,
// so the same image runs in docker-compose and in Kubernetes unchanged.
package config

import (
	"fmt"
	"os"
	"strconv"
	"time"
)

type Config struct {
	MQTTBroker   string        // e.g. tcp://localhost:1883
	MQTTTopic    string        // e.g. telemetry/+
	MQTTClientID string        // must be unique per replica
	DatabaseURL  string        // postgres://user:pass@host:5432/db
	HTTPAddr     string        // health endpoints, e.g. :8080
	BufferSize   int           // queued readings between MQTT and DB
	WriteTimeout time.Duration // per DB insert
}

func Load() (Config, error) {
	hostname, _ := os.Hostname()

	c := Config{
		MQTTBroker:   getenv("MQTT_BROKER", "tcp://localhost:1883"),
		MQTTTopic:    getenv("MQTT_TOPIC", "telemetry/+"),
		MQTTClientID: getenv("MQTT_CLIENT_ID", "ingest-svc-"+hostname),
		DatabaseURL:  os.Getenv("DATABASE_URL"),
		HTTPAddr:     getenv("HTTP_ADDR", ":8080"),
	}

	var err error
	if c.BufferSize, err = strconv.Atoi(getenv("BUFFER_SIZE", "1000")); err != nil {
		return Config{}, fmt.Errorf("BUFFER_SIZE: %w", err)
	}
	if c.WriteTimeout, err = time.ParseDuration(getenv("WRITE_TIMEOUT", "3s")); err != nil {
		return Config{}, fmt.Errorf("WRITE_TIMEOUT: %w", err)
	}

	if c.DatabaseURL == "" {
		return Config{}, fmt.Errorf("DATABASE_URL is required")
	}
	return c, nil
}

func getenv(key, fallback string) string {
	if v, ok := os.LookupEnv(key); ok && v != "" {
		return v
	}
	return fallback
}
