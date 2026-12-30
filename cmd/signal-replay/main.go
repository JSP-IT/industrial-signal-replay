// signal-replay replays recorded or synthetic machine signals to a test receiver.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"runtime/debug"
	"strconv"
	"syscall"
	"time"

	"github.com/JSP-IT/industrial-signal-replay/internal/fixture"
	"github.com/JSP-IT/industrial-signal-replay/internal/receiver"
	"github.com/JSP-IT/industrial-signal-replay/internal/replay"
	"github.com/JSP-IT/industrial-signal-replay/internal/report"
	"github.com/JSP-IT/industrial-signal-replay/internal/scenario"
	"github.com/JSP-IT/industrial-signal-replay/internal/sink"
)

var version = ""

// Exit codes.
const (
	exitOK          = 0
	exitIncomplete  = 1 // something was not delivered
	exitUsage       = 2 // wrong options or an invalid file; nothing was sent
	exitInterrupted = 3
)

const usage = `signal-replay replays machine signals from a file to a test receiver.

  signal-replay validate <fixture>...            check fixtures
  signal-replay replay -dry-run [options] <fixture>
                                                 show what a replay would do, without a connection
  signal-replay replay -http <url> [options] <fixture>
  signal-replay replay -mqtt <url> [options] <fixture>
                                                 replay to a receiver or a broker
  signal-replay receive [options]                a local HTTP receiver for trying it out
  signal-replay version

"signal-replay replay -h" and "signal-replay receive -h" list the options.
`

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	code := run(ctx, os.Args[1:], os.Getenv, os.Stdout, os.Stderr)
	stop()
	os.Exit(code)
}

func run(ctx context.Context, args []string, env func(string) string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, usage)
		return exitUsage
	}
	switch args[0] {
	case "validate":
		return validate(args[1:], stdout, stderr)
	case "replay":
		return replayCommand(ctx, args[1:], env, stdout, stderr)
	case "receive":
		return receive(ctx, args[1:], stdout, stderr)
	case "version", "-version", "--version":
		fmt.Fprintln(stdout, "signal-replay", currentVersion())
		return exitOK
	case "help", "-h", "-help", "--help":
		fmt.Fprint(stdout, usage)
		return exitOK
	}
	fmt.Fprintf(stderr, "signal-replay: unknown command %q\n\n%s", args[0], usage)
	return exitUsage
}

func currentVersion() string {
	if version != "" {
		return version
	}
	if info, ok := debug.ReadBuildInfo(); ok && info.Main.Version != "" {
		return info.Main.Version
	}
	return "(devel)"
}

func fail(stderr io.Writer, code int, err error) int {
	fmt.Fprintln(stderr, "signal-replay:", err)
	return code
}

func parse(f *flag.FlagSet, args []string) (int, bool) {
	switch err := f.Parse(args); {
	case errors.Is(err, flag.ErrHelp):
		return exitOK, false
	case err != nil:
		return exitUsage, false
	}
	return 0, true
}

func validate(args []string, stdout, stderr io.Writer) int {
	f := flag.NewFlagSet("validate", flag.ContinueOnError)
	f.SetOutput(stderr)
	if code, ok := parse(f, args); !ok {
		return code
	}
	if f.NArg() == 0 {
		return fail(stderr, exitUsage, errors.New("name at least one fixture"))
	}
	code := exitOK
	for _, path := range f.Args() {
		fx, err := fixture.Load(path)
		if err != nil {
			fmt.Fprintf(stdout, "INVALID %s\n        %v\n", path, err)
			code = exitUsage
			continue
		}
		s := fx.Stats()
		fmt.Fprintf(stdout, "OK      %s\n        %d signals, %d samples, %s, %d duplicate timestamps, %d counter resets\n",
			path, len(fx.Signals), len(fx.Samples), fx.Span(), s.DuplicateTimestamps, s.CounterResets)
	}
	return code
}

