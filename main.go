// Command flux-fire-drill checks a rendered Flux inventory for bootstrap loops.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/nikhil-kumar25896/flux-fire-drill/internal/drill"
)

const usage = `Flux Fire Drill · Static bootstrap analysis for Flux

Usage
  flux-fire-drill analyze [flags] FILE | DIRECTORY | -
  flux-fire-drill compare BEFORE.json AFTER.json
  flux-fire-drill verify --context NAME --namespace NAME [--kustomization NAME]
  flux-fire-drill help

Input is one cluster's rendered manifests, as multi-document YAML, a flat
directory of manifests, or stdin. Put flags before the path.

  --eso namespace/name    HelmRelease that installs External Secrets Operator
  --seed Kind/ns/name     Assume a prerequisite already exists (repeatable)
                          Cluster-scoped example: ClusterSecretStore/demo-vault
  --config FILE           Explicit bootstrap assumptions and delivery order
  --format FORMAT         text (default), json, html or runbook
  --local-model MODEL     Opt-in local Ollama review for runbook output only

Example
  flux-fire-drill analyze --eso flux-system/external-secrets \
    --seed ClusterSecretStore/demo-vault examples/deadlock.yaml

Exit codes
  0  Clear under the stated assumptions           1  Usage, input or output error
  2  Circular prerequisite detected                3  Incomplete evidence

Analyze runs offline by default. Verify is a separate read-only kubectl check.
A clear model does not prove disaster recovery.
`

func main() { os.Exit(run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr)) }

func run(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	if len(args) == 0 || args[0] == "help" || args[0] == "-h" || args[0] == "--help" {
		fmt.Fprint(stdout, usage)
		return 0
	}
	if args[0] == "compare" {
		return compare(args[1:], stdout, stderr)
	}
	if args[0] == "verify" {
		return verify(args[1:], stdin, stdout, stderr)
	}
	if args[0] != "analyze" {
		fmt.Fprint(stderr, usage)
		return 1
	}
	f := flag.NewFlagSet("analyze", flag.ContinueOnError)
	f.SetOutput(io.Discard)
	format := f.String("format", "text", "")
	opts := drill.Options{}
	f.StringVar(&opts.ConfigPath, "config", "", "")
	model := f.String("local-model", "", "")
	f.StringVar(&opts.ESO, "eso", "", "")
	f.Func("seed", "", func(s string) error { opts.Seeds = append(opts.Seeds, s); return nil })
	if err := f.Parse(args[1:]); err == flag.ErrHelp {
		fmt.Fprint(stdout, usage)
		return 0
	} else if err != nil || f.NArg() != 1 || (*format != "json" && *format != "html" && *format != "text" && *format != "runbook") || (*model != "" && *format != "runbook") {
		fmt.Fprint(stderr, usage)
		return 1
	}

	r, err := drill.Analyze(f.Arg(0), stdin, opts)
	if err != nil {
		fmt.Fprintln(stderr, "flux-fire-drill:", err)
		return 1
	}
	switch *format {
	case "json":
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		err = enc.Encode(r)
	case "runbook":
		err = drill.WriteRunbook(stdout, r, *model)
	case "html":
		err = drill.WriteHTML(stdout, r)
	default:
		_, err = io.WriteString(stdout, summary(r))
	}
	if err != nil {
		fmt.Fprintln(stderr, "flux-fire-drill: failed to write report")
		return 1
	}
	return r.ExitCode()
}

func summary(r drill.Report) string {
	var out strings.Builder
	fmt.Fprintf(&out, "Flux Fire Drill  /  %s\n", strings.ToUpper(r.Verdict))
	fmt.Fprintf(&out, "Modeled nodes  %d   ·   Cycle groups  %d   ·   Ignored objects  %d\n", len(r.Nodes), len(r.Cycles), r.Ignored)
	if r.ESO != "" {
		fmt.Fprintln(&out, "ESO installed by HelmRelease/"+r.ESO)
	}
	if len(r.Seeds) > 0 {
		fmt.Fprintln(&out, "Assumed at startup:", strings.Join(r.Seeds, ", "))
	}
	for _, a := range r.Assumptions {
		fmt.Fprintln(&out, "  ·", a)
	}
	if len(r.Groups) > 0 {
		fmt.Fprintf(&out, "\nBootstrap checks (%d)\n", len(r.Groups))
		for _, g := range r.Groups {
			fmt.Fprintf(&out, "  %s (%d) · %s\n    %s\n", g.Title, len(g.Members), g.Detail, g.Action)
			if len(g.Members) == 1 && g.Members[0] != g.Title {
				fmt.Fprintln(&out, "    "+g.Members[0])
			}
		}
	}
	for i, cycle := range r.Cycles {
		fmt.Fprintf(&out, "\nLoop %d · each step needs the next\n", i+1)
		for _, e := range cycle {
			fmt.Fprintf(&out, "  %s  [%s]\n", e.From, e.Via)
		}
		fmt.Fprintf(&out, "  ↳ back to %s\n", cycle[0].From)
	}
	if len(r.Trials) > 0 {
		fmt.Fprintln(&out, "\nWhat if a prerequisite were available at startup?")
	}
	for _, t := range r.Trials {
		fmt.Fprintf(&out, "  --seed %s → %s (%d unblocked, %d unresolved)\n", t.Seed, t.Verdict, t.Unblocked, t.Remaining)
	}
	fmt.Fprintln(&out, "\nInventory")
	for _, n := range r.Nodes {
		status := n.State
		if n.Wave > 0 {
			status = fmt.Sprintf("wave %d", n.Wave)
		}
		fmt.Fprintf(&out, "  %-9s %s", status, n.ID)
		if n.Reason != "" && n.State == "blocked" {
			fmt.Fprint(&out, " · ", n.Reason)
		}
		fmt.Fprintln(&out)
	}
	fmt.Fprintln(&out, "\nStatic model only. Verify external access and test recovery separately.")
	return out.String()
}
