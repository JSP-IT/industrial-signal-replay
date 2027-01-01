# Changelog

The format follows [Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and the project uses
[Semantic Versioning](https://semver.org/).

## [Unreleased]

## [0.1.0] - 2027-01-01

First version.

### Added

- `replay` sends boolean, number and counter samples from versioned CSV and JSON fixtures to an HTTP receiver or an MQTT
  broker, in real time or faster.
- Scenarios with seeded delays, missing data, random disconnections and fixed outages. The decisions are the same on every
  run and at every speed.
- `-dry-run`, a summary, and versioned JSON results with an optional record of every sample.
- `validate` checks fixtures, and `receive` is a local HTTP receiver that can also simulate failures.
- Only the own computer is allowed as a receiver unless `-allow-remote` and `-authorization` are given. Limits on rate,
  retries, simultaneous sends and file sizes.
- Synthetic examples: a hydraulic press and a cold store.
