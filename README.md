# Industrial Signal Replay

[![CI](https://github.com/JSP-IT/industrial-signal-replay/actions/workflows/ci.yml/badge.svg?branch=main)](https://github.com/JSP-IT/industrial-signal-replay/actions/workflows/ci.yml)
[![Release](https://img.shields.io/github/v/release/JSP-IT/industrial-signal-replay)](https://github.com/JSP-IT/industrial-signal-replay/releases)
[![License: Apache-2.0](https://img.shields.io/badge/license-Apache--2.0-blue.svg)](LICENSE)
![Go 1.26+](https://img.shields.io/badge/Go-1.26%2B-00add8)
![MQTT 3.1.1](https://img.shields.io/badge/MQTT-3.1.1-660066)

`signal-replay` plays machine signals from a file to a data collection or monitoring system, at the pace they were
recorded or up to 100,000 times faster. It lets you test the system **without the machine**, and also with a bad
network: late data, missing data and lost connections, the same way every time.

- **Signals:** on/off states, sensor values and counters, from a versioned [CSV or JSON file](docs/fixture-format.md).
- **Receivers:** an HTTP address or an MQTT broker that you name. A small HTTP receiver for trying it out is included.
- **Repeatable faults:** a [scenario](docs/scenarios.md) and a seed decide which samples are late or missing and when
  the connection breaks. The same files and seed always give the same decisions, at every speed.
- **Dry run:** shows every decision without opening a connection.
- **Results** for people and as [JSON](docs/results.md): what was sent, retried, lost and late.

> **It only sends test messages.** It has no Modbus, OPC UA or other controller protocol, it does not read or write
> PLCs, and it does not control anything. Another computer as the receiver needs your explicit permission on the command
> line. Never point it at a production system. See [Safety](docs/safety.md).

## Contents

- [Install](#install)
- [Quick start](#quick-start)
- [MQTT](#mqtt)
- [Faults](#faults)
- [What the receiver gets](#what-the-receiver-gets)
- [Another computer](#another-computer)
- [Limits](#limits)
- [Documentation](#documentation)
- [Development](#development)
- [License](#license)

## Install

Download the archive for your system (Linux, macOS or Windows; amd64 or arm64) from
[Releases](https://github.com/JSP-IT/industrial-signal-replay/releases), compare it with `checksums.txt` and put
`signal-replay` on your `PATH`. Or build it with Go 1.26 or newer:

```sh
git clone https://github.com/JSP-IT/industrial-signal-replay.git
cd industrial-signal-replay
go build ./cmd/signal-replay
```

## Quick start

Start the included receiver in one terminal:

```sh
signal-replay receive
```

In another, play ten minutes of an invented hydraulic press in ten seconds:

```sh
signal-replay replay -http http://127.0.0.1:8640/events -speed 60 examples/press-line.csv
```

```text
Fixture       press-line.csv: 4 signals, 159 samples, 10m0s
Speed         60x, 10s
Decisions     159 to send (0 delayed, 0 buffered), 0 missing, 0 lost while disconnected
Plan          37c121042a973b69d16c696844b387027704df28f20b70060671c2ba254935fd
Destination   http://127.0.0.1:8640/events
Result        159 delivered, 0 failed, 0 not sent, 0 retries, at most 16 ms late
```

The receiver shows the press warming up, making parts and stopping for 90 seconds:

```text
2026-01-15T06:00:00Z  press-1/running              true
2026-01-15T06:00:00Z  press-1/oil-temperature      42.3 Cel
2026-01-15T06:00:00Z  press-1/pressure             198.0 bar
2026-01-15T06:00:10Z  press-1/oil-temperature      43.5 Cel
```

The [demo](docs/demo.md) goes on from here with a bad network and failing requests.

## MQTT

[`examples/mosquitto.compose.yaml`](examples/mosquitto.compose.yaml) starts a disposable broker that only your own
computer can reach:

```sh
docker compose -f examples/mosquitto.compose.yaml up -d
signal-replay replay -mqtt mqtt://127.0.0.1:1883 -speed 60 examples/press-line.csv
docker compose -f examples/mosquitto.compose.yaml down
```

Each signal goes to the topic `signal-replay/<signal>`; `-topic-prefix` changes the beginning and `-qos` is 0 or 1
(default). Messages are never retained.

## Faults

```sh
signal-replay replay -dry-run -records -scenario examples/scenarios/unstable-network.json examples/press-line.csv
```

shows what would happen to every sample. Replace `-dry-run` with a receiver to do it. `-seed 43` gives another run of the
same kind of trouble. During an outage the MQTT connection really is closed; samples are then lost, or held back and
sent when the connection returns, as the scenario says.

## What the receiver gets

One JSON message per sample, as an HTTP `POST` or an MQTT message:

```json
{"format":"signal-replay-event/1","run_id":"522820b3fea651b2","seq":3,"signal":"press-1/oil-temperature","type":"number","unit":"Cel","time":"2026-01-15T06:00:00Z","value":42.3}
```

The value is exactly what the file says. HTTP requests also have the header `Idempotency-Key: <run_id>-<seq>`. A retry
can deliver the same message twice, so use `run_id` and `seq` to recognize it. The `run_id` comes from the plan and is
**the same on every run**: give `-run-id` when the receiver should take a second replay as new. `-timestamps now` moves
the times to the present, for systems that refuse old data.

## Another computer

The tool sends only to your own computer unless you say otherwise. For a **test system** elsewhere:

```sh
signal-replay replay -http https://test-collector.example/events \
  -allow-remote -authorization "Ticket 1234, approved by the owner of the test system" \
  examples/press-line.csv
```

The authorization is saved in the results. Credentials come only from the environment (`SIGNAL_REPLAY_HTTP_TOKEN`,
`SIGNAL_REPLAY_MQTT_USERNAME`, `SIGNAL_REPLAY_MQTT_PASSWORD`), and go to another computer only over TLS.

## Limits

| | |
| --- | --- |
| Fixture | 32 MiB, 500,000 samples, 1,000 signals, 366 days |
| Pace | 200 attempts per second by default, 5,000 at most, retries included |
| Simultaneous sends | 1 by default, 16 at most |
| Attempts per message | 3 by default, 10 at most, with a growing wait of at most 30 seconds |
| Giving up | after 20 failed messages in a row (`-stop-after`) |

Exit codes: `0` everything was delivered, `1` something was not, `2` wrong options or an invalid file (nothing was
sent), `3` interrupted.

Version 0.1.0 sends one message per sample. It does not send batches, use MQTT 5, record signals, or convert files from
other systems.

## Documentation

- [Demo](docs/demo.md)
- [Fixture format](docs/fixture-format.md)
- [Scenarios](docs/scenarios.md)
- [Results](docs/results.md)
- [Safety](docs/safety.md)
- [Architecture](docs/architecture.md)
- [Licences of the components](docs/licensing.md)
- [Security policy](SECURITY.md), [contributing](CONTRIBUTING.md), [changelog](CHANGELOG.md), [releasing](RELEASING.md)

## Development

```sh
go vet ./... && go test -race ./...
go run ./scripts/licenses
```

The tests start their own receivers and brokers on free local ports and need nothing else.

## License

Copyright 2026 JSP-IT Solutions. [Apache License 2.0](LICENSE). See [NOTICE](NOTICE) for the components.
