package netbox

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// The token goes only where the configured address points: not to a page link or redirect that
// changes the scheme or host.
func TestTokenStaysWithTheConfiguredOrigin(t *testing.T) {
	var elsewhere bool
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		elsewhere = elsewhere || r.Header.Get("Authorization") != ""
		fmt.Fprint(w, `{"next":null,"results":[]}`)
	}))
	defer other.Close()
	for name, answer := range map[string]func(w http.ResponseWriter, r *http.Request, self string){
		"next link to another scheme": func(w http.ResponseWriter, r *http.Request, self string) {
			fmt.Fprintf(w, `{"next":%q,"results":[]}`, strings.Replace(self, "http://", "https://", 1)+"/api/dcim/devices/?offset=1")
		},
		"redirect to another host": func(w http.ResponseWriter, r *http.Request, self string) {
			http.Redirect(w, r, other.URL+"/api/dcim/devices/", http.StatusFound)
		},
	} {
		var srv *httptest.Server
		srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { answer(w, r, srv.URL) }))
		c, err := New(srv.URL, "tok", srv.Client())
		if err != nil {
			t.Fatal(err)
		}
		if _, err := c.Devices(context.Background()); err == nil {
			t.Errorf("%s: followed", name)
		}
		srv.Close()
	}
	if elsewhere {
		t.Error("the token reached another server")
	}
}
