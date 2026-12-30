# Results

The summary goes to standard output. `-output file.json` also saves it as JSON, and `-output -` prints only the JSON.
An existing file is replaced only with `-force`. `-records` adds every sample.

```json
{
  "format": "signal-replay-result/1",
  "tool": "signal-replay v0.1.0",
  "fixture": { "name": "press-line.csv", "sha256": "…", "signals": 4, "samples": 159, "span_ms": 600000,
               "duplicate_timestamps": 0, "counter_resets": 0 },
  "scenario": { "name": "Router restart", "seed": 1 },
  "replay": { "run_id": "b41572741ef60bc9", "speed": 100, "rate": 200, "concurrency": 1, "attempts": 3,
              "timestamps": "original", "planned_duration_ms": 6000 },
  "plan": { "sha256": "b41572…", "send": 146, "delayed": 0, "buffered": 0, "dropped_missing": 0,
            "dropped_disconnected": 13, "outages": [{ "at_ms": 120000, "duration_ms": 45000 }] },
  "delivery": { "destination": "mqtt://127.0.0.1:1883", "remote": false, "started_at": "2026-12-30T18:00:00Z",
                "duration_ms": 6004, "delivered": 146, "failed": 0, "not_sent": 0, "retries": 0, "max_late_ms": 16,
                "errors": [] }
}
```

- A **dry run** has no `delivery`, and its output is identical on every run.
- A `speed` of 0 means `max`.
- `delivery.authorization` is there when the receiver was on another computer.
- `delivery.ended_early` tells why a replay stopped before the end.

`delivered` means that the receiver answered with a 2xx status, that the broker acknowledged the message (QoS 1), or only
that the message was written to the connection (QoS 0). It does not tell that the receiver stored the data. `failed` means
that no attempt was confirmed; the receiver can still have got the message.

## Records

| Field | Meaning |
| --- | --- |
| `seq` | The sample's number in the fixture, from 1 |
| `at_ms`, `send_at_ms` | Time from the first sample, in the fixture's time |
| `decision` | `send`, `missing` or `disconnected` |
| `delay_ms`, `buffered` | Why it is sent later than recorded |
| `status` | `delivered`, `failed`, `not_sent` or `dropped` |
| `attempts`, `late_ms`, `error` | What happened when sending; `late_ms` is real time |

The results never have values of signals, credentials or the query part of an address.
