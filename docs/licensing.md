# Licences

The project is under the Apache License 2.0. These components are in the binaries:

| Component | Licence |
| --- | --- |
| Go standard library | BSD-3-Clause |
| [github.com/eclipse/paho.mqtt.golang](https://github.com/eclipse-paho/paho.mqtt.golang) 1.5.2 | EPL-2.0 or EDL-1.0; **used under EDL-1.0** (BSD-3-Clause) |
| [github.com/gorilla/websocket](https://github.com/gorilla/websocket) 1.5.3 (needed by Paho) | BSD-2-Clause |
| [golang.org/x/net](https://pkg.go.dev/golang.org/x/net), [golang.org/x/sync](https://pkg.go.dev/golang.org/x/sync) (needed by Paho) | BSD-3-Clause |

All of them allow use in an Apache-2.0 application when their notices are included. Release archives have the full texts
in `THIRD-PARTY-NOTICES.txt`, which `go run ./scripts/licenses -o THIRD-PARTY-NOTICES.txt` makes. CI runs the same
program, and it fails when a component has a licence that is not on its short list.

Only the tests use [github.com/mochi-mqtt/server](https://github.com/mochi-mqtt/server) (MIT) and what it needs.
[Eclipse Mosquitto](https://mosquitto.org/) in the example runs from its own container image and is not distributed here.
