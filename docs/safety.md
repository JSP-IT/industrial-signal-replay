# Safety

This is a test tool. It pretends to be a data source for a system that **collects** data.

## What it does not do

- It has no controller protocol (Modbus, OPC UA, PROFINET, S7 and so on) and cannot read from or write to a PLC.
- It does not control a process, and nothing it sends is meant as a command.
- It does not look for systems. It contacts only the one address that you give.

## What you must take care of

**A receiver can act on what it gets.** An alarm system can call someone at night, and a system behind an MQTT broker can
start a machine when a value changes. The program cannot know this. Therefore:

1. Use a receiver on your own computer, or a test system that is separate from production.
2. Use a topic prefix that nothing in production listens to. The default is `signal-replay`.
3. Never send to a broker or an address that production uses, not even with a harmless file.
4. For a system that is not yours, get the permission in writing first.

## How the program helps

| Risk | What it does |
| --- | --- |
| Sending to the wrong place | No default receiver. Only `localhost` and loopback addresses work without `-allow-remote` and `-authorization`. For a local name it also checks that the connection really stays on the computer. |
| Forwarding elsewhere | Redirects are not followed, and proxies in the environment are not used. |
| Overloading a system | Limits on the rate (retries included), on simultaneous sends and on attempts; gives up after repeated failures. |
| Leaving something behind | MQTT messages are never retained, and the program does not subscribe or set a last will. |
| Leaking credentials | Only from the environment, never in the output, and to another computer only over TLS. Certificates are always checked; `-ca-file` adds a private authority. |
| The included receiver | Listens on `127.0.0.1` only. Another address needs `-allow-remote`, and there is no sign-in. |
| Hostile files | Limits on size, strict formats, and no text from a file reaches the terminal unchecked. |

`-authorization` is a written note, not a check: the program cannot know whether the permission is real.
