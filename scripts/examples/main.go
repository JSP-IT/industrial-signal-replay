// examples writes the synthetic fixtures in examples/. Everything in them is invented: the numbers come from the
// simple rules below, not from any machine.
//
//	go run ./scripts/examples            write into examples/
//	go run ./scripts/examples -dir other write somewhere else (the tests compare the two)
package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

var start = time.Date(2026, 1, 15, 6, 0, 0, 0, time.UTC)

func main() {
	dir := flag.String("dir", "examples", "folder to write into")
	flag.Parse()
	for name, text := range map[string]string{"press-line.csv": pressLine(), "cold-store.json": coldStore()} {
		if err := os.WriteFile(filepath.Join(*dir, name), []byte(text), 0o644); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
	}
}

// tenths writes a whole number of tenths as a decimal, without floating point.
func tenths(n int) string {
	sign := ""
	if n < 0 {
		sign, n = "-", -n
	}
	return fmt.Sprintf("%s%d.%d", sign, n/10, n%10)
}

// pressLine is ten minutes of a hydraulic press: it warms up, makes a part every 15 seconds, and stops for 90 seconds.
func pressLine() string {
	var b strings.Builder
	b.WriteString("# signal-replay-csv/1\n# Synthetic data: ten minutes of an invented hydraulic press with one short stop.\ntime,signal,type,unit,value\n")
	row := func(sec int, signal, kind, unit, value string) {
		fmt.Fprintf(&b, "%s,press-1/%s,%s,%s,%s\n", start.Add(time.Duration(sec)*time.Second).Format(time.RFC3339), signal, kind, unit, value)
	}
	temperature, parts := 412, 1840 // tenths of a degree; pieces
	for sec := 0; sec <= 600; sec += 5 {
		running := sec < 300 || sec >= 390
		if sec == 0 || sec == 300 || sec == 390 {
			row(sec, "running", "boolean", "", fmt.Sprint(running))
		}
		if sec%10 == 0 {
			if running {
				temperature += (640 - temperature) / 20
			} else {
				temperature -= (temperature - 350) / 25
			}
			row(sec, "oil-temperature", "number", "Cel", tenths(temperature+(sec*7/10)%5))
			pressure := 4
			if running {
				pressure = 1980 + (sec*13/10)%60
			}
			row(sec, "pressure", "number", "bar", tenths(pressure))
		}
		if running && sec%15 == 0 && sec > 0 {
			parts++
			row(sec, "parts", "counter", "", fmt.Sprint(parts))
		}
	}
	return b.String()
}

// coldStore is six hours of a cold store: a door, a temperature that follows it, and a compressor counter that starts
// again from zero when its controller restarts. The door contact bounces once, which gives two values at one moment.
func coldStore() string {
	var samples []string
	add := func(min int, signal, value string) {
		samples = append(samples, fmt.Sprintf(`    { "time": %q, "signal": "cold-store/%s", "value": %s }`,
			start.Add(time.Duration(min)*time.Minute).Format(time.RFC3339), signal, value))
	}
	temperature, starts := -182, 5127
	for min := 0; min <= 360; min += 5 {
		open := min >= 90 && min < 110 || min >= 240 && min < 250
		switch min {
		case 0, 110, 250:
			add(min, "door-open", "false")
		case 90:
			add(min, "door-open", "true")
			add(min, "door-open", "false")
			add(min, "door-open", "true")
		case 240:
			add(min, "door-open", "true")
		}
		if open {
			temperature += 9
		} else if temperature > -180 {
			temperature -= 4
		} else {
			temperature += 3
		}
		add(min, "temperature", tenths(temperature))
		if min == 200 {
			starts = -1
		}
		if min%20 == 0 {
			starts++
			add(min, "compressor-starts", fmt.Sprint(starts))
		}
	}
	return `{
  "format": "signal-replay-json/1",
  "name": "Cold store",
  "description": "Synthetic data: six hours of an invented cold store with a door, a temperature and a compressor.",
  "signals": [
    { "id": "cold-store/door-open", "type": "boolean" },
    { "id": "cold-store/temperature", "type": "number", "unit": "Cel" },
    { "id": "cold-store/compressor-starts", "type": "counter" }
  ],
  "samples": [
` + strings.Join(samples, ",\n") + "\n  ]\n}\n"
}