func replayCommand(ctx context.Context, args []string, env func(string) string, stdout, stderr io.Writer) int {
	f := flag.NewFlagSet("replay", flag.ContinueOnError)
	f.SetOutput(stderr)
	var (
		httpURL       = f.String("http", "", "send to this HTTP `url` with POST")
		mqttURL       = f.String("mqtt", "", "publish to this MQTT broker `url`, such as mqtt://127.0.0.1:1883")
		dryRun        = f.Bool("dry-run", false, "show the decisions and send nothing")
		scenarioPath  = f.String("scenario", "", "`file` that describes delays, missing data and disconnections")
		seed          = f.String("seed", "", "`number` that replaces the scenario's seed")
		speed         = f.String("speed", "1", "how many times faster than real time, or max")
		timestamps    = f.String("timestamps", "original", "original, or now to move the times to the present")
		runID         = f.String("run-id", "", "`id` in every message (default: from the plan, the same on every run)")
		output        = f.String("output", "", "write the results as JSON to this `file`; - is standard output")
		force         = f.Bool("force", false, "replace an existing output file")
		records       = f.Bool("records", false, "include every sample in the JSON results")
		rate          = f.Float64("rate", 200, "attempts per second at most, retries included")
		concurrency   = f.Int("concurrency", 1, "simultaneous sends at most; over 1 the order can change")
		attempts      = f.Int("attempts", 3, "attempts per message at most")
		backoff       = f.Duration("backoff", 500*time.Millisecond, "wait before the first retry; doubles each time")
		timeout       = f.Duration("timeout", 10*time.Second, "time limit of one attempt")
		stopAfter     = f.Int("stop-after", 20, "give up after this many failed messages in a row")
		maxDuration   = f.Duration("max-duration", 24*time.Hour, "refuse a replay that would take longer")
		topicPrefix   = f.String("topic-prefix", "signal-replay", "MQTT topic before the signal's id")
		qos           = f.Int("qos", 1, "MQTT quality of service, 0 or 1")
		caFile        = f.String("ca-file", "", "PEM `file` of a private certificate authority")
		allowRemote   = f.Bool("allow-remote", false, "allow a receiver on another computer")
		authorization = f.String("authorization", "", "who has allowed the test on another computer; saved in the results")
	)
	f.Usage = func() {
		fmt.Fprint(stderr, "signal-replay replay [options] <fixture>\n\n")
		f.PrintDefaults()
		fmt.Fprint(stderr, "\nCredentials come only from the environment: SIGNAL_REPLAY_HTTP_TOKEN,\nSIGNAL_REPLAY_MQTT_USERNAME and SIGNAL_REPLAY_MQTT_PASSWORD.\n")
	}
	if code, ok := parse(f, args); !ok {
		return code
	}
	bad := func(format string, a ...any) int { return fail(stderr, exitUsage, fmt.Errorf(format, a...)) }
	if f.NArg() != 1 {
		return bad("name one fixture, after the options")
	}
	targets := 0
	for _, set := range []bool{*httpURL != "", *mqttURL != "", *dryRun} {
		if set {
			targets++
		}
	}
	if targets != 1 {
		return bad("choose one of -dry-run, -http and -mqtt")
	}

	fx, err := fixture.Load(f.Arg(0))
	if err != nil {
		return bad("%s: %w", f.Arg(0), err)
	}
	sc := &scenario.Scenario{}
	if *scenarioPath != "" {
		if sc, err = scenario.Load(*scenarioPath); err != nil {
			return bad("%s: %w", *scenarioPath, err)
		}
	}
	if *seed != "" {
		if sc.Seed, err = strconv.ParseUint(*seed, 10, 64); err != nil || sc.Seed > scenario.MaxSeed {
			return bad("the seed must be a whole number from 0 to %d", uint64(scenario.MaxSeed))
		}
	}
	plan, err := scenario.Build(fx, sc)
	if err != nil {
		return bad("%w", err)
	}

	o := replay.Options{RunID: *runID, Seed: sc.Seed, Rate: *rate, Concurrency: *concurrency, Attempts: *attempts,
		Backoff: *backoff, Timeout: *timeout, StopAfter: *stopAfter}
	if *speed != "max" {
		if o.Speed, err = strconv.ParseFloat(*speed, 64); err != nil || o.Speed == 0 {
			return bad("the speed must be a number from %v to %v, or max", replay.MinSpeed, replay.MaxSpeed)
		}
	}
	switch *timestamps {
	case "original":
	case "now":
		o.Rebase = true
	default:
		return bad("timestamps must be original or now")
	}
	if o.RunID == "" {
		o.RunID = plan.SHA256[:16]
	} else if !receiver.ValidRunID(o.RunID) {
		return bad("the run id may have 1 to 64 letters, digits, '.', '_' and '-'")
	}
	if err := o.Validate(); err != nil {
		return bad("%w", err)
	}
	if d := replay.Duration(plan, o.Speed); d > *maxDuration {
		return bad("the replay would take %s, over the limit of %s; use a higher -speed or -max-duration", d.Round(time.Second), *maxDuration)
	}

	rep := report.New(currentVersion(), fx, sc, plan, o)
	if *dryRun {
		return write(rep, plan, fx, nil, *output, *force, *records, exitOK, stdout, stderr)
	}

	permission := sink.Permission{AllowRemote: *allowRemote, Authorization: *authorization}
	tlsConfig, err := sink.TLSConfig(*caFile)
	if err != nil {
		return bad("%s: %w", *caFile, err)
	}
	var target replay.Sink
	var destination *sink.Destination
	if *httpURL != "" {
		if destination, err = sink.ParseDestination(*httpURL, false, permission); err != nil {
			return bad("%w", err)
		}
		target, err = sink.NewHTTP(destination, tlsConfig, env("SIGNAL_REPLAY_HTTP_TOKEN"), currentVersion())
	} else {
		if destination, err = sink.ParseDestination(*mqttURL, true, permission); err != nil {
			return bad("%w", err)
		}
		if *qos != 0 && *qos != 1 {
			return bad("the QoS must be 0 or 1")
		}
		target, err = sink.NewMQTT(destination, tlsConfig, sink.MQTTOptions{TopicPrefix: *topicPrefix, QoS: byte(*qos),
			Username: env("SIGNAL_REPLAY_MQTT_USERNAME"), Password: env("SIGNAL_REPLAY_MQTT_PASSWORD"), Timeout: *timeout})
	}
	if err != nil {
		return bad("%w", err)
	}
	if err := writable(*output, *force); err != nil { // before sending anything
		return fail(stderr, exitUsage, err)
	}

	fmt.Fprintf(stderr, "Replaying to %s, about %s. Ctrl+C stops.\n", destination, replay.Duration(plan, o.Speed).Round(time.Second))
	started := time.Now()
	outcomes, err := replay.Run(ctx, fx, plan, target, o)
	rep.Finish(destination.String(), destination.Remote, *authorization, started, time.Since(started), outcomes, err)
	code := exitOK
	switch {
	case ctx.Err() != nil:
		code = exitInterrupted
	case err != nil:
		fmt.Fprintln(stderr, "signal-replay:", err)
		code = exitIncomplete
	case !rep.Complete():
		code = exitIncomplete
	}
	return write(rep, plan, fx, outcomes, *output, *force, *records, code, stdout, stderr)
}

