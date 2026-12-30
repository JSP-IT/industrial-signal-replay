# Demo: ten minutes of a press, in ten seconds

Everything here runs on one computer with [invented data](../examples/press-line.csv): a hydraulic press that warms up,
makes a part every 15 seconds and stops for 90 seconds in the middle.

## 1. A receiver that sometimes fails

```sh
signal-replay receive -fail-every 25
```

Every 25th request gets the answer 503, so there is something to retry.

## 2. The same press behind an unstable network

```sh
signal-replay replay -http http://127.0.0.1:8640/events -speed 60 \
  -scenario examples/scenarios/unstable-network.json examples/press-line.csv
```

```text
Fixture       press-line.csv: 4 signals, 159 samples, 10m0s
Scenario      Unstable network, seed 42
Speed         60x, 10.008s
Decisions     150 to send (16 delayed, 13 buffered), 9 missing, 0 lost while disconnected
Outage        at 5m10s for 32.919s
Outage        at 7m50s for 13.631s
Plan          522820b3fea651b2a5b586a5f1fe1f898db42f80ab4bf4d0daeae98dbe6f5814
Destination   http://127.0.0.1:8640/events
Result        150 delivered, 0 failed, 0 not sent, 6 retries, at most 435 ms late
```

Stop the receiver with Ctrl+C. Its own count agrees:

```text
156 requests: 150 events, 0 duplicates, 0 refused, 6 simulated failures
```

The decisions and the plan are the same on every computer and every run. The lateness is not: it is measured.

## 3. What to look for in your own system

- Does it store the samples that came late in their right places?
- Does it show the 9 missing samples and the outages as gaps, or draw a line over them?
- Does it count parts correctly when the counter messages come in another order?
- When you play the same file again, does it notice the same `run_id` and `seq`, or store everything twice?

[`cold-store.json`](../examples/cold-store.json) adds two harder cases: a counter that starts again from zero, and a door
contact that bounces, which gives several values at one moment.
