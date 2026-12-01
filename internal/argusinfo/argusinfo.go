// Package argusinfo reads the Argus summary for SDash's monitoring widget.
package argusinfo

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"sort"
	"strings"
	"time"
)

const (
	defaultTimeout   = 6 * time.Second
	maxResponseBytes = 4 << 20
	percentScale     = 100.0
)

var (
	ErrConfig = errors.New(
		"argus requires an HTTPS /v1/summary URL, a CA file and a token file",
	)
	ErrCA          = errors.New("could not load the Argus CA bundle")
	ErrToken       = errors.New("could not read a valid Argus bearer token")
	ErrUnavailable = errors.New("argus unavailable")
	ErrBadResponse = errors.New("invalid Argus summary")

	// Argus emits only its fixed reason identifiers in the summary.
	reasonCode  = regexp.MustCompile(`^[a-z][a-z0-9_]{0,63}$`)
	bearerToken = regexp.MustCompile(`^[A-Za-z0-9._~+/-]+=*$`)
)

// Endpoint is one monitored item's latest state.
type Endpoint struct {
	LastFailureAt *time.Time `json:"lastFailureAt"`
	Uptime        *float64   `json:"uptime"`
	LatencyMs     *float64   `json:"latencyMs"`
	Name          string     `json:"name"`
	Group         string     `json:"group"`
	Failures      []Failure  `json:"failures,omitempty"`
	Up            bool       `json:"up"`
}

type Failure struct {
	Since     time.Time `json:"since"`
	Dimension string    `json:"dimension"`
	Reason    string    `json:"reason"`
}

type Summary struct {
	Endpoints []Endpoint `json:"endpoints"`
	Total     int        `json:"total"`
	Up        int        `json:"up"`
	Down      int        `json:"down"`
	Available bool       `json:"available"`
}

type summaryResponse struct {
	Items     []summaryItem `json:"items"`
	Truncated bool          `json:"truncated"`
}

type summaryItem struct {
	Healthy         *bool      `json:"healthy"`
	Uptime          *float64   `json:"uptime"`
	LastLatencyMs   *float64   `json:"lastLatencyMs"`
	LastFailureAt   *time.Time `json:"lastFailureAt"`
	Collection      string     `json:"collection"`
	Item            string     `json:"item"`
	Failures        []Failure  `json:"failures"`
	ObservedSeconds float64    `json:"observedSeconds"`
}

// Client reads the authenticated summary from one Argus instance.
type Client struct {
	httpClient *http.Client
	endpoint   string
	tokenFile  string
}

func New(endpoint, caFile, tokenFile string) (*Client, error) {
	parsed, err := url.Parse(endpoint)
	if err != nil || parsed.Scheme != "https" || parsed.Hostname() == "" ||
		parsed.Path != "/v1/summary" || parsed.RawPath != "" ||
		parsed.User != nil || parsed.RawQuery != "" || parsed.ForceQuery || parsed.Fragment != "" ||
		caFile == "" || tokenFile == "" {
		return nil, ErrConfig
	}

	roots := x509.NewCertPool()

	pem, err := os.ReadFile(caFile)
	if err != nil || !roots.AppendCertsFromPEM(pem) {
		return nil, ErrCA
	}

	tlsConfig := new(tls.Config)
	tlsConfig.RootCAs = roots
	tlsConfig.MinVersion = tls.VersionTLS12

	transport := new(http.Transport)
	transport.TLSClientConfig = tlsConfig
	transport.ForceAttemptHTTP2 = true

	httpClient := new(http.Client)
	httpClient.Timeout = defaultTimeout
	httpClient.Transport = transport
	httpClient.CheckRedirect = func(_ *http.Request, _ []*http.Request) error {
		return http.ErrUseLastResponse
	}

	return &Client{httpClient: httpClient, endpoint: endpoint, tokenFile: tokenFile}, nil
}

func (client *Client) Summary(ctx context.Context) (*Summary, error) {
	content, err := client.fetch(ctx)
	if err != nil {
		return nil, err
	}

	var response summaryResponse

	err = json.Unmarshal(content, &response)
	if err != nil || response.Items == nil || response.Truncated {
		return nil, ErrBadResponse
	}

	summary := new(Summary)
	summary.Endpoints = make([]Endpoint, 0, len(response.Items))
	summary.Total = len(response.Items)
	summary.Available = true

	for index := range response.Items {
		item := &response.Items[index]
		if item.Collection == "" || item.Healthy == nil {
			return nil, ErrBadResponse
		}

		endpoint := toEndpoint(item)
		if endpoint.Up {
			summary.Up++
		} else {
			summary.Down++
		}

		summary.Endpoints = append(summary.Endpoints, endpoint)
	}

	sort.Slice(summary.Endpoints, func(first, second int) bool {
		firstEndpoint, secondEndpoint := summary.Endpoints[first], summary.Endpoints[second]
		if firstEndpoint.Up != secondEndpoint.Up {
			return !firstEndpoint.Up
		}

		if firstEndpoint.Group != secondEndpoint.Group {
			return firstEndpoint.Group < secondEndpoint.Group
		}

		return firstEndpoint.Name < secondEndpoint.Name
	})

	return summary, nil
}

func toEndpoint(item *summaryItem) Endpoint {
	endpoint := Endpoint{
		Name:          item.Item,
		Uptime:        nil,
		Group:         item.Collection,
		Up:            *item.Healthy,
		LatencyMs:     item.LastLatencyMs,
		LastFailureAt: item.LastFailureAt,
		Failures:      item.Failures,
	}
	if endpoint.Name == "" {
		endpoint.Name = item.Collection
	}

	if item.ObservedSeconds > 0 && item.Uptime != nil {
		endpoint.Uptime = new(*item.Uptime * percentScale)
	}

	for i := range endpoint.Failures {
		failure := &endpoint.Failures[i]
		if !reasonCode.MatchString(failure.Reason) {
			failure.Reason = "unknown"
		}
	}

	return endpoint
}

func (client *Client) fetch(ctx context.Context) ([]byte, error) {
	// Read the projected credential on each poll so a rotation takes effect
	// without restarting SDash.
	token, err := os.ReadFile(client.tokenFile)

	bearer := strings.TrimSpace(string(token))
	if err != nil || !bearerToken.MatchString(bearer) {
		return nil, ErrToken
	}

	request, err := http.NewRequestWithContext(ctx, http.MethodGet, client.endpoint, http.NoBody)
	if err != nil {
		return nil, ErrUnavailable
	}

	request.Header.Set("Accept", "application/json")
	request.Header.Set("Authorization", "Bearer "+bearer)

	response, err := client.httpClient.Do(request)
	if err != nil {
		return nil, ErrUnavailable
	}
	defer response.Body.Close()

	if response.StatusCode != http.StatusOK {
		return nil, ErrUnavailable
	}

	content, err := io.ReadAll(io.LimitReader(response.Body, maxResponseBytes+1))
	if err != nil || len(content) > maxResponseBytes {
		return nil, ErrBadResponse
	}

	return content, nil
}
