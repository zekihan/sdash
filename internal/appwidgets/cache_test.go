package appwidgets

import (
	"context"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zekihan/sdash/config"
	"github.com/zekihan/sdash/config/dashboard"
)

type widgetTransport func(*http.Request) string

func (fetch widgetTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	response := new(http.Response)
	response.StatusCode = http.StatusOK
	response.Body = io.NopCloser(strings.NewReader(fetch(req)))

	return response, nil
}

func cacheProvider(fetch widgetTransport) *Provider {
	integration := integrationWith("https://fixture.invalid", "test")
	integrations := new(config.IntegrationsConfig)
	integrations.HomeAssistant = integration
	integrations.Sonarr = integration
	integrations.Immich = integration
	provider := New(integrations)
	provider.httpClient.Transport = fetch

	return provider
}

func controlService(entity string) *dashboard.Service {
	service := serviceWithWidget("room", "homeassistant")
	service.Widget.Options = map[string]any{"entities": []any{entity}}

	return service
}

func TestWidgetCachesKeepNewerRefresh(t *testing.T) {
	services := []*dashboard.Service{controlService("light.room")}
	start := time.Date(2026, time.March, 2, 12, 0, 0, 0, time.UTC)
	cases := []struct {
		read func(context.Context, *Provider, int) string
		name string
		body string
	}{
		{
			name: "widgets",
			body: `[{"entity_id":"light.room","state":"VALUE"}]`,
			read: func(ctx context.Context, provider *Provider, _ int) string {
				return provider.ForServices(ctx, services)["room"].Controls[0].State
			},
		},
		{
			name: "calendar",
			body: `[{"airDateUtc":"2026-03-02T16:00:00Z","series":{"title":"VALUE"}}]`,
			read: func(ctx context.Context, provider *Provider, index int) string {
				now := start.Add(time.Duration(index) * time.Second)

				return provider.calendar(ctx, now).Items[0].Title
			},
		},
		{
			name: "media",
			body: `[{"assets":[{"id":"VALUE","type":"IMAGE","localDateTime":"2020-03-02T10:00:00Z"}]}]`,
			read: func(ctx context.Context, provider *Provider, _ int) string {
				return provider.MediaRail(ctx).Immich[0].ID
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32

			started := make(chan struct{})
			release := make(chan struct{})
			provider := cacheProvider(func(_ *http.Request) string {
				call := calls.Add(1)
				if call == 1 {
					close(started)
					<-release
				}

				return strings.Replace(tc.body, "VALUE", strconv.Itoa(int(call)), 1)
			})

			done := make(chan struct{})
			go func() {
				defer close(done)

				tc.read(t.Context(), provider, 1)
			}()

			<-started

			newer := tc.read(t.Context(), provider, 2)

			close(release)
			<-done

			cached := tc.read(t.Context(), provider, 3)
			if newer != "2" || cached != newer || calls.Load() != 2 {
				t.Fatalf("newer = %q, cached = %q, fetches = %d", newer, cached, calls.Load())
			}
		})
	}
}

func TestServiceWidgetsFollowDashboardReload(t *testing.T) {
	provider := cacheProvider(func(_ *http.Request) string {
		return `[{"entity_id":"light.first","state":"off"},{"entity_id":"light.second","state":"on"}]`
	})

	for _, entity := range []string{"light.first", "light.second"} {
		services := []*dashboard.Service{controlService(entity)}

		widgets := provider.ForServices(t.Context(), services)
		if got := widgets["room"].Controls[0].ID; got != entity {
			t.Errorf("configured %s, got %s", entity, got)
		}
	}

	if widgets := provider.ForServices(t.Context(), nil); len(widgets) != 0 {
		t.Errorf("received %d removed widgets", len(widgets))
	}
}

func TestToggleInvalidatesConcurrentWidgetReads(t *testing.T) {
	for _, finish := range []string{"during toggle", "after toggle"} {
		t.Run(finish, func(t *testing.T) {
			started := make(chan struct{})
			release := make(chan struct{})

			var on atomic.Bool

			provider := cacheProvider(func(req *http.Request) string {
				if req.Method == http.MethodPost {
					if finish == "during toggle" {
						close(started)
						<-release
					}

					on.Store(true)

					return "[]"
				}

				if on.Load() {
					return `[{"entity_id":"light.room","state":"on"}]`
				}

				if finish == "after toggle" {
					close(started)
					<-release
				}

				return `[{"entity_id":"light.room","state":"off"}]`
			})
			services := []*dashboard.Service{controlService("light.room")}
			read := func() bool {
				return provider.ForServices(t.Context(), services)["room"].Controls[0].On
			}
			toggle := func() error {
				return provider.ToggleHomeAssistant(t.Context(), "light.room")
			}

			var err error

			if finish == "during toggle" {
				result := make(chan error, 1)
				go func() { result <- toggle() }()

				<-started
				read()
				close(release)

				err = <-result
			} else {
				result := make(chan bool, 1)
				go func() { result <- read() }()

				<-started

				err = toggle()

				close(release)
				<-result
			}

			if err != nil {
				t.Fatal(err)
			}

			if !read() {
				t.Fatal("refresh after toggle returned the pre-toggle state")
			}
		})
	}
}
