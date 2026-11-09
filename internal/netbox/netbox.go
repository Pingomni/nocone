// Package netbox adds devices from a NetBox inventory. It only reads NetBox, and only adds to
// NOCOne: removing or changing a device stays a person's decision.
package netbox

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
)

const (
	maxPages   = 500
	maxDevices = 50000
)

// Device is what's needed from a NetBox device.
type Device struct {
	Name, Address, Site string
}

// Client reads NetBox.
type Client struct {
	base  *url.URL
	token string
	http  *http.Client
}

// New checks the address. A token passes over this link, so it has to be https unless local.
func New(address, token string, client *http.Client) (*Client, error) {
	base, err := url.Parse(strings.TrimRight(address, "/"))
	if err != nil || base.Host == "" {
		return nil, errors.New("enter NetBox's full address")
	}
	if ip := net.ParseIP(base.Hostname()); base.Scheme != "https" && (ip == nil || !ip.IsLoopback()) {
		return nil, errors.New("NetBox's address must use https, because the API token passes over this link")
	}
	if token == "" {
		return nil, errors.New("an API token is required")
	}
	if client == nil {
		client = http.DefaultClient
	}
	// The token goes with every request, so a redirect may not take it to another server or scheme.
	guarded := *client
	guarded.CheckRedirect = sameOrigin(base)
	return &Client{base: base, token: token, http: &guarded}, nil
}

// Devices lists active devices that have a primary address. Others can't be polled, so they're skipped.
func (c *Client) Devices(ctx context.Context) ([]Device, error) {
	var out []Device
	next := c.base.String() + "/api/dcim/devices/?status=active&has_primary_ip=true&limit=200"
	for page := 0; next != ""; page++ {
		if page >= maxPages || len(out) >= maxDevices {
			return nil, errors.New("NetBox returned more devices than can be imported at once")
		}
		var body struct {
			Next    *string `json:"next"`
			Results []struct {
				Name    *string `json:"name"`
				Primary *struct {
					Address string `json:"address"`
				} `json:"primary_ip"`
				Site *struct {
					Name string `json:"name"`
				} `json:"site"`
			} `json:"results"`
		}
		if err := c.get(ctx, next, &body); err != nil {
			return nil, err
		}
		for _, r := range body.Results {
			if r.Primary == nil {
				continue
			}
			host, _, err := net.ParseCIDR(r.Primary.Address)
			if err != nil {
				continue
			}
			d := Device{Address: host.String()}
			if r.Name != nil {
				d.Name = *r.Name
			}
			if r.Site != nil {
				d.Site = r.Site.Name
			}
			out = append(out, d)
		}
		next = ""
		if body.Next != nil {
			// The token goes with each request, so a page link must not lead anywhere else.
			link, err := url.Parse(*body.Next)
			if err != nil || link.Host != c.base.Host || link.Scheme != c.base.Scheme {
				return nil, errors.New("NetBox gave a next page on a different server")
			}
			next = link.String()
		}
	}
	return out, nil
}

func (c *Client) get(ctx context.Context, target string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return errors.New("invalid NetBox address")
	}
	req.Header.Set("Authorization", "Token "+c.token)
	req.Header.Set("Accept", "application/json")
	res, err := c.http.Do(req)
	if err != nil {
		var urlErr *url.Error
		if errors.As(err, &urlErr) {
			err = urlErr.Err
		}
		return fmt.Errorf("reach NetBox: %w", err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("NetBox answered with status %d", res.StatusCode)
	}
	return json.NewDecoder(io.LimitReader(res.Body, 64<<20)).Decode(out)
}

// sameOrigin refuses a redirect that leaves base's scheme and host.
func sameOrigin(base *url.URL) func(*http.Request, []*http.Request) error {
	return func(next *http.Request, via []*http.Request) error {
		if len(via) >= 5 {
			return errors.New("NetBox redirected too many times")
		}
		if next.URL.Scheme != base.Scheme || next.URL.Host != base.Host {
			return errors.New("NetBox redirected to a different server")
		}
		return nil
	}
}
