package main

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

func TestAnalyzeExamples(t *testing.T) {
	const store = "ClusterSecretStore/demo-vault"
	const auth = "Secret/flux-system/registry-auth"
	for _, tc := range []struct {
		name, file string
		seeds      []string
		exit       int
		verdict    string
		cycles     int
	}{
		{"healthy", "healthy", nil, 0, "clear", 0},
		{"ordering cycle", "order-cycle", nil, 2, "blocked", 1},
		{"missing prerequisite", "missing", nil, 3, "incomplete", 0},
		{"operator deadlock", "deadlock", []string{store}, 2, "blocked", 1},
		{"registry credentials available", "deadlock", []string{store, auth}, 0, "clear", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			args := []string{"analyze", "--format", "json"}
			if tc.file == "deadlock" {
				args = append(args, "--eso", "flux-system/external-secrets")
			}
			for _, seed := range tc.seeds {
				args = append(args, "--seed", seed)
			}
			args = append(args, "examples/"+tc.file+".yaml")
			var out, diag bytes.Buffer
			if got := run(args, strings.NewReader(""), &out, &diag); got != tc.exit {
				t.Fatalf("exit %d, want %d (stderr %q)", got, tc.exit, diag.String())
			}
			// Decode the public wire format independently of the report implementation.
			var report struct {
				Verdict string              `json:"verdict"`
				Cycles  [][]json.RawMessage `json:"cycles"`
			}
			if err := json.Unmarshal(out.Bytes(), &report); err != nil {
				t.Fatalf("expected a single JSON report on stdout: %v", err)
			}
			if report.Verdict != tc.verdict || len(report.Cycles) != tc.cycles {
				t.Fatalf("got %q with %d cycles, want %q with %d", report.Verdict, len(report.Cycles), tc.verdict, tc.cycles)
			}
			for _, cycle := range report.Cycles {
				if len(cycle) == 0 {
					t.Error("empty cycle witness")
				}
			}
		})
	}
}

func TestAnalyzeStdinRedaction(t *testing.T) {
	const marker = "SYNTHETIC_PRIVATE_VALUE"
	const manifest = `apiVersion: v1
kind: Secret
metadata: {namespace: flux-system, name: git-auth}
stringData:
  password: ` + marker + `
---
apiVersion: source.toolkit.fluxcd.io/v1
kind: GitRepository
metadata: {namespace: flux-system, name: apps}
spec:
  interval: 10m
  url: https://git.example.invalid/apps.git
  secretRef: {name: git-auth}
`
	for _, format := range []string{"text", "json", "html", "runbook"} {
		t.Run(format, func(t *testing.T) {
			var out, diag bytes.Buffer
			code := run([]string{"analyze", "--format", format, "-"}, strings.NewReader(manifest), &out, &diag)
			if strings.Contains(out.String(), marker) || strings.Contains(diag.String(), marker) {
				t.Fatal("secret value appeared in CLI output")
			}
			if code != 0 || out.Len() == 0 || (format != "runbook" && !strings.Contains(out.String(), "apps")) {
				t.Fatalf("expected a successful report containing the GitRepository, got exit %d", code)
			}
		})
	}
}

func TestAnalyzeInputErrors(t *testing.T) {
	const marker = "SYNTHETIC_PRIVATE_VALUE"
	for _, tc := range []struct{ name, format, input string }{
		{"malformed YAML", "json", "kind: Secret\nstringData: {password: [" + marker},
		{"unknown format", "xml", "kind: Secret\nstringData: {password: " + marker + "}\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out, diag bytes.Buffer
			code := run([]string{"analyze", "--format", tc.format, "-"}, strings.NewReader(tc.input), &out, &diag)
			if code != 1 || diag.Len() == 0 {
				t.Errorf("expected exit 1 and a diagnostic, got exit %d and %d stderr bytes", code, diag.Len())
			}
			if strings.Contains(out.String(), marker) || strings.Contains(diag.String(), marker) {
				t.Error("input value appeared in error output")
			}
		})
	}
}
