// Package telemetry defines the shape of one reading from a device and
// validates raw MQTT payloads into that shape.
package telemetry

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// Reading is one telemetry message from a device (e.g. the ESP32 car).
// Adapt the fields to what your car actually publishes.
type Reading struct {
	DeviceID  string    `json:"device_id"`
	Timestamp time.Time `json:"ts"`
	Gesture   string    `json:"gesture,omitempty"` // e.g. "forward", "left", "stop"
	Speed     float64   `json:"speed"`             // 0.0 – 1.0 throttle
	Battery   float64   `json:"battery"`           // percent
	RSSI      int       `json:"rssi"`              // Wi-Fi signal, dBm
}

var (
	ErrMissingDevice = errors.New("device_id is required")
	ErrBadSpeed      = errors.New("speed must be between 0 and 1")
	ErrBadBattery    = errors.New("battery must be between 0 and 100")
	ErrFutureTime    = errors.New("timestamp is too far in the future")
)

// maxClockSkew tolerates small clock drift between the device and server.
const maxClockSkew = 30 * time.Second

// Parse decodes a JSON payload and validates it.
// If the payload has no timestamp, receivedAt is used.
// If device_id is missing, it is taken from the topic: telemetry/<device_id>.
func Parse(topic string, payload []byte, receivedAt time.Time) (Reading, error) {
	var r Reading
	if err := json.Unmarshal(payload, &r); err != nil {
		return Reading{}, fmt.Errorf("decode payload: %w", err)
	}

	if r.DeviceID == "" {
		r.DeviceID = deviceFromTopic(topic)
	}
	if r.Timestamp.IsZero() {
		r.Timestamp = receivedAt
	}

	if err := r.Validate(receivedAt); err != nil {
		return Reading{}, err
	}
	return r, nil
}

// Validate checks a reading's fields. now is passed in so tests are deterministic.
func (r Reading) Validate(now time.Time) error {
	var errs []error
	if strings.TrimSpace(r.DeviceID) == "" {
		errs = append(errs, ErrMissingDevice)
	}
	if r.Speed < 0 || r.Speed > 1 {
		errs = append(errs, ErrBadSpeed)
	}
	if r.Battery < 0 || r.Battery > 100 {
		errs = append(errs, ErrBadBattery)
	}
	if r.Timestamp.After(now.Add(maxClockSkew)) {
		errs = append(errs, ErrFutureTime)
	}
	return errors.Join(errs...)
}

func deviceFromTopic(topic string) string {
	parts := strings.Split(topic, "/")
	if len(parts) >= 2 && parts[0] == "telemetry" {
		return parts[1]
	}
	return ""
}
