package tracing

import (
	"compress/gzip"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/go-chi/chi/v5"
	"go.opentelemetry.io/otel/attribute"
)

func TestSpansReachACollectorWithoutSensitiveDetail(t *testing.T) {
	var mu sync.Mutex
	var received strings.Builder
	collector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/traces" {
			t.Errorf("path %s", r.URL.Path)
		}
		var body io.Reader = r.Body
		if r.Header.Get("Content-Encoding") == "gzip" {
			zr, err := gzip.NewReader(r.Body)
			if err != nil {
				t.Error(err)
				return
			}
			body = zr
		}
		data, _ := io.ReadAll(body)
		mu.Lock()
		received.Write(data)
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	defer collector.Close()
	ctx := context.Background()
	shutdown, err := Setup(ctx, collector.URL)
	if err != nil {
		t.Fatal(err)
	}
	router := chi.NewRouter()
	router.Use(Middleware)
	router.Get("/devices/{id}", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusTeapot) })
	srv := httptest.NewServer(router)
	defer srv.Close()
	req, _ := http.NewRequest(http.MethodGet, srv.URL+"/devices/secret-device-id?token=secret-query", nil)
	req.Header.Set("Authorization", "Bearer secret-header")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	_, span := Start(ctx, "poll", attribute.String("device", "d1"))
	End(span, nil)
	if err := shutdown(ctx); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	got := received.String()
	if !strings.Contains(got, "/devices/{id}") || !strings.Contains(got, "poll") || !strings.Contains(got, "nocone") {
		t.Fatalf("spans missing from %q", got)
	}
	for _, secret := range []string{"secret-device-id", "secret-query", "secret-header"} {
		if strings.Contains(got, secret) {
			t.Errorf("%s reached the collector", secret)
		}
	}
}

func TestBadEndpointIsRefused(t *testing.T) {
	if _, err := Setup(context.Background(), "not a url"); err == nil {
		t.Fatal("accepted")
	}
}
