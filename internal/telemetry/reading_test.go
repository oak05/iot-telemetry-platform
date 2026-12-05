package telemetry

import (
	"errors"
	"testing"
	"time"
)

func TestParse(t *testing.T) {
	now := time.Date(2026, 12, 7, 10, 0, 0, 0, time.UTC)

	tests := []struct {
		name       string
		topic      string
		payload    string
		wantErr    error // nil means success
		wantDevice string
		wantTS     time.Time
	}{
		{
			name:       "valid full payload",
			topic:      "telemetry/car-01",
			payload:    `{"device_id":"car-01","ts":"2026-12-07T09:59:58Z","gesture":"forward","speed":0.6,"battery":87.5,"rssi":-60}`,
			wantDevice: "car-01",
			wantTS:     time.Date(2026, 12, 7, 9, 59, 58, 0, time.UTC),
		},
		{
			name:       "device id taken from topic",
			topic:      "telemetry/car-02",
			payload:    `{"speed":0.2,"battery":50}`,
			wantDevice: "car-02",
			wantTS:     now, // falls back to receivedAt
		},
		{
			name:    "no device id anywhere",
			topic:   "other/topic",
			payload: `{"speed":0.2,"battery":50}`,
			wantErr: ErrMissingDevice,
		},
		{
			name:    "speed out of range",
			topic:   "telemetry/car-01",
			payload: `{"speed":1.5,"battery":50}`,
			wantErr: ErrBadSpeed,
		},
		{
			name:    "battery out of range",
			topic:   "telemetry/car-01",
			payload: `{"speed":0.5,"battery":120}`,
			wantErr: ErrBadBattery,
		},
		{
			name:    "timestamp in the future",
			topic:   "telemetry/car-01",
			payload: `{"ts":"2026-12-07T11:00:00Z","speed":0.5,"battery":50}`,
			wantErr: ErrFutureTime,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			r, err := Parse(tc.topic, []byte(tc.payload), now)

			if tc.wantErr != nil {
				if !errors.Is(err, tc.wantErr) {
					t.Fatalf("want error %v, got %v", tc.wantErr, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if r.DeviceID != tc.wantDevice {
				t.Errorf("device: want %q, got %q", tc.wantDevice, r.DeviceID)
			}
			if !r.Timestamp.Equal(tc.wantTS) {
				t.Errorf("timestamp: want %v, got %v", tc.wantTS, r.Timestamp)
			}
		})
	}
}

func TestParseMalformedJSON(t *testing.T) {
	_, err := Parse("telemetry/car-01", []byte(`{not json`), time.Now())
	if err == nil {
		t.Fatal("want error for malformed JSON, got nil")
	}
}
