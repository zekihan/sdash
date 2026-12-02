package appwidgets

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/zekihan/sdash/config"
)

func TestCalendarMergesSonarrAndRadarr(t *testing.T) {
	tomorrow := time.Now().Add(24 * time.Hour).Format(time.RFC3339)

	sonarr := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprintf(
			w,
			`[{"series":{"title":"Example Show"},"title":"Pilot",`+
				`"airDateUtc":%q,"seasonNumber":2,"episodeNumber":3,"hasFile":false}]`,
			tomorrow,
		)
	}))
	defer sonarr.Close()

	radarr := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprintf(w,
			`[{"title":"Example Movie","digitalRelease":%q,"year":2026,"hasFile":true}]`, tomorrow)
	}))
	defer radarr.Close()

	integrations := new(config.IntegrationsConfig)
	integrations.Sonarr = integrationWith(sonarr.URL, "k")
	integrations.Radarr = integrationWith(radarr.URL, "k")

	response := New(integrations).Calendar(t.Context())
	if !response.Available || len(response.Items) != 2 {
		t.Fatalf("calendar = %+v, want 2 items", response)
	}

	for _, item := range response.Items {
		if item.Source == "sonarr" && item.Detail != "S02E03 · Pilot" {
			t.Errorf("sonarr detail = %q", item.Detail)
		}
	}
}

func TestCalendarStartsOnLocalCivilDay(t *testing.T) {
	newYork, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatal(err)
	}

	for _, test := range []struct {
		name       string
		location   *time.Location
		start, end string
	}{
		{
			"UTC+3", time.FixedZone("UTC+3", 3*60*60),
			"2026-01-02T00:00:00+03:00", "2026-01-09T00:00:00+03:00",
		},
		{"spring forward", newYork, "2026-03-07T00:00:00-05:00", "2026-03-14T00:00:00-04:00"},
		{"fall back", newYork, "2026-10-31T00:00:00-04:00", "2026-11-07T00:00:00-05:00"},
	} {
		t.Run(test.name, func(t *testing.T) {
			start, err := time.Parse(time.RFC3339, test.start)
			if err != nil {
				t.Fatal(err)
			}

			end, err := time.Parse(time.RFC3339, test.end)
			if err != nil {
				t.Fatal(err)
			}

			sonarr := calendarFixture(t, test.start, test.end, fmt.Sprintf(`[
				{"series":{"title":"First episode"},"airDateUtc":%q},
				{"series":{"title":"Outside window"},"airDateUtc":%q}
			]`, start.UTC().Format(time.RFC3339), end.UTC().Format(time.RFC3339)))

			previousDay := start.Add(-time.Minute).UTC().Format(time.RFC3339)
			lastRelease := end.Add(-time.Minute).UTC().Format(time.RFC3339)
			radarr := calendarFixture(t, test.start, test.end, fmt.Sprintf(`[
				{"title":"Previous day","digitalRelease":%q},
				{"title":"Last release","digitalRelease":%q},
				{"title":"Outside window","digitalRelease":%q}
			]`, previousDay, lastRelease, end.UTC().Format(time.RFC3339)))

			integrations := new(config.IntegrationsConfig)
			integrations.Sonarr = integrationWith(sonarr, "k")
			integrations.Radarr = integrationWith(radarr, "k")

			now := start.In(test.location).Add(time.Hour)

			response := New(integrations).calendar(t.Context(), now)
			if !response.Available || len(response.Items) != 2 {
				t.Fatalf("calendar = %+v, want one item per source", response)
			}

			episode, movie := response.Items[0], response.Items[1]
			if episode.Source != typeSonarr || episode.Title != "First episode" ||
				movie.Source != typeRadarr || movie.Title != "Last release" {
				t.Errorf(
					"calendar items = %+v, want first episode and last release",
					response.Items,
				)
			}
		})
	}
}

func calendarFixture(t *testing.T, start, end, body string) string {
	t.Helper()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		query := r.URL.Query()
		if query.Get("start") != start || query.Get("end") != end {
			t.Errorf("calendar query = %s, want %s to %s", r.URL.RawQuery, start, end)
		}

		_, _ = fmt.Fprint(w, body)
	}))
	t.Cleanup(server.Close)

	return server.URL
}

