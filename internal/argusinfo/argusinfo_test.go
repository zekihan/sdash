package argusinfo

import (
	"embed"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// The fixture follows status.Summary, status.Row, and alert.ItemStatus in Argus.
//
//go:embed testdata/summary.json
var fixtures embed.FS

const initialToken = "sdash-test-token"

func TestSummary(t *testing.T) {
	t.Parallel()

	fixture, err := fixtures.ReadFile("testdata/summary.json")
	if err != nil {
		t.Fatal(err)
	}

	var requests atomic.Int32

	handler := http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		requests.Add(1)

		if request.Method != http.MethodGet || request.URL.RequestURI() != "/v1/summary" {
			t.Errorf("unexpected request: %s %s", request.Method, request.URL.RequestURI())
		}

		if got := request.Header.Get("Authorization"); got != "Bearer "+initialToken {
			t.Error("request did not carry the configured bearer token")
			writer.WriteHeader(http.StatusUnauthorized)

			return
		}

		_, _ = writer.Write(fixture)
	})
	client, _, _ := testClient(t, handler)

	summary, err := client.Summary(t.Context())
	if err != nil {
		t.Fatal(err)
	}

	if !summary.Available || summary.Total != 3 || summary.Up != 1 || summary.Down != 2 ||
		len(summary.Endpoints) != 3 || requests.Load() != 1 {
		t.Fatalf("unexpected summary: %+v, requests = %d", summary, requests.Load())
	}

	checkPending(t, &summary.Endpoints[0])
	checkVolume(t, &summary.Endpoints[1])
	checkRecovered(t, &summary.Endpoints[2])
}

func checkPending(t *testing.T, pending *Endpoint) {
	t.Helper()

	if pending.Name != "internet" || pending.Up || pending.Uptime != nil ||
		pending.LatencyMs != nil || pending.LastFailureAt != nil {
		t.Errorf("unexpected singleton: %+v", pending)
	}
}

func checkVolume(t *testing.T, volume *Endpoint) {
	t.Helper()

	if volume.Name != "monitoring/db" || volume.Group != "longhorn/volumes" || volume.Up ||
		volume.Uptime == nil || *volume.Uptime != 50 || volume.LastFailureAt == nil ||
		volume.LastFailureAt.Format(time.RFC3339) != "2026-12-01T11:59:52Z" {
		t.Errorf("unexpected failing volume: %+v", volume)
	}

	if len(volume.Failures) != 2 || volume.Failures[0].Dimension != "robustness" ||
		volume.Failures[0].Reason != "degraded" ||
		volume.Failures[0].Since.Format(time.RFC3339) != "2026-12-01T11:47:00Z" {
		t.Errorf("unexpected failing dimensions: %+v", volume.Failures)
	}
}

func checkRecovered(t *testing.T, web *Endpoint) {
	t.Helper()

	if !web.Up || web.LatencyMs == nil || *web.LatencyMs != 5.25 ||
		web.Uptime == nil || *web.Uptime != 99.2 || web.LastFailureAt == nil {
		t.Errorf("unexpected recovered check: %+v", web)
	}
}

func TestSummaryKeepsAllItemsAndOnlyReasonCodes(t *testing.T) {
	t.Parallel()

	const itemCount = 140

	client, _, _ := testClient(
		t,
		http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
			_, _ = io.WriteString(writer, `{"asOf":"2026-12-01T12:00:00Z","items":[`)

			for idx := range itemCount {
				if idx > 0 {
					_, _ = io.WriteString(writer, ",")
				}

				_, _ = fmt.Fprintf(
					writer,
					`{"collection":"probes/core","item":"item-%03d","group":"probes/core",`+
						`"healthy":false,"failures":[{"dimension":"status","reason":"bad_status(secret text)",`+
						`"since":"2026-12-01T11:47:00Z"}],"incidentState":"none","lastLatencyMs":null,`+
						`"uptime":null,"observedSeconds":0,"lastFailureAt":null,"failures24h":0}`,
					idx,
				)
			}

			_, _ = io.WriteString(writer, `],"historyAvailable":false}`)
		}),
	)

	summary, err := client.Summary(t.Context())
	if err != nil || len(summary.Endpoints) != itemCount {
		t.Fatalf("summary = %+v, error = %v", summary, err)
	}

	encoded, err := json.Marshal(summary)
	if err != nil {
		t.Fatal(err)
	}

	if strings.Contains(string(encoded), "secret text") ||
		summary.Endpoints[0].Failures[0].Reason != "unknown" {
		t.Error("summary retained a non-code reason")
	}
}

