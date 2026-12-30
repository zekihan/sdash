package weather

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zekihan/sdash/config"
)

const completeForecast = `{"current":{
	"temperature_2m":0,
	"apparent_temperature":0,
	"relative_humidity_2m":0,
	"wind_speed_10m":0,
	"weather_code":0,
	"is_day":0
}}`

type forecastTransport struct {
	body string
}

func (fixture *forecastTransport) RoundTrip(_ *http.Request) (*http.Response, error) {
	response := new(http.Response)
	response.StatusCode = http.StatusOK
	response.Body = io.NopCloser(strings.NewReader(fixture.body))

	return response, nil
}

func TestCurrentRejectsIncompleteConditions(t *testing.T) {
	cases := map[string]string{
		"missing current":     `{"daily":{"time":["2026-11-19"]}}`,
		"null current":        `{"current":null}`,
		"missing temperature": strings.Replace(completeForecast, `"temperature_2m":0,`, "", 1),
		"null temperature": strings.Replace(
			completeForecast,
			`"temperature_2m":0`,
			`"temperature_2m":null`,
			1,
		),
	}

	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			fixture := &forecastTransport{body: body}
			cfg := new(config.WeatherConfig)
			client := New(*cfg)
			client.httpClient.Transport = fixture

			report, err := client.Current(t.Context())
			if report != nil || !errors.Is(err, ErrBadResponse) {
				t.Fatalf("Current = %+v, %v, want no report and ErrBadResponse", report, err)
			}
		})
	}
}

func TestCurrentKeepsLastGoodConditions(t *testing.T) {
	fixture := &forecastTransport{body: completeForecast}
	cfg := new(config.WeatherConfig)
	client := New(*cfg)
	client.httpClient.Transport = fixture

	good, err := client.Current(t.Context())
	if err != nil {
		t.Fatalf("Current rejected valid zero readings: %v", err)
	}

	client.at = time.Time{}
	fixture.body = `{"current":null}`

	report, err := client.Current(t.Context())
	if err != nil || report != good {
		t.Fatalf("Current = %+v, %v, want cached report %+v", report, err, good)
	}
}

func TestDescribe(t *testing.T) {
	cases := map[int]string{
		0:  "Clear",
		3:  "Overcast",
		61: "Rain",
		71: "Snow",
		95: "Thunderstorm",
		42: "Unknown",
	}

	for code, want := range cases {
		if got := Describe(code); got != want {
			t.Errorf("Describe(%d) = %q, want %q", code, got, want)
		}
	}
}

type weatherTransport func(*http.Request) (*http.Response, error)

func (fetch weatherTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return fetch(req)
}

func TestCurrentKeepsNewerRefresh(t *testing.T) {
	cfg := new(config.WeatherConfig)
	client := New(*cfg)
	started := make(chan struct{})
	release := make(chan struct{})

	var calls atomic.Int32

	client.httpClient.Transport = weatherTransport(func(req *http.Request) (*http.Response, error) {
		forecast := &forecastTransport{body: completeForecast}

		if calls.Add(1) == 1 {
			close(started)
			<-release
		} else {
			forecast.body = strings.Replace(
				completeForecast,
				`"temperature_2m":0`,
				`"temperature_2m":1`,
				1,
			)
		}

		return forecast.RoundTrip(req)
	})

	done := make(chan error, 1)

	go func() {
		_, err := client.Current(t.Context())
		done <- err
	}()

	<-started

	newer, err := client.Current(t.Context())

	close(release)

	firstErr := <-done
	if firstErr != nil {
		t.Fatal(firstErr)
	}

	if err != nil || newer.Temp != 1 {
		t.Fatalf("second report = %+v, err = %v", newer, err)
	}

	cached, err := client.Current(t.Context())
	if err != nil || cached != newer || calls.Load() != 2 {
		t.Fatalf("cached = %+v, fetches = %d, err = %v", cached, calls.Load(), err)
	}
}

func TestCanceledWeatherRefreshDoesNotPopulateCache(t *testing.T) {
	cfg := new(config.WeatherConfig)
	client := New(*cfg)

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	forecast := &forecastTransport{body: completeForecast}
	client.httpClient.Transport = weatherTransport(func(req *http.Request) (*http.Response, error) {
		response, err := forecast.RoundTrip(req)

		cancel()

		return response, err
	})

	_, _ = client.Current(ctx)

	client.httpClient.Transport = forecast
	forecast.body = strings.Replace(completeForecast, `"temperature_2m":0`, `"temperature_2m":1`, 1)

	report, err := client.Current(t.Context())
	if err != nil || report.Temp != 1 {
		t.Fatalf("next report after cancellation = %+v, err = %v", report, err)
	}
}