func write(rep *report.Report, plan *scenario.Plan, fx *fixture.Fixture, outcomes []replay.Outcome, output string, force, records bool, code int, stdout, stderr io.Writer) int {
	if records {
		rep.AddRecords(plan, fx, outcomes)
	}
	if output != "-" {
		rep.Text(stdout)
	}
	if output == "" {
		if records {
			rep.TextRecords(stdout)
		}
		return code
	}
	out := stdout
	if output != "-" {
		if err := writable(output, force); err != nil {
			return fail(stderr, exitUsage, err)
		}
		mode := os.O_WRONLY | os.O_CREATE | os.O_EXCL
		if force {
			mode = os.O_WRONLY | os.O_CREATE | os.O_TRUNC
		}
		file, err := os.OpenFile(output, mode, 0o644)
		if err != nil {
			return fail(stderr, exitUsage, err)
		}
		defer file.Close()
		out = file
	}
	e := json.NewEncoder(out)
	e.SetIndent("", "  ")
	if err := e.Encode(rep); err != nil {
		return fail(stderr, exitUsage, fmt.Errorf("writing the results: %w", err))
	}
	return code
}

func writable(path string, force bool) error {
	if path == "" || path == "-" {
		return nil
	}
	info, err := os.Lstat(path)
	switch {
	case errors.Is(err, os.ErrNotExist):
		if d, err := os.Stat(filepath.Dir(path)); err != nil || !d.IsDir() {
			return fmt.Errorf("the folder of %s does not exist", path)
		}
		return nil
	case err != nil:
		return err
	case !info.Mode().IsRegular():
		return fmt.Errorf("%s is not a regular file", path)
	case !force:
		return fmt.Errorf("%s exists; -force replaces it", path)
	}
	return nil
}

func receive(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	f := flag.NewFlagSet("receive", flag.ContinueOnError)
	f.SetOutput(stderr)
	listen := f.String("listen", "127.0.0.1:8640", "`address` to listen on")
	allowRemote := f.Bool("allow-remote", false, "allow an address that other computers can reach; there is no sign-in")
	failEvery := f.Int("fail-every", 0, "answer every `n`th request with 503, to try the retries")
	count := f.Int("count", 0, "stop after `n` events")
	quiet := f.Bool("quiet", false, "show only the summary")
	if code, ok := parse(f, args); !ok {
		return code
	}
	host, _, err := net.SplitHostPort(*listen)
	switch {
	case f.NArg() > 0 || *failEvery < 0 || *failEvery == 1 || *count < 0:
		return fail(stderr, exitUsage, errors.New("wrong options; fail-every must be at least 2"))
	case err != nil:
		return fail(stderr, exitUsage, errors.New("listen must be an address and a port, such as 127.0.0.1:8640"))
	case !sink.IsLocal(host) && !*allowRemote:
		return fail(stderr, exitUsage, errors.New("other computers could reach this address; use 127.0.0.1, or add -allow-remote"))
	}
	listener, err := net.Listen("tcp", *listen)
	if err != nil {
		return fail(stderr, exitIncomplete, err)
	}
	ctx, stop := context.WithCancel(ctx)
	defer stop()
	received := 0
	r := &receiver.Receiver{FailEvery: *failEvery, OnEvent: func(e receiver.Event) {
		if !*quiet {
			fmt.Fprintf(stdout, "%s  %-28s %s %s\n", e.Time, e.Signal, e.Value, e.Unit)
		}
		if received++; received == *count {
			stop()
		}
	}}
	server := r.Server()
	fmt.Fprintf(stderr, "Receiving on http://%s/events. Ctrl+C stops.\n", listener.Addr())
	done := make(chan error, 1)
	go func() { done <- server.Serve(listener) }()
	select {
	case err := <-done:
		return fail(stderr, exitIncomplete, err)
	case <-ctx.Done():
	}
	c, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = server.Shutdown(c)
	n := r.Counts()
	fmt.Fprintf(stdout, "%d requests: %d events, %d duplicates, %d refused, %d simulated failures\n",
		n.Requests, n.Accepted, n.Duplicates, n.Refused, n.Failures)
	return exitOK
}