func TestSummaryRejectsBadResponses(t *testing.T) {
	t.Parallel()

	const empty = `{"asOf":"2026-12-01T12:00:00Z","items":[],"historyAvailable":false}`
	for _, test := range []struct {
		want error
		name string
		body string
	}{
		{name: "at limit", body: empty + strings.Repeat(" ", maxResponseBytes-len(empty)), want: nil},
		{name: "over limit", body: empty + strings.Repeat(" ", maxResponseBytes-len(empty)+1), want: ErrBadResponse},
		{name: "truncated", body: `{"items":[],"truncated":true}`, want: ErrBadResponse},
		{name: "missing items", body: `{"historyAvailable":false}`, want: ErrBadResponse},
		{name: "invalid JSON", body: `{"items":[}`, want: ErrBadResponse},
		{name: "missing verdict", body: `{"items":[{"collection":"internet","item":""}]}`, want: ErrBadResponse},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			client, _, _ := testClient(
				t,
				http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
					_, _ = io.WriteString(writer, test.body)
				}),
			)

			summary, err := client.Summary(t.Context())
			if !errors.Is(err, test.want) {
				t.Fatalf("Summary = %+v, %v, want error %v", summary, err, test.want)
			}

			if test.want == nil && (summary == nil || !summary.Available) {
				t.Fatalf("Summary = %+v, want an available summary", summary)
			}
		})
	}
}

func TestSummaryTLSAndCredentialRotation(t *testing.T) {
	t.Parallel()

	const rotatedToken = "rotated-sdash-token"

	client, caFile, tokenFile := testClient(
		t,
		http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
			if request.Header.Get("Authorization") != "Bearer "+rotatedToken {
				writer.WriteHeader(http.StatusUnauthorized)
				_, _ = io.WriteString(writer, "private response text")

				return
			}

			_, _ = io.WriteString(writer, `{"items":[]}`)
		}),
	)

	_, err := client.Summary(t.Context())
	if !errors.Is(err, ErrUnavailable) {
		t.Fatalf("unauthorized summary: %v", err)
	}

	writeFile(t, tokenFile, []byte(rotatedToken+"\n"))

	_, err = client.Summary(t.Context())
	if err != nil {
		t.Fatalf("rotated token: %v", err)
	}

	// The httptest default certificate is valid for 127.0.0.1, not localhost.
	wrongHost := strings.Replace(client.endpoint, "127.0.0.1", "localhost", 1)

	untrusted, err := New(wrongHost, caFile, tokenFile)
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(untrusted.httpClient.CloseIdleConnections)

	_, err = untrusted.Summary(t.Context())
	if !errors.Is(err, ErrUnavailable) {
		t.Fatalf("unverified hostname: %v", err)
	}
}

func TestSummaryDoesNotFollowRedirects(t *testing.T) {
	t.Parallel()

	client, _, _ := testClient(
		t,
		http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
			if request.URL.Path != "/v1/summary" {
				t.Error("redirect was followed")
			}

			http.Redirect(writer, request, "/elsewhere", http.StatusFound)
		}),
	)

	_, err := client.Summary(t.Context())
	if !errors.Is(err, ErrUnavailable) {
		t.Fatalf("redirect: %v", err)
	}
}

func testClient(t *testing.T, handler http.Handler) (*Client, string, string) {
	t.Helper()

	server := httptest.NewTLSServer(handler)
	t.Cleanup(server.Close)

	dir := t.TempDir()
	caFile := filepath.Join(dir, "ca.crt")
	writeFile(
		t,
		caFile,
		pem.EncodeToMemory(
			&pem.Block{Type: "CERTIFICATE", Headers: nil, Bytes: server.Certificate().Raw},
		),
	)

	tokenFile := filepath.Join(dir, "token")
	writeFile(t, tokenFile, []byte(initialToken))

	client, err := New(server.URL+"/v1/summary", caFile, tokenFile)
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(client.httpClient.CloseIdleConnections)

	return client, caFile, tokenFile
}

func writeFile(t *testing.T, name string, data []byte) {
	t.Helper()

	err := os.WriteFile(name, data, 0o600)
	if err != nil {
		t.Fatal(err)
	}
}
