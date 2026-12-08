package main

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"
)

func TestRunSubcommandDispatch(t *testing.T) {
	var out bytes.Buffer
	if err := run(nil, &out); err == nil {
		t.Fatal("expected error when no subcommand is given")
	}
	if !strings.Contains(out.String(), "solly serve") {
		t.Fatalf("expected usage in output, got %q", out.String())
	}

	out.Reset()
	if err := run([]string{"help"}, &out); err != nil {
		t.Fatalf("help subcommand failed: %v", err)
	}
	if !strings.Contains(out.String(), "Usage:") {
		t.Fatalf("expected usage header, got %q", out.String())
	}

	out.Reset()
	if err := run([]string{"version"}, &out); err != nil {
		t.Fatalf("version subcommand failed: %v", err)
	}
	if !strings.Contains(out.String(), "solly ") {
		t.Fatalf("expected version output, got %q", out.String())
	}

	out.Reset()
	if err := run([]string{"unknown"}, &out); err == nil {
		t.Fatal("expected error for unknown subcommand")
	}
}

func TestRunServeRejectsNonLoopbackWithoutToken(t *testing.T) {
	tmp := t.TempDir()
	cfgPath := filepath.Join(tmp, "config.json")
	var out bytes.Buffer
	err := run([]string{
		"serve",
		"-config", cfgPath,
		"-http", "0.0.0.0:8080",
		"-data-dir", filepath.Join(tmp, "data"),
		"-no-connect",
		"-no-scan",
	}, &out)
	if err == nil {
		t.Fatal("expected solly serve to reject non-loopback HTTP address without auth token")
	}
}
