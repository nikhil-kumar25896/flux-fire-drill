package drill

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"
)

// WriteRunbook always derives findings and actions from the static report.
// Optional local inference can only append a question for the reviewer.
func WriteRunbook(w io.Writer, r Report, model string) error {
	return writeRunbook(w, r, model, &http.Transport{
		// No ProxyFromEnvironment or persistent connections.
		DisableKeepAlives: true, DisableCompression: true, MaxResponseHeaderBytes: 8192,
	})
}

func writeRunbook(w io.Writer, r Report, model string, transport http.RoundTripper) error {
	var b strings.Builder
	print := func(format string, args ...any) { fmt.Fprintf(&b, format, args...) }
	unknown, waiting := 0, 0
	for _, n := range r.Nodes {
		switch {
		case n.unverified():
			unknown++
		case n.State == "blocked":
			waiting++
		}
	}
	print("# Flux recovery runbook\n\n**%s** · Cycle groups %d · Unknown nodes %d · Waiting consumers %d · Ignored objects %d\n\n",
		strings.ToUpper(r.Verdict), len(r.Cycles), unknown, waiting, r.Ignored)
	print("This is a static startup model. It cannot confirm live readiness, access or recovery time.\n")
	print("\n## Assumptions to confirm\n\n")
	print("- [ ] Confirm the render covers one cluster and revision. Verify the required Flux controllers and APIs are available at startup.\n")
	if r.ESO != "" {
		print("- [ ] Confirm `HelmRelease/%s` installs External Secrets Operator.\n", r.ESO)
	}
	for _, s := range r.Seeds {
		print("- [ ] Verify who supplies `%s` before reconciliation and how its availability was tested.\n", s)
	}
	for _, a := range r.Assumptions {
		print("- [ ] %s\n", a)
	}

	for i, cycle := range r.Cycles {
		print("\n## Cycle %d\n\n", i+1)
		for _, e := range cycle {
			print("- `%s` needs `%s` via `%s`.\n", e.From, e.To, e.Via)
		}
		print("\n- [ ] Trace each reference in the render. Identify one prerequisite that can be provided independently or an ordering constraint that can safely change.\n")
	}
	if len(r.Groups) > 0 {
		print("\n## Findings to verify\n")
		for _, g := range r.Groups {
			print("\n### %s\n\n%s\n\n", g.Title, g.Detail)
			for _, id := range g.Members {
				print("- `%s`\n", id)
			}
			print("\n- [ ] %s\n", g.Action)
		}
	} else if unknown > 0 {
		print("\n## Unknown prerequisites\n\n")
		for _, n := range r.Nodes {
			if n.unverified() {
				print("- [ ] `%s` — %s\n", n.ID, n.Reason)
			}
		}
	}
	if len(r.Trials) > 0 {
		print("\n## Independent startup trials\n\nEach trial adds one assumption to the original inventory. No credentials are created.\n\n")
		for _, t := range r.Trials {
			print("- `--seed %s` → **%s**, %d unblocked, %d still unresolved.\n", t.Seed, t.Verdict, t.Unblocked, t.Remaining)
		}
		print("\n- [ ] Verify the source and ownership of each assumed input. For credentials, confirm scope and rotation. Keep secret values out of the report.\n")
	}
	print("\n## Verify recovery\n\n")
	print("- [ ] Re-render the proposed revision. Repeat the analysis with verified assumptions only. Investigate every remaining cycle and unknown.\n")
	print("- [ ] In an isolated rehearsal with empty caches and test identities, record when sources, controllers and consumers become ready. Compare that order to the model.\n")
	print("- [ ] Repeat without each optional bootstrap input. Record the first unavailable dependency, elapsed time and owner for each discrepancy.\n")
	if model != "" {
		print("\n## Optional local AI review\n\n")
		if q := reviewQuestion(model, transport, r, unknown, waiting); q != "" {
			print("Unverified discussion prompt. The static verdict above is unchanged.\n\n    %s\n", q)
		} else {
			print("No usable local model response. The checklist above is entirely deterministic.\n")
		}
	}
	_, err := io.WriteString(w, b.String())
	return err
}

var localModelName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}(:[A-Za-z0-9][A-Za-z0-9._-]{0,63})?$`)
var plainQuestion = regexp.MustCompile(`^[\pL\pN][\pL\pN ,.'’()\-]+\?$`)

func reviewQuestion(model string, transport http.RoundTripper, r Report, unknown, waiting int) string {
	if !localModelName.MatchString(model) || strings.Contains(strings.ToLower(model), "cloud") {
		return ""
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	client := &http.Client{Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	post := func(endpoint string, payload, dst any, limit int64) bool {
		body, err := json.Marshal(payload)
		if err != nil {
			return false
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://127.0.0.1:11434/api/"+endpoint, bytes.NewReader(body))
		if err != nil {
			return false
		}
		req.Header.Set("Content-Type", "application/json")
		res, err := client.Do(req)
		if err != nil {
			return false
		}
		defer res.Body.Close()
		if res.StatusCode != http.StatusOK {
			return false
		}
		raw, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
		return err == nil && int64(len(raw)) <= limit && json.Unmarshal(raw, dst) == nil
	}
	// Require a locally installed GGUF before sending even the aggregate counts.
	var info struct {
		RemoteHost  string                  `json:"remote_host"`
		RemoteModel string                  `json:"remote_model"`
		Details     struct{ Format string } `json:"details"`
	}
	if !post("show", map[string]string{"model": model}, &info, 1<<20) ||
		info.Details.Format != "gguf" || info.RemoteHost != "" || info.RemoteModel != "" {
		return ""
	}

	// Only integer counts can cross this boundary. Do not interpolate report text.
	prompt := fmt.Sprintf("Ask one short plain-text question for a Flux cold-start rehearsal. Focus on verifying a startup assumption. No verdicts, commands, URLs or invented object names. Cycle groups %d, unknown prerequisites %d, waiting consumers %d, assumed startup inputs %d, startup trials %d.",
		len(r.Cycles), unknown, waiting, len(r.Seeds), len(r.Trials))
	var answer struct {
		Response string
		Done     bool
	}
	if !post("generate", map[string]any{"model": model, "prompt": prompt, "stream": false, "think": false,
		"options": map[string]int{"num_predict": 120, "temperature": 0}}, &answer, 16<<10) ||
		!answer.Done || len(answer.Response) > 600 {
		return ""
	}
	// Accept a single plain question and render as indented Markdown code.
	q := strings.Join(strings.Fields(answer.Response), " ")
	if !plainQuestion.MatchString(q) {
		return ""
	}
	return q
}
