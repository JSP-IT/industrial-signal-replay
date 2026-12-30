# Fixture format

A fixture is a CSV or JSON file with samples in time order. The version is in the file, and a version that the program
does not know is refused. `signal-replay validate <file>...` checks files and names the line or place of the first error.

## CSV: `signal-replay-csv/1`

```csv
# signal-replay-csv/1
# Other lines that begin with # are comments.
time,signal,type,unit,value
2026-01-15T06:00:00Z,press-1/running,boolean,,true
2026-01-15T06:00:00Z,press-1/oil-temperature,number,Cel,42.3
2026-01-15T06:00:15Z,press-1/parts,counter,,1841
```

The first line must be exactly as above. The columns can be in any order, and `unit` can be left out. The separator is a
comma and the text is UTF-8.

## JSON: `signal-replay-json/1`

```json
{
  "format": "signal-replay-json/1",
  "name": "Cold store",
  "description": "Synthetic data",
  "signals": [
    { "id": "cold-store/temperature", "type": "number", "unit": "Cel" }
  ],
  "samples": [
    { "time": "2026-01-15T06:00:00Z", "signal": "cold-store/temperature", "value": -17.9 }
  ]
}
```

`name`, `description` and `unit` are optional. Unknown fields are refused, so a typing error does not go unnoticed.

## Fields

| Field | Rule |
| --- | --- |
| `time` | RFC 3339 with an offset: `2026-01-15T06:00:00Z` or `2026-01-15T08:00:00.250+02:00` |
| `signal` | Letters, digits, `.`, `_` and `-`, in parts separated by `/`, at most 128 characters. It becomes the end of the MQTT topic. |
| `type` | `boolean`, `number` or `counter`; one type and unit per signal |
| `unit` | Any short text. The examples use [UCUM](https://ucum.org/) codes such as `Cel`. |
| `value` | See below |

| Type | Values |
| --- | --- |
| `boolean` | `true` or `false` |
| `number` | A decimal number with a point: `42.3`, `-1.5e-3` |
| `counter` | A whole number from 0 to 9007199254740991 |

A value goes to the receiver exactly as written: `1.50` stays `1.50`.

## What is allowed on purpose

- **Several samples at the same time**, also of the same signal. They are sent in file order.
- **A counter that goes down.** Real counters start again from zero. `validate` tells how many times it happens.

An empty or `null` value is refused. To test missing data, use a [scenario](scenarios.md).

## Real recordings

Use invented data whenever you can. If you make a fixture from a real recording, you need the owner's permission, and you
must remove names of customers, sites and machines first. Never add such a file to this repository.
