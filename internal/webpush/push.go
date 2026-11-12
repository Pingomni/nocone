package webpush

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Pingomni/nocone/internal/db"
	"github.com/Pingomni/nocone/internal/netguard"
	"github.com/Pingomni/nocone/internal/secret"
)

// Invalid is a problem with what a browser sent, in words fit for the person.
type Invalid string

func (e Invalid) Error() string { return string(e) }

// ErrNobody means no device would receive the notification.
var ErrNobody = errors.New("nobody who may see this has turned on app notifications")

// pushHosts are the push services of the browser makers. A subscription names the address to send
// to, and it comes from a browser, so only these are ever contacted.
var pushHosts = []string{"fcm.googleapis.com", "android.googleapis.com", ".push.services.mozilla.com", ".notify.windows.com", ".push.apple.com"}

const sealContext = "push-signing-key"

// maxDevices is how many browsers one person may turn notifications on in.
const maxDevices = 10

// Service keeps subscriptions and sends to them.
type Service struct {
	pool *pgxpool.Pool
	box  *secret.Box
	http *http.Client
	// allow reports whether an endpoint may be sent to. Tests replace it.
	allow func(endpoint string) bool
}

// New creates the service.
func New(pool *pgxpool.Pool, box *secret.Box) *Service {
	return &Service{pool: pool, box: box, http: netguard.HTTPClient(15*time.Second, false), allow: knownPushService}
}

func knownPushService(endpoint string) bool {
	u, err := url.Parse(endpoint)
	if err != nil || u.Scheme != "https" || u.User != nil || (u.Port() != "" && u.Port() != "443") {
		return false
	}
	host := strings.ToLower(u.Hostname())
	for _, known := range pushHosts {
		if host == known || (strings.HasPrefix(known, ".") && strings.HasSuffix(host, known)) {
			return true
		}
	}
	return false
}

// keys returns the signing key pair, making it the first time it is needed.
func (s *Service) keys(ctx context.Context) (private []byte, public string, err error) {
	var sealed []byte
	err = db.AsSystem(ctx, s.pool, func(tx pgx.Tx) error {
		err := tx.QueryRow(ctx, `SELECT private_key, public_key FROM push_keys`).Scan(&sealed, &public)
		if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		fresh, pub, err := newKey()
		if err != nil {
			return err
		}
		box, err := s.box.Seal(fresh, sealContext)
		if err != nil {
			return err
		}
		// Two servers starting together must end with one key, so the loser reads the winner's.
		if _, err := tx.Exec(ctx, `INSERT INTO push_keys (private_key, public_key) VALUES ($1, $2) ON CONFLICT (id) DO NOTHING`, box, pub); err != nil {
			return err
		}
		return tx.QueryRow(ctx, `SELECT private_key, public_key FROM push_keys`).Scan(&sealed, &public)
	})
	if err != nil {
		return nil, "", err
	}
	private, err = s.box.Open(sealed, sealContext)
	return private, public, err
}

// PublicKey is what a browser needs in order to subscribe.
func (s *Service) PublicKey(ctx context.Context) (string, error) {
	_, public, err := s.keys(ctx)
	return public, err
}

// Device is one browser or installed app a person receives notifications in.
type Device struct {
	ID         string     `json:"id"`
	Label      string     `json:"label"`
	Endpoint   string     `json:"-"`
	CreatedAt  time.Time  `json:"created_at"`
	LastSentAt *time.Time `json:"last_sent_at"`
	LastError  string     `json:"last_error"`
	// Service is whose push service carries it, for people to read.
	Service string `json:"service"`
}

func serviceName(endpoint string) string {
	u, _ := url.Parse(endpoint)
	host := ""
	if u != nil {
		host = strings.ToLower(u.Hostname())
	}
	switch {
	case strings.HasSuffix(host, "googleapis.com"):
		return "Google"
	case strings.HasSuffix(host, "mozilla.com"):
		return "Mozilla"
	case strings.HasSuffix(host, "windows.com"):
		return "Microsoft"
	case strings.HasSuffix(host, "apple.com"):
		return "Apple"
	}
	return "Other"
}

// Subscription is what a browser hands over when the person allows notifications.
type Subscription struct {
	Endpoint string `json:"endpoint"`
	Keys     struct {
		P256dh string `json:"p256dh"`
		Auth   string `json:"auth"`
	} `json:"keys"`
	Label string `json:"label"`
}