func TestCalendarCacheExpiresAtLocalMidnight(t *testing.T) {
	location := time.FixedZone("UTC+3", 3*60*60)
	midnight := time.Date(2026, time.January, 2, 0, 0, 0, 0, location)
	provider := New(new(config.IntegrationsConfig))

	previous := provider.calendar(t.Context(), midnight.Add(-2*time.Minute))
	if provider.calendar(t.Context(), midnight.Add(-time.Minute)) != previous {
		t.Fatal("calendar cache missed within the same local day")
	}

	if provider.calendar(t.Context(), midnight) == previous {
		t.Fatal("calendar reused the previous day's cache after local midnight")
	}
}

func TestMediaRailAndLookupAdd(t *testing.T) {
	jellyfin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/Users":
			_, _ = w.Write([]byte(`[{"id":"user-1"}]`))
		case "/Users/user-1/Items/Latest":
			_, _ = w.Write([]byte(
				`[{"id":"item-1","name":"Pilot","seriesName":"Example Show","parentIndexNumber":1,"indexNumber":1}]`,
			))
		case "/Items/item-1/Images/Primary":
			w.Header().Set("Content-Type", "image/jpeg")
			_, _ = w.Write([]byte("jpegbytes"))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer jellyfin.Close()

	immich := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(
			`[{"type":"on_this_day","data":{"year":3},"assets":[{"id":"asset-1","type":"IMAGE"}]}]`,
		))
	}))
	defer immich.Close()

	integrations := new(config.IntegrationsConfig)
	integrations.Jellyfin = integrationWith(jellyfin.URL, "k")
	integrations.Immich = integrationWith(immich.URL, "k")

	provider := New(integrations)
	rail := provider.MediaRail(t.Context())

	if len(rail.Jellyfin) != 1 || rail.Jellyfin[0].Title != "Example Show" {
		t.Fatalf("jellyfin rail = %+v", rail.Jellyfin)
	}

	if len(rail.Immich) != 1 || rail.Immich[0].Title != "3 years ago" {
		t.Fatalf("immich rail = %+v", rail.Immich)
	}

	content, contentType, err := provider.JellyfinImage(t.Context(), "item-1")
	if err != nil || contentType != "image/jpeg" || string(content) != "jpegbytes" {
		t.Fatalf("image proxy = %q %q err=%v", content, contentType, err)
	}

	_, _, traversalErr := provider.JellyfinImage(t.Context(), "../etc")
	if traversalErr == nil {
		t.Fatal("path traversal id accepted")
	}
}

func TestArrLookupAndAddMovie(t *testing.T) {
	added := false

	radarr := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/v3/movie/lookup":
			_, _ = w.Write(
				[]byte(`[{"title":"Example Movie","tmdbId":42,"year":2026,"overview":"o"}]`),
			)
		case r.URL.Path == "/api/v3/movie/lookup/tmdb":
			_, _ = w.Write([]byte(`{"title":"Example Movie","tmdbId":42,"year":2026}`))
		case r.URL.Path == "/api/v3/qualityprofile":
			_, _ = w.Write([]byte(`[{"id":7}]`))
		case r.URL.Path == "/api/v3/rootfolder":
			_, _ = w.Write([]byte(`[{"path":"/movies"}]`))
		case r.URL.Path == "/api/v3/movie" && r.Method == http.MethodPost:
			added = true

			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"id":1}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer radarr.Close()

	integrations := new(config.IntegrationsConfig)
	integrations.Radarr = integrationWith(radarr.URL, "k")
	provider := New(integrations)

	results, err := provider.Lookup(t.Context(), "radarr", "Example")
	if err != nil || len(results) != 1 || results[0].ExternalID != 42 {
		t.Fatalf("lookup = %+v err=%v", results, err)
	}

	err = provider.AddTitle(t.Context(), "radarr", 42)
	if err != nil || !added {
		t.Fatalf("add err=%v added=%v", err, added)
	}
}
