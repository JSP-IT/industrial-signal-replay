# Architecture

```text
fixture (CSV, JSON) ─┐
                     ├─► scenario.Build ─► plan ─► replay.Run ─► sink (HTTP or MQTT) ─► receiver
scenario + seed ─────┘        pure          │         clock, limits, retries
                                            └─────────────► report (text, JSON)
```

| Package | Task |
| --- | --- |
| `internal/fixture` | Reads and checks the files. Values stay as the text of the file. |
| `internal/scenario` | Decides what happens to every sample. A pure function: no clock, network or global random source. |
| `internal/replay` | Sends at the right time. The only place with timers, rate limiting, retries and the limits. |
| `internal/sink` | Checks the address and sends over HTTP or MQTT. |
| `internal/receiver` | The small receiver for trying things out. |
| `internal/report` | The summary and the JSON results. |
| `cmd/signal-replay` | The command line. |

## Decisions

**All decisions are made before anything is sent.** A dry run and a real replay therefore use the same plan, and a slow
receiver cannot change which samples are missing.

**Hash instead of a random number generator.** Every draw is SHA-256 of the seed, purpose and sample number, so faults do
not affect each other and the results do not depend on the Go version. A test holds the checksum of one plan. If it
changes, the scenario format needs a new version.

**Fake time in the tests.** The tests of `internal/replay` use Go's `testing/synctest`: an hour of replay takes
no time and the moments are exact. The tests of the sinks use real local servers instead.

**A connection function of our own.** The program connects by itself for both HTTP and MQTT. The Paho library
would otherwise use a proxy from the environment, and there would be no place to check that a local name stays local.

**Nothing in common with a product's protocol.** The message format is this tool's own. A system with another format needs
a small adapter in front of it.
