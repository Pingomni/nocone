package update

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// The service says it is ready with 204. Waiting for exactly 200 once made a good update look failed.
func TestWaitReadyTakesAnySuccessCode(t *testing.T) {
	for _, code := range []int{http.StatusOK, http.StatusNoContent} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/readyz" {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			w.WriteHeader(code)
		}))
		if err := waitReady(context.Background(), strings.TrimPrefix(server.URL, "http://")); err != nil {
			t.Errorf("an answer of %d: %v", code, err)
		}
		server.Close()
	}
}
