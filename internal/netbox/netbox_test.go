package netbox

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestDevicesFollowPagesAndSkipWhatCantBePolled(t *testing.T) {
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Token tok" {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		if r.URL.Query().Get("offset") == "" {
			fmt.Fprintf(w, `{"next":%q,"results":[
				{"name":"core1","primary_ip":{"address":"10.0.0.1/24"},"site":{"name":"HQ"}},
				{"name":"no-address","primary_ip":null,"site":{"name":"HQ"}},
				{"name":"bad-address","primary_ip":{"address":"nonsense"}}
			]}`, srv.URL+"/api/dcim/devices/?offset=200")
			return
		}
		fmt.Fprint(w, `{"next":null,"results":[{"name":null,"primary_ip":{"address":"2001:db8::1/64"}}]}`)
	}))
	defer srv.Close()
	c, err := New(srv.URL, "tok", srv.Client())
	if err != nil {
		t.Fatal(err)
	}
	got, err := c.Devices(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].Name != "core1" || got[0].Address != "10.0.0.1" || got[0].Site != "HQ" || got[1].Address != "2001:db8::1" {
		t.Fatalf("got %+v", got)
	}
}

func TestTokenIsntSentElsewhere(t *testing.T) {
	var stolen bool
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		stolen = r.Header.Get("Authorization") != ""
		fmt.Fprint(w, `{"next":null,"results":[]}`)
	}))
	defer other.Close()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprintf(w, `{"next":%q,"results":[]}`, other.URL+"/steal")
	}))
	defer srv.Close()
	c, err := New(srv.URL, "tok", srv.Client())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Devices(context.Background()); err == nil || !strings.Contains(err.Error(), "different server") {
		t.Fatalf("err %v", err)
	}
	if stolen {
		t.Fatal("the token went to another server")
	}
}

func TestAddressNeedsEncryption(t *testing.T) {
	for address, ok := range map[string]bool{
		"https://netbox.example.com": true,
		"http://netbox.example.com":  false,
		"http://127.0.0.1:8000":      true,
		"http://127.0.0.1.evil.com":  false,
		"nonsense":                   false,
	} {
		if _, err := New(address, "tok", nil); (err == nil) != ok {
			t.Errorf("%s: %v", address, err)
		}
	}
	if _, err := New("https://netbox.example.com", "", nil); err == nil {
		t.Error("no token accepted")
	}
}
