# Security policy

Please report vulnerabilities privately: open the **Security** tab of the repository and choose
**Report a vulnerability**. Do not open a public issue. Only the latest release gets fixes.

Of special interest:

- a connection to another computer without `-allow-remote` and `-authorization`, or to any address other than the given one;
- a credential, or the query part of an address, in the output, the results or an error message;
- a way past the limits on rate, retries, simultaneous sends or file sizes;
- text from a fixture, scenario or received message that reaches the terminal with control characters;
- a fixture that changes the MQTT topic outside the chosen prefix;
- the included receiver being reachable from other computers by default.

The included receiver and the Mosquitto example have no sign-in. They are for one computer only.
See [Safety](docs/safety.md) for what the user must take care of.
