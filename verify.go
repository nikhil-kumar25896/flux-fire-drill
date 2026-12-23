package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const verifyUsage = `Usage
  flux-fire-drill verify --context NAME --namespace NAME [--kustomization NAME]

Read live readiness for four Flux controller Deployments and, optionally,
one Flux Kustomization in the same namespace. Requires a trusted kubectl
and kubeconfig. No default context or namespace. No static verdict changes.

Exit codes
  0  All requested checks ready
  1  Usage or output error
  3  At least one check not ready or unknown
`

// Keep the projection fixed. Only scalar readiness fields cross the process
// boundary. In particular, conditions' messages can contain private details.
const (
	deploymentProjection = `{{if or .metadata.deletionTimestamp .spec.paused}}inactive{{else}}active{{end}} ` +
		`{{.metadata.generation}} {{or .status.observedGeneration 0}} {{.spec.replicas}} ` +
		`{{or .status.replicas 0}} {{or .status.updatedReplicas 0}} {{or .status.readyReplicas 0}} {{or .status.availableReplicas 0}}`
	kustomizationProjection = `{{if or .metadata.deletionTimestamp .spec.suspend}}inactive{{else}}active{{end}} ` +
		`{{.metadata.generation}} {{or .status.observedGeneration 0}} ` +
		`{{range .status.conditions}}{{if eq .type "Ready"}}{{.status}} {{or .observedGeneration $.status.observedGeneration}} {{end}}{{end}}`
)

var (
	contextName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._@:/+-]{0,252}$`)
	dnsLabel    = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]{0,61}[a-z0-9])?$`)
)

func verify(args []string, _ io.Reader, stdout, stderr io.Writer) int {
	return verifyWith(args, stdout, stderr, runKubectl)
}

type kubectlRunner func(context.Context, ...string) (string, error)

func runKubectl(ctx context.Context, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "kubectl", args...)
	cmd.Stderr = io.Discard
	cmd.WaitDelay = time.Second
	out, err := cmd.Output()
	return string(out), err
}

func verifyWith(args []string, stdout, stderr io.Writer, get kubectlRunner) int {
	f := flag.NewFlagSet("verify", flag.ContinueOnError)
	f.SetOutput(io.Discard)
	var target, namespace, ks string
	// Refuse repeats so a second flag cannot change a previously chosen target.
	bind := func(name string, dest *string, valid func(string) bool) {
		f.Func(name, "", func(s string) error {
			if *dest != "" || !valid(s) {
				return errors.New("invalid target")
			}
			*dest = s
			return nil
		})
	}
	bind("context", &target, contextName.MatchString)
	bind("namespace", &namespace, dnsLabel.MatchString)
	bind("kustomization", &ks, func(name string) bool {
		if len(name) > 253 {
			return false
		}
		for _, label := range strings.Split(name, ".") {
			if !dnsLabel.MatchString(label) {
				return false
			}
		}
		return true
	})
	if err := f.Parse(args); err == flag.ErrHelp {
		fmt.Fprint(stdout, verifyUsage)
		return 0
	} else if err != nil || f.NArg() != 0 || target == "" || namespace == "" {
		fmt.Fprint(stderr, verifyUsage)
		return 1
	}

	var report strings.Builder
	report.WriteString("Flux Fire Drill  /  Runtime evidence only\n")
	exit := 0
	check := func(label, resource, projection string) {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		raw, err := get(ctx, "--context="+target, "--namespace="+namespace,
			"--request-timeout=5s", "get", resource, "-o", "go-template="+projection)
		status := "UNKNOWN"
		if err == nil && ctx.Err() == nil {
			status = readiness(raw, projection == kustomizationProjection)
		}
		if status != "READY" {
			exit = 3
		}
		fmt.Fprintf(&report, "  %-36s %s\n", label, status)
	}
	for _, name := range []string{"source-controller", "kustomize-controller", "helm-controller", "notification-controller"} {
		check("Deployment/"+name, "deployment/"+name, deploymentProjection)
	}
	if ks != "" {
		check("Requested Flux Kustomization", "kustomization.kustomize.toolkit.fluxcd.io/"+ks, kustomizationProjection)
	}
	report.WriteString("Current readiness does not establish cold-start recovery or change the static verdict.\n")
	if _, err := io.WriteString(stdout, report.String()); err != nil {
		fmt.Fprintln(stderr, "flux-fire-drill: failed to write verification results")
		return 1
	}
	return exit
}

func readiness(raw string, kustomization bool) string {
	fields := strings.Fields(raw)
	if len(fields) < 3 || (fields[0] != "active" && fields[0] != "inactive") {
		return "UNKNOWN"
	}
	generation, err := strconv.ParseUint(fields[1], 10, 64)
	if err != nil || generation == 0 || fields[1] != fields[2] {
		return "UNKNOWN"
	}
	if fields[0] == "inactive" {
		return "NOT READY"
	}
	if kustomization {
		if len(fields) == 5 && fields[4] == fields[1] {
			switch fields[3] {
			case "True":
				return "READY"
			case "False":
				return "NOT READY"
			}
		}
		return "UNKNOWN"
	}
	if len(fields) != 8 {
		return "UNKNOWN"
	}
	for _, value := range fields[3:] {
		n, err := strconv.ParseUint(value, 10, 32)
		if err != nil {
			return "UNKNOWN"
		}
		if n == 0 || value != fields[3] {
			return "NOT READY"
		}
	}
	return "READY"
}
