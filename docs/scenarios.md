# Scenarios

A scenario adds faults to a replay. Every part is optional.

```json
{
  "format": "signal-replay-scenario/1",
  "name": "Unstable network",
  "seed": 42,
  "missing": { "probability": 0.03, "signals": ["press-1/oil-temperature"] },
  "delay": { "probability": 0.1, "min_ms": 200, "max_ms": 8000 },
  "disconnect": { "probability": 0.01, "min_ms": 10000, "max_ms": 40000 },
  "outages": [{ "at_ms": 120000, "duration_ms": 45000 }],
  "while_disconnected": "buffer"
}
```

| Part | Effect |
| --- | --- |
| `missing` | Leaves out each sample with this probability; `signals` limits it to some signals |
| `delay` | Sends a sample late, which can also change the order |
| `disconnect` | Begins an outage of a random length at a sample, with this probability |
| `outages` | Outages at fixed times from the first sample |
| `while_disconnected` | `drop` (default) loses the samples that fall due in an outage; `buffer` sends them when it ends |

**Times are the fixture's own.** At `-speed 60` a delay of 6 seconds takes a tenth of a second. The decisions are therefore
the same at every speed.

Outages that overlap or touch become one. For MQTT the connection is closed for the whole outage, and the program signs
off properly, so the broker does not publish a last will. For HTTP nothing is sent and idle connections are closed.

## Repeatability

Each decision comes from SHA-256 of the seed, the kind of fault and the sample's number. No clock and no other random
source is involved. It follows that:

- the same fixture, scenario and seed give the same decisions on every computer and with every version that supports
  `signal-replay-scenario/1`;
- changing one kind of fault does not move the others, except where an outage swallows a sample.

The `plan` in the results is a checksum of all decisions and values. Two replays with the same plan sent the same data in
the same order, provided that `-concurrency` was 1 and every message was delivered. What the plan does not cover is the
exact moment: that depends on the computer, the network and the retries, and the results tell how late the messages were.

The waits between retries also come from the seed.
