package main

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"text/template"
	"time"
)

func TestVerifyRejectsUnboundedTargets(t *testing.T) {
	for _, args := range []string{
		"", "--namespace demo", "--context lab",
		"--context lab --namespace demo --context other",
		"--context lab --namespace demo --namespace other",
		"--context lab --namespace demo --all-namespaces",
		"--context lab --namespace demo --kustomization ../escape",
		"--context lab --namespace demo --kustomization=-A",
		"--context=--server=bad --namespace demo",
		"--context lab --namespace demo --kustomization x..y",
		"--context lab --namespace demo --kustomization=",
		"--context lab --namespace " + strings.Repeat("a", 64),
		"--context lab --namespace demo Secret/private-identifier",
		"--context lab --namespace demo -o yaml",
		"--context lab --namespace demo --help",
	} {
		t.Run(args, func(t *testing.T) {
			var out, diag bytes.Buffer
			code := verifyWith(strings.Fields(args), &out, &diag, func(context.Context, ...string) (string, error) {
				t.Fatal("unexpected request")
				return "", nil
			})
			if strings.HasSuffix(args, "--help") {
				if code != 0 || out.String() != verifyUsage {
					t.Errorf("help returned %d with output %q", code, out.String())
				}
			} else if code != 1 || diag.String() != verifyUsage || out.Len() != 0 {
				t.Errorf("invalid arguments returned %d, stdout %q, stderr %q", code, out.String(), diag.String())
			}
		})
	}
}

func TestVerifyBoundedRequestsAndProjections(t *testing.T) {
	args := []string{"--context", "demo@lab:zone/unit", "--namespace", "demo-system", "--kustomization", "demo.root"}
	want := []string{
		"deployment/source-controller", "deployment/kustomize-controller",
		"deployment/helm-controller", "deployment/notification-controller",
		"kustomization.kustomize.toolkit.fluxcd.io/demo.root",
	}
	var out, diag bytes.Buffer
	calls := 0
	code := verifyWith(args, &out, &diag, func(ctx context.Context, argv ...string) (string, error) {
		deadline, bounded := ctx.Deadline()
		if !bounded || time.Until(deadline) > 8*time.Second || time.Until(deadline) <= 0 {
			t.Fatal("missing or unexpected timeout")
		}
		if calls >= len(want) || len(argv) != 7 || !slices.Equal(argv[:6], []string{
			"--context=demo@lab:zone/unit", "--namespace=demo-system", "--request-timeout=5s",
			"get", want[calls], "-o",
		}) || !strings.HasPrefix(argv[6], "go-template=") {
			t.Fatalf("unexpected invocation %q", argv)
		}
		calls++
		// Evaluate the real projection against synthetic data, including a
		// private condition message that must never appear in the projection.
		obj := map[string]any{
			"metadata": map[string]any{"generation": 7, "name": "private-identifier"},
			"spec":     map[string]any{"replicas": 2},
			"status": map[string]any{
				"observedGeneration": 7, "replicas": 2, "updatedReplicas": 2,
				"readyReplicas": 2, "availableReplicas": 2,
				"conditions": []map[string]any{
					{"type": "Other", "status": "False"},
					{"type": "Ready", "status": "True", "message": "private-message"},
				},
			},
		}
		tpl := template.Must(template.New("projection").Parse(strings.TrimPrefix(argv[6], "go-template=")))
		var b strings.Builder
		if err := tpl.Execute(&b, obj); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(b.String(), "private") {
			t.Fatal("projection included private metadata or status text")
		}
		return b.String(), nil
	})
	if code != 0 || calls != len(want) || strings.Count(out.String(), " READY\n") != len(want) || diag.Len() != 0 {
		t.Fatalf("got exit %d after %d calls, stdout %q, stderr %q", code, calls, out.String(), diag.String())
	}
	if strings.Contains(out.String(), "demo") || strings.Contains(out.String(), "private") {
		t.Fatal("verification leaked a target name or message")
	}
}

func TestVerifyReadFailuresAndRedaction(t *testing.T) {
	const marker = "private-server-message"
	var out, diag bytes.Buffer
	calls := 0
	code := verifyWith([]string{"--context", "lab", "--namespace", "demo"}, &out, &diag,
		func(context.Context, ...string) (string, error) {
			calls++
			switch calls {
			case 1:
				return "active 1 1 1 1 1 1 1", errors.New(marker)
			case 2:
				return marker, nil
			case 3:
				return "", context.DeadlineExceeded
			default:
				return "active 1 1 1 1 1 0 0", nil
			}
		})
	if code != 3 || calls != 4 || strings.Count(out.String(), "UNKNOWN") != 3 || !strings.Contains(out.String(), "NOT READY") {
		t.Fatalf("got exit %d after %d calls, stdout %q", code, calls, out.String())
	}
	if strings.Contains(out.String(), marker) || diag.Len() != 0 {
		t.Fatal("verification leaked subprocess output")
	}
}

func TestVerifyReadiness(t *testing.T) {
	for _, tc := range []struct {
		raw, want string
		ks        bool
	}{
		{"active 8 8 3 3 3 3 3", "READY", false},
		{"active 8 7 3 3 3 3 3", "UNKNOWN", false},
		{"active 8 8 3 4 3 3 3", "NOT READY", false},
		{"active 8 8 3 3 2 3 3", "NOT READY", false},
		{"active 8 8 3 3 3 3 2", "NOT READY", false},
		{"active 8 8 0 0 0 0 0", "NOT READY", false},
		{"inactive 8 8 3 3 3 3 3", "NOT READY", false},
		{"active 8 8 3 3 x 3 3", "UNKNOWN", false},
		{"active 8 8 True 8", "READY", true},
		{"active 8 8 False 8", "NOT READY", true},
		{"active 8 8 True 7", "UNKNOWN", true},
		{"active 8 8 Unknown 8", "UNKNOWN", true},
		{"active 8 8", "UNKNOWN", true},
		{"inactive 8 8 True 8", "NOT READY", true},
	} {
		if got := readiness(tc.raw, tc.ks); got != tc.want {
			t.Errorf("readiness(%q) = %q, want %q", tc.raw, got, tc.want)
		}
	}
}

func TestVerifyOutputFailure(t *testing.T) {
	var diag bytes.Buffer
	code := verifyWith([]string{"--context", "lab", "--namespace", "demo"}, failingVerifyWriter{}, &diag,
		func(context.Context, ...string) (string, error) { return "active 1 1 1 1 1 1 1", nil })
	if code != 1 || diag.Len() == 0 || strings.Contains(diag.String(), "private") {
		t.Fatalf("got exit %d and stderr %q", code, diag.String())
	}
}

type failingVerifyWriter struct{}

func (failingVerifyWriter) Write([]byte) (int, error) { return 0, errors.New("private write failure") }
