package drill

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

type mockLocal func(*http.Request) (*http.Response, error)

func (m mockLocal) RoundTrip(req *http.Request) (*http.Response, error) { return m(req) }

func mockReply(status int, body string) *http.Response {
	return &http.Response{StatusCode: status, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body))}
}

const localMetadata = `{"details":{"format":"gguf"}}`

func TestRunbookOffline(t *testing.T) {
	r, err := Analyze("../../examples/deadlock.yaml", nil, Options{ESO: "flux-system/external-secrets", Seeds: []string{"ClusterSecretStore/demo-vault"}})
	if err != nil {
		t.Fatal(err)
	}
	var a, b bytes.Buffer
	if err := writeRunbook(&a, r, "", mockLocal(func(*http.Request) (*http.Response, error) {
		t.Fatal("implicit inference request")
		return nil, nil
	})); err != nil {
		t.Fatal(err)
	}
	if err := WriteRunbook(&b, r, ""); err != nil {
		t.Fatal(err)
	}
	if a.String() != b.String() || strings.Contains(a.String(), "local AI") {
		t.Fatal("unexpected AI or nondeterministic output")
	}
	for _, text := range []string{"**BLOCKED**", "Cycle 1", "spec.secretRef", "ClusterSecretStore/demo-vault", "--seed Secret/flux-system/registry-auth", "## Verify recovery"} {
		if !strings.Contains(a.String(), text) {
			t.Errorf("missing %q", text)
		}
	}
}

func TestRunbookOnlySendsCounts(t *testing.T) {
	const marker = "private-marker"
	r := Report{Verdict: "incomplete", ESO: marker, Assumptions: []string{marker}, Seeds: []string{marker},
		Groups: []FindingGroup{{Title: "Unverified sources", Detail: marker, Action: "Verify ownership.", Members: []string{marker}}},
		Nodes:  []Node{{ID: marker, State: "unknown", Origin: marker, Reason: marker}},
		Trials: []Trial{{Seed: marker, Verdict: marker}}}
	var out bytes.Buffer
	calls := 0
	err := writeRunbook(&out, r, "local:1b", mockLocal(func(req *http.Request) (*http.Response, error) {
		calls++
		if req.Method != "POST" || req.URL.Scheme != "http" || req.URL.Host != "127.0.0.1:11434" || req.URL.RawQuery != "" {
			t.Fatalf("unexpected request %s %s", req.Method, req.URL)
		}
		deadline, ok := req.Context().Deadline()
		if !ok || time.Until(deadline) > 20*time.Second {
			t.Fatal("missing deadline")
		}
		raw, err := io.ReadAll(req.Body)
		if err != nil || bytes.Contains(raw, []byte(marker)) {
			t.Fatal("could not verify data boundary")
		}
		var body map[string]any
		if json.Unmarshal(raw, &body) != nil || body["model"] != "local:1b" || body["tools"] != nil {
			t.Fatal("unexpected payload")
		}
		if calls == 1 && req.URL.Path == "/api/show" && len(body) == 1 {
			return mockReply(200, localMetadata), nil
		}
		if calls != 2 || req.URL.Path != "/api/generate" || body["stream"] != false || !strings.Contains(string(raw), "unknown prerequisites 1") {
			t.Fatal("unexpected generation request")
		}
		return mockReply(200, `{"done":true,"response":"Which team verifies\nstartup access?"}`), nil
	}))
	if err != nil || calls != 2 || r.ExitCode() != 3 {
		t.Fatalf("got %d calls, exit %d, error %v", calls, r.ExitCode(), err)
	}
	for _, text := range []string{"**INCOMPLETE**", "Unverified sources", "Verify ownership.", "    Which team verifies startup access?"} {
		if !strings.Contains(out.String(), text) {
			t.Errorf("missing %q", text)
		}
	}
}

func TestRunbookMissingEvidence(t *testing.T) {
	r, err := Analyze("../../examples/missing.yaml", nil, Options{})
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := WriteRunbook(&out, r, ""); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"**INCOMPLETE**", "Secret/flux-system/git-auth", "Secret prerequisite", "## Verify recovery"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("missing %q", want)
		}
	}
}

func TestRunbookFallback(t *testing.T) {
	for _, tc := range []struct {
		name, model, reply string
		calls              int
	}{
		{"remote tag", "tiny:cloud", "", 0},
		{"remote host", "https://example.invalid", "", 0},
		{"redirect", "tiny", "", 1},
		{"unavailable", "tiny", "", 1},
		{"remote metadata", "tiny", `{"details":{"format":"gguf"},"remote_model":"cloud"}`, 1},
		{"unknown model", "tiny", `{}`, 1},
		{"service error", "tiny", `{"error":"private-marker"}`, 2},
		{"missing completion", "tiny", `{"response":"private-marker?"}`, 2},
		{"markdown injection", "tiny", `{"done":true,"response":"Use ![private-marker](https://example.invalid)?"}`, 2},
		{"terminal control", "tiny", `{"done":true,"response":"private-marker\u001b[2J?"}`, 2},
		{"oversized payload", "tiny", strings.Repeat(" ", 16385) + `{"done":true,"response":"private-marker?"}`, 2},
		{"oversized question", "tiny", `{"done":true,"response":"private-marker` + strings.Repeat("x", 601) + `?"}`, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out bytes.Buffer
			calls := 0
			err := writeRunbook(&out, Report{Verdict: "clear"}, tc.model, mockLocal(func(req *http.Request) (*http.Response, error) {
				calls++
				if calls > tc.calls {
					t.Fatal("unexpected network attempt")
				}
				switch tc.name {
				case "redirect":
					res := mockReply(307, "private-marker")
					res.Header.Set("Location", "https://example.invalid/")
					return res, nil
				case "unavailable":
					return nil, errors.New("private-marker")
				}
				if tc.calls == 2 && calls == 1 {
					return mockReply(200, localMetadata), nil
				}
				return mockReply(200, tc.reply), nil
			}))
			if err != nil || calls != tc.calls || !strings.Contains(out.String(), "No usable local model response") || !strings.Contains(out.String(), "**CLEAR**") || strings.Contains(out.String(), "private-marker") {
				t.Errorf("unsafe fallback, calls %d, error %v", calls, err)
			}
		})
	}
}
