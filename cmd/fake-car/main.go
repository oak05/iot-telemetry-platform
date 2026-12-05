// fake-car publishes random telemetry so you can test ingest-svc
// without the real ESP32 car powered on.
//
//	go run ./cmd/fake-car -devices 3 -interval 500ms
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"math/rand/v2"
	"os"
	"os/signal"
	"time"

	mqtt "github.com/eclipse/paho.mqtt.golang"
)

var gestures = []string{"forward", "back", "left", "right", "stop"}

func main() {
	broker := flag.String("broker", "tcp://localhost:1883", "MQTT broker URL")
	devices := flag.Int("devices", 1, "number of simulated cars")
	interval := flag.Duration("interval", time.Second, "time between messages per car")
	badRate := flag.Float64("bad", 0.05, "fraction of deliberately invalid messages (tests validation)")
	flag.Parse()

	client := mqtt.NewClient(mqtt.NewClientOptions().
		AddBroker(*broker).
		SetClientID(fmt.Sprintf("fake-car-%d", rand.IntN(1_000_000))))
	if t := client.Connect(); t.Wait() && t.Error() != nil {
		log.Fatalf("connect: %v", t.Error())
	}
	defer client.Disconnect(250)

	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt)

	battery := make([]float64, *devices)
	for i := range battery {
		battery[i] = 100
	}

	ticker := time.NewTicker(*interval)
	defer ticker.Stop()
	log.Printf("publishing for %d car(s) every %s — Ctrl+C to stop", *devices, *interval)

	for {
		select {
		case <-stop:
			return
		case <-ticker.C:
			for i := range *devices {
				id := fmt.Sprintf("car-%02d", i+1)
				battery[i] = max(0, battery[i]-rand.Float64()*0.2)

				msg := map[string]any{
					"device_id": id,
					"ts":        time.Now().UTC().Format(time.RFC3339Nano),
					"gesture":   gestures[rand.IntN(len(gestures))],
					"speed":     rand.Float64(),
					"battery":   battery[i],
					"rssi":      -40 - rand.IntN(50),
				}
				if rand.Float64() < *badRate {
					msg["speed"] = 5.0 // invalid on purpose
				}

				payload, _ := json.Marshal(msg)
				client.Publish("telemetry/"+id, 1, false, payload)
			}
		}
	}
}
