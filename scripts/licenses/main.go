// licenses collects the licences of everything that the program contains on any release target, and fails when one of
// them does not suit an Apache-2.0 application.
//
//	go run ./scripts/licenses            check and list
//	go run ./scripts/licenses -o file    also write the texts
package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

var targets = []string{"linux/amd64", "linux/arm64", "darwin/amd64", "darwin/arm64", "windows/amd64", "windows/arm64"}

var programs = []string{"./cmd/signal-replay"}

type module struct {
	Path, Version, Dir string
	Main               bool
}

func main() {
	out := flag.String("o", "", "write the texts to this file")
	flag.Parse()
	if err := run(*out); err != nil {
		fmt.Fprintln(os.Stderr, "licenses:", err)
		os.Exit(1)
	}
}

func run(out string) error {
	modules := map[string]module{}
	for _, t := range targets {
		if err := list(t, modules); err != nil {
			return err
		}
	}
	root, err := exec.Command("go", "env", "GOROOT").Output()
	if err != nil {
		return err
	}
	modules["Go standard library"] = module{Path: "Go standard library", Dir: strings.TrimSpace(string(root))}

	var texts bytes.Buffer
	fmt.Fprintln(&texts, "signal-replay contains the software below, under these licences.")
	var bad []string
	for _, name := range slices.Sorted(maps.Keys(modules)) {
		m := modules[name]
		found, err := files(m.Dir)
		if err != nil {
			return err
		}
		title := strings.TrimSpace(m.Path + " " + m.Version)
		kinds := map[string]bool{}
		for _, f := range found {
			raw, err := os.ReadFile(f)
			if err != nil {
				return err
			}
			if k := kind(string(raw)); k != "" {
				kinds[k] = true
			}
			fmt.Fprintf(&texts, "\n%s\n%s (%s)\n\n%s\n", strings.Repeat("=", 80), title, filepath.Base(f), bytes.TrimSpace(raw))
		}
		fmt.Printf("%s: %s\n", title, strings.Join(slices.Sorted(maps.Keys(kinds)), ", "))
		if len(kinds) == 0 {
			bad = append(bad, title)
		}
	}
	if len(bad) > 0 {
		return fmt.Errorf("no licence that this project accepts: %s", strings.Join(bad, ", "))
	}
	if out == "" {
		return nil
	}
	return os.WriteFile(out, texts.Bytes(), 0o644)
}

func list(target string, modules map[string]module) error {
	system, arch, _ := strings.Cut(target, "/")
	cmd := exec.Command("go", append([]string{"list", "-deps", "-json=Module"}, programs...)...)
	cmd.Env = append(os.Environ(), "GOOS="+system, "GOARCH="+arch, "CGO_ENABLED=0")
	cmd.Stderr = os.Stderr
	raw, err := cmd.Output()
	if err != nil {
		return err
	}
	for d := json.NewDecoder(bytes.NewReader(raw)); ; {
		var p struct{ Module *module }
		if err := d.Decode(&p); errors.Is(err, io.EOF) {
			return nil
		} else if err != nil {
			return err
		}
		if p.Module != nil && !p.Module.Main {
			modules[p.Module.Path] = *p.Module
		}
	}
}

// edl-v10 is the licence that this project chooses for Eclipse Paho, which is offered under EPL-2.0 or EDL-1.0.
var licenceFile = regexp.MustCompile(`(?i)^(licen[cs]e|copying|notice|patents|edl-v10)([._-].*)?$`)

func files(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var found []string
	for _, e := range entries {
		if !e.IsDir() && licenceFile.MatchString(e.Name()) {
			found = append(found, filepath.Join(dir, e.Name()))
		}
	}
	return found, nil
}

// kind recognizes the accepted licences by their own words. Anything else gives "", which is a failure.
func kind(text string) string {
	t := strings.Join(strings.Fields(text), " ")
	has := func(s string) bool { return strings.Contains(t, s) }
	switch {
	case has("GENERAL PUBLIC LICENSE") || has("Mozilla Public License"):
		return ""
	case has("Apache License") && has("Version 2.0"):
		return "Apache-2.0"
	case has("Permission is hereby granted, free of charge"):
		return "MIT"
	case has("Redistribution and use in source and binary forms"):
		return "BSD"
	case has("Permission to use, copy, modify, and/or distribute this software") || has("Permission to use, copy, modify, and distribute this software"):
		return "ISC"
	}
	return ""
}