// Subscribe records a browser for a person. Subscribing the same browser again updates it.
func (s *Service) Subscribe(ctx context.Context, tenantID, userID, origin string, sub Subscription) error {
	if !s.allow(sub.Endpoint) {
		return Invalid("This browser's notification service isn't one of the known ones, so it can't be used.")
	}
	key, errKey := decode(sub.Keys.P256dh)
	auth, errAuth := decode(sub.Keys.Auth)
	if errKey != nil || errAuth != nil || len(key) != 65 || len(auth) != 16 {
		return Invalid("The browser sent a subscription that can't be read. Turn notifications off and on again.")
	}
	if _, err := encrypt([]byte("{}"), key, auth); err != nil {
		return Invalid("The browser sent a subscription that can't be used. Turn notifications off and on again.")
	}
	o, err := url.Parse(origin)
	if err != nil || (o.Scheme != "https" && o.Scheme != "http") || o.Host == "" {
		return Invalid("Open the app at its own address to turn notifications on.")
	}
	label := strings.TrimSpace(sub.Label)
	if len(label) > 120 {
		label = label[:120]
	}
	return db.InTenant(ctx, s.pool, tenantID, func(tx pgx.Tx) error {
		var count int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM push_subscriptions WHERE user_id = $1 AND endpoint <> $2`, userID, sub.Endpoint).Scan(&count); err != nil {
			return err
		}
		if count >= maxDevices {
			return Invalid(fmt.Sprintf("Notifications are already on in %d browsers. Remove one first.", maxDevices))
		}
		// A browser someone else used before now belongs to whoever is signed in on it.
		if _, err := tx.Exec(ctx, `DELETE FROM push_subscriptions WHERE endpoint = $1 AND user_id <> $2`, sub.Endpoint, userID); err != nil {
			return err
		}
		tag, err := tx.Exec(ctx, `
			INSERT INTO push_subscriptions (tenant_id, user_id, endpoint, p256dh, auth, origin, label)
			VALUES ($1, $2, $3, $4, $5, $6, $7)
			ON CONFLICT (endpoint) DO UPDATE SET p256dh = EXCLUDED.p256dh, auth = EXCLUDED.auth, origin = EXCLUDED.origin, label = EXCLUDED.label, last_error = ''
			WHERE push_subscriptions.user_id = EXCLUDED.user_id`,
			tenantID, userID, sub.Endpoint, b64.EncodeToString(key), b64.EncodeToString(auth), o.Scheme+"://"+o.Host, label)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			// The address belongs to a row this tenant can't see: another organization's.
			return Invalid("This browser is registered to another organization. Turn its notifications off there first.")
		}
		return nil
	})
}

// Devices lists the browsers a person receives notifications in.
func (s *Service) Devices(ctx context.Context, tenantID, userID string) ([]Device, error) {
	out := []Device{}
	err := db.InTenant(ctx, s.pool, tenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT id::text, label, endpoint, created_at, last_sent_at, last_error FROM push_subscriptions WHERE user_id = $1 ORDER BY created_at`, userID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var d Device
			if err := rows.Scan(&d.ID, &d.Label, &d.Endpoint, &d.CreatedAt, &d.LastSentAt, &d.LastError); err != nil {
				return err
			}
			d.Service = serviceName(d.Endpoint)
			out = append(out, d)
		}
		return rows.Err()
	})
	return out, err
}

// Remove forgets one of a person's browsers, by its ID or by the address the browser itself knows.
func (s *Service) Remove(ctx context.Context, tenantID, userID, id, endpoint string) error {
	return db.InTenant(ctx, s.pool, tenantID, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `DELETE FROM push_subscriptions WHERE user_id = $1 AND (id::text = $2 OR endpoint = $3)`, userID, id, endpoint)
		return err
	})
}

// Notification is what appears on the device.
type Notification struct {
	Title string `json:"title"`
	Body  string `json:"body"`
	// Path is where selecting it leads, within the app.
	Path string `json:"path"`
	// Tag makes a later notification about the same thing replace the earlier one.
	Tag string `json:"tag"`
	// Urgent ones are delivered at once even to a phone that is saving power.
	Urgent bool `json:"-"`
}

type target struct {
	id, endpoint, p256dh, auth, origin string
}

// SendToTenant notifies everyone in the tenant who turned notifications on and may see the
// device the notification is about. An empty deviceID is about no one device, which people
// limited to some devices don't receive.
func (s *Service) SendToTenant(ctx context.Context, tenantID, deviceID string, n Notification) error {
	return s.send(ctx, tenantID, n, `
		SELECT s.id::text, s.endpoint, s.p256dh, s.auth, s.origin
		FROM push_subscriptions s JOIN users u ON u.id = s.user_id
		WHERE u.disabled_at IS NULL AND (NOT u.scoped OR ($1 <> '' AND (
			EXISTS (SELECT 1 FROM user_device_access a WHERE a.user_id = u.id AND a.device_id::text = $1)
			OR EXISTS (SELECT 1 FROM user_group_access a JOIN device_group_members m ON m.group_id = a.group_id WHERE a.user_id = u.id AND m.device_id::text = $1))))`, deviceID)
}

// SendToUser notifies one person's own browsers, which is how they try it out.
func (s *Service) SendToUser(ctx context.Context, tenantID, userID string, n Notification) error {
	return s.send(ctx, tenantID, n, `SELECT id::text, endpoint, p256dh, auth, origin FROM push_subscriptions WHERE user_id = $1::uuid`, userID)
}

func (s *Service) send(ctx context.Context, tenantID string, n Notification, query string, arg string) error {
	var targets []target
	err := db.InTenant(ctx, s.pool, tenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, query, arg)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var t target
			if err := rows.Scan(&t.id, &t.endpoint, &t.p256dh, &t.auth, &t.origin); err != nil {
				return err
			}
			targets = append(targets, t)
		}
		return rows.Err()
	})
	if err != nil {
		return err
	}
	if len(targets) == 0 {
		return ErrNobody
	}
	private, public, err := s.keys(ctx)
	if err != nil {
		return err
	}
	n.Title, n.Body = clip(n.Title, 120), clip(n.Body, 600)
	payload, err := json.Marshal(n)
	if err != nil {
		return err
	}
	var gone []string
	failed := map[string]string{}
	delivered := []string{}
	for _, t := range targets {
		switch err := s.deliver(ctx, t, payload, private, public, n.Urgent); {
		case err == nil:
			delivered = append(delivered, t.id)
		case errors.Is(err, errGone):
			gone = append(gone, t.id)
		default:
			failed[t.id] = err.Error()
		}
	}
	saveErr := db.InTenant(ctx, s.pool, tenantID, func(tx pgx.Tx) error {
		// A browser that unsubscribed, or was uninstalled, never comes back under that address.
		if _, err := tx.Exec(ctx, `DELETE FROM push_subscriptions WHERE id::text = ANY($1)`, gone); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE push_subscriptions SET last_sent_at = now(), last_error = '' WHERE id::text = ANY($1)`, delivered); err != nil {
			return err
		}
		for id, text := range failed {
			if _, err := tx.Exec(ctx, `UPDATE push_subscriptions SET last_error = $2 WHERE id::text = $1`, id, clip(text, 200)); err != nil {
				return err
			}
		}
		return nil
	})
	if saveErr != nil {
		return saveErr
	}
	switch {
	case len(delivered) > 0:
		return nil
	case len(failed) > 0:
		for _, text := range failed {
			return errors.New(text)
		}
	}
	return ErrNobody
}

var errGone = errors.New("the browser no longer accepts notifications")

func (s *Service) deliver(ctx context.Context, t target, payload, private []byte, public string, urgent bool) error {
	// The address was checked when it was stored, and is checked again in case the list changed.
	if !s.allow(t.endpoint) {
		return errGone
	}
	key, errKey := decode(t.p256dh)
	auth, errAuth := decode(t.auth)
	if errKey != nil || errAuth != nil {
		return errGone
	}
	body, err := encrypt(payload, key, auth)
	if err != nil {
		return errGone
	}
	header, err := authorization(private, public, t.endpoint, t.origin, time.Now())
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, t.endpoint, bytes.NewReader(body))
	if err != nil {
		return errors.New("the notification service's address isn't valid")
	}
	req.Header.Set("Authorization", header)
	req.Header.Set("Content-Encoding", "aes128gcm")
	req.Header.Set("Content-Type", "application/octet-stream")
	// Kept for a day if the device is off, then dropped: an old alert is no longer news.
	req.Header.Set("TTL", "86400")
	if urgent {
		req.Header.Set("Urgency", "high")
	} else {
		req.Header.Set("Urgency", "normal")
	}
	res, err := s.http.Do(req)
	if err != nil {
		// The address holds the subscription's secret path, so it stays out of the message.
		return errors.New("the notification service couldn't be reached")
	}
	defer res.Body.Close()
	switch {
	case res.StatusCode >= 200 && res.StatusCode < 300:
		return nil
	case res.StatusCode == http.StatusNotFound || res.StatusCode == http.StatusGone:
		return errGone
	case res.StatusCode == http.StatusTooManyRequests:
		return errors.New("the notification service asked to slow down")
	}
	return fmt.Errorf("the notification service refused the notification (%d)", res.StatusCode)
}

func clip(s string, max int) string {
	runes := []rune(s)
	if len(runes) <= max {
		return s
	}
	return string(runes[:max-1]) + "…"
}
