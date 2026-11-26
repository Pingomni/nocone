// Package ingest receives syslog messages and SNMP traps from devices.
package ingest

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/netip"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Pingomni/nocone/internal/db"
	"github.com/Pingomni/nocone/internal/logstore"
)

const (
	maxMessage = 64 * 1024
	queueSize  = 20000
	batchSize  = 500
)

// Message is one parsed syslog line.
type Message struct {
	Facility, Severity int
	App, Text          string
	At                 time.Time
}

var months = map[string]time.Month{"Jan": 1, "Feb": 2, "Mar": 3, "Apr": 4, "May": 5, "Jun": 6, "Jul": 7, "Aug": 8, "Sep": 9, "Oct": 10, "Nov": 11, "Dec": 12}

// Parse understands RFC 5424 and RFC 3164. Devices send many near-misses of both, so anything
// unparseable is kept as plain text rather than dropped.
func Parse(line []byte, now time.Time) Message {
	text := strings.ToValidUTF8(strings.TrimRight(string(line), "\r\n\x00"), "�")
	m := Message{Facility: 1, Severity: 5, Text: text, At: now}
	if !strings.HasPrefix(text, "<") {
		return m
	}
	end := strings.IndexByte(text, '>')
	if end < 2 || end > 4 {
		return m
	}
	pri, err := strconv.Atoi(text[1:end])
	if err != nil || pri < 0 || pri > 191 {
		return m
	}
	m.Facility, m.Severity = pri/8, pri%8
	rest := text[end+1:]
	m.Text = rest
	if strings.HasPrefix(rest, "1 ") {
		parse5424(rest[2:], &m, now)
		return m
	}
	parse3164(rest, &m, now)
	return m
}

func parse5424(rest string, m *Message, now time.Time) {
	// TIMESTAMP HOSTNAME APP-NAME PROCID MSGID STRUCTURED-DATA MSG
	fields := strings.SplitN(rest, " ", 6)
	if len(fields) < 6 {
		return
	}
	if at, err := time.Parse(time.RFC3339Nano, fields[0]); err == nil && plausible(at, now) {
		m.At = at
	}
	if fields[2] != "-" {
		m.App = fields[2]
	}
	body := fields[5]
	if strings.HasPrefix(body, "-") {
		body = strings.TrimPrefix(strings.TrimPrefix(body, "-"), " ")
	} else if strings.HasPrefix(body, "[") {
		data := body
		body = skipStructuredData(body)
		// Some devices, Junos with structured-data among them, put everything in the message ID
		// and the structured data and send no text at all. That is then the message.
		if strings.TrimSpace(body) == "" {
			body = strings.TrimSpace(data)
			if fields[4] != "-" {
				body = fields[4] + " " + body
			}
		}
	}
	m.Text = strings.TrimPrefix(body, "\xEF\xBB\xBF")
}

func skipStructuredData(s string) string {
	depth, escaped, quoted := 0, false, false
	for i := 0; i < len(s); i++ {
		switch {
		case escaped:
			escaped = false
		case s[i] == '\\':
			escaped = true
		case s[i] == '"':
			quoted = !quoted
		case quoted:
			// Brackets inside a quoted value aren't structure.
		case s[i] == '[':
			depth++
		case s[i] == ']':
			depth--
			if depth == 0 && (i+1 == len(s) || s[i+1] == ' ') {
				return strings.TrimPrefix(s[i+1:], " ")
			}
		}
	}
	return s
}

func parse3164(rest string, m *Message, now time.Time) {
	// "Oct 11 22:14:15 host app[123]: text"
	if len(rest) >= 16 && rest[3] == ' ' && rest[6] == ' ' && rest[15] == ' ' {
		if month, ok := months[rest[:3]]; ok {
			day, _ := strconv.Atoi(strings.TrimSpace(rest[4:6]))
			hour, _ := strconv.Atoi(rest[7:9])
			minute, _ := strconv.Atoi(rest[10:12])
			second, _ := strconv.Atoi(rest[13:15])
			// This format has no year, and a December message read in January belongs to last year.
			at := time.Date(now.Year(), month, day, hour, minute, second, 0, now.Location())
			if at.After(now.Add(24 * time.Hour)) {
				at = at.AddDate(-1, 0, 0)
			}
			if plausible(at, now) {
				m.At = at
			}
			rest = rest[16:]
			if _, after, ok := strings.Cut(rest, " "); ok {
				rest = after // the hostname
			}
		}
	}
	m.Text = rest
	if tag, body, ok := strings.Cut(rest, ": "); ok && !strings.ContainsAny(tag, " \t") && len(tag) <= 48 {
		if i := strings.IndexByte(tag, '['); i > 0 {
			tag = tag[:i]
		}
		m.App, m.Text = tag, body
	}
}

// plausible rejects device clocks that are wrong: far in the past, which would file messages in
// the wrong partition or nowhere at all, or ahead of this server at all, beyond what clocks drift.
// A message can't have been written after it arrived, and one filed in the future is missing from
// "the last hour" and stays on top of every newer message. The time they arrived is used instead.
func plausible(at, now time.Time) bool {
	return at.After(now.AddDate(0, 0, -7)) && at.Before(now.Add(2*time.Minute))
}

// Resolver maps a source address to the device it belongs to.
type Resolver struct {
	pool *pgxpool.Pool
	mu   sync.RWMutex
	byIP map[string]deviceRef
	at   time.Time
}

type deviceRef struct{ tenantID, deviceID string }

// NewResolver creates a Resolver.
func NewResolver(pool *pgxpool.Pool) *Resolver { return &Resolver{pool: pool} }

// Lookup finds the device at an address.
func (r *Resolver) Lookup(ctx context.Context, ip string) (tenantID, deviceID string, ok bool) {
	ref, ok := r.lookup(ctx, ip)
	return ref.tenantID, ref.deviceID, ok
}

// lookup refreshes its table at most every 30 seconds, because messages arrive far faster than devices change.
func (r *Resolver) lookup(ctx context.Context, ip string) (deviceRef, bool) {
	r.mu.RLock()
	fresh := time.Since(r.at) < 30*time.Second
	ref, ok := r.byIP[ip]
	r.mu.RUnlock()
	if fresh {
		return ref, ok
	}
	table, err := r.load(ctx)
	if err != nil {
		slog.Warn("refresh device addresses", "error", err)
		return ref, ok
	}
	r.mu.Lock()
	r.byIP, r.at = table, time.Now()
	r.mu.Unlock()
	ref, ok = table[ip]
	return ref, ok
}

// load builds the address table. Suspended tenants' devices are read too, so that suspending a
// tenant doesn't hand its addresses to whoever registered them next.
//
// A public address belongs to the tenant that registered it first: another tenant adding the same
// address later can neither silence nor take over its messages. Private addresses legitimately
// overlap between tenants, so one used by several tenants is ignored, as guessing could show a
// message to the wrong customer.
func (r *Resolver) load(ctx context.Context) (map[string]deviceRef, error) {
	table := map[string]deviceRef{}
	err := db.AsSystem(ctx, r.pool, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `
			SELECT d.host, d.tenant_id::text, d.id::text, t.suspended_at IS NOT NULL
			FROM devices d JOIN tenants t ON t.id = d.tenant_id
			ORDER BY d.created_at, d.id`)
		if err != nil {
			return err
		}
		defer rows.Close()
		ambiguous, suspended := map[string]bool{}, map[string]bool{}
		for rows.Next() {
			var host string
			var d deviceRef
			var off bool
			if err := rows.Scan(&host, &d.tenantID, &d.deviceID, &off); err != nil {
				return err
			}
			host = canonicalHost(host)
			existing, seen := table[host]
			if !seen {
				table[host], suspended[host] = d, off
				continue
			}
			if existing.tenantID == d.tenantID {
				continue
			}
			if addr, err := netip.ParseAddr(host); err == nil && sharedBetweenNetworks(addr) {
				ambiguous[host] = true
			} else {
				slog.Warn("an address is registered by more than one tenant; messages go to the first", "address", host)
			}
		}
		for host := range ambiguous {
			delete(table, host)
			slog.Warn("ignoring syslog and traps from an address used by several tenants", "address", host)
		}
		for host, off := range suspended {
			if off {
				delete(table, host)
			}
		}
		return rows.Err()
	})
	return table, err
}

// sharedSpace is RFC 6598 address space, which carriers reuse just as networks reuse RFC 1918.
var sharedSpace = netip.MustParsePrefix("100.64.0.0/10")

// sharedBetweenNetworks says whether an address can belong to different, unrelated networks, so
// that seeing it from two tenants is no evidence of which one sent a message.
func sharedBetweenNetworks(addr netip.Addr) bool {
	return addr.IsPrivate() || sharedSpace.Contains(addr) || addr.IsLoopback() || addr.IsLinkLocalUnicast()
}

// canonicalHost writes an IP address the way a packet's source is written, so that 2001:DB8::1
// and 2001:db8::1 are the same device.
func canonicalHost(host string) string {
	if addr, err := netip.ParseAddr(host); err == nil {
		return addr.Unmap().String()
	}
	return host
}

type queued struct {
	ref    deviceRef
	source string
	msg    Message
}

// Syslog receives messages and stores them in batches. Messages from unknown addresses are
// dropped: storing them would let anyone who can reach the port fill the disk.
type Syslog struct {
	pool     *pgxpool.Pool
	resolver *Resolver
	queue    chan queued
	Received atomic.Int64
	Dropped  atomic.Int64
	Unknown  atomic.Int64
	Filtered atomic.Int64

	keepMu  sync.RWMutex
	keep    map[string]int
	filters filters

	ignoredMu sync.Mutex
	ignored   map[string]*IgnoredSource

	// With a log store, every message goes there, and the database keeps only what detection
	// and alert rules read. Only the writer touches backlog.
	logs       *logstore.Client
	interest   *regexp.Regexp
	backlog    []logstore.Entry
	storeDown  bool
	rulesMu    sync.Mutex
	rules      map[string][]string
	rulesAt    time.Time
	rulesKnown bool
}

// maxBacklog is how many messages wait in memory while the log store can't be reached. Past it,
// the oldest are lost and counted as dropped.
const maxBacklog = 200_000

// UseLogStore sends every message to a log store. interest matches the messages that detection
// reads, which are kept in the database as well.
func (s *Syslog) UseLogStore(store *logstore.Client, interest *regexp.Regexp) {
	s.logs, s.interest = store, interest
}

// wanted reports whether detection or an alert rule reads this message, so it has to be in the
// database too. When the rules can't be read, everything is kept: too much is safe, too little
// would silence an alert.
func (s *Syslog) wanted(ctx context.Context, item queued) bool {
	if s.interest == nil || s.interest.MatchString(item.msg.Text) {
		return true
	}
	s.rulesMu.Lock()
	defer s.rulesMu.Unlock()
	if time.Since(s.rulesAt) > 30*time.Second {
		s.rulesAt = time.Now()
		rules := map[string][]string{}
		err := db.AsSystem(ctx, s.pool, func(tx pgx.Tx) error {
			rows, err := tx.Query(ctx, `SELECT tenant_id::text, lower(pattern) FROM alert_rules WHERE kind = 'syslog_match' AND enabled`)
			if err != nil {
				return err
			}
			var tenant, pattern string
			_, err = pgx.ForEachRow(rows, []any{&tenant, &pattern}, func() error {
				rules[tenant] = append(rules[tenant], pattern)
				return nil
			})
			return err
		})
		if err != nil {
			slog.Warn("read syslog alert rules", "error", err)
		} else {
			s.rules, s.rulesKnown = rules, true
		}
	}
	if !s.rulesKnown {
		return true
	}
	text := strings.ToLower(item.msg.Text)
	for _, pattern := range s.rules[item.ref.tenantID] {
		if strings.Contains(text, pattern) {
			return true
		}
	}
	return false
}

// toStore sends a batch to the log store, after anything still waiting from an outage.
func (s *Syslog) toStore(ctx context.Context, batch []queued) {
	for _, item := range batch {
		s.backlog = append(s.backlog, logstore.Entry{TenantID: item.ref.tenantID, DeviceID: item.ref.deviceID, Facility: item.msg.Facility,
			Severity: item.msg.Severity, App: item.msg.App, Text: strings.ReplaceAll(item.msg.Text, "\x00", ""), At: item.msg.At})
	}
	for len(s.backlog) > 0 {
		n := min(len(s.backlog), 5000)
		if err := s.logs.Write(ctx, s.backlog[:n]); err != nil {
			if !s.storeDown {
				s.storeDown = true
				slog.Error("store syslog in the log store", "error", err, "waiting", len(s.backlog))
			}
			if over := len(s.backlog) - maxBacklog; over > 0 {
				s.backlog = append(s.backlog[:0], s.backlog[over:]...)
				s.Dropped.Add(int64(over))
			}
			return
		}
		s.backlog = s.backlog[n:]
	}
	s.backlog = nil
	if s.storeDown {
		s.storeDown = false
		slog.Info("the log store is back, and what waited is stored")
	}
}

// NewSyslog creates a Syslog receiver.
func NewSyslog(pool *pgxpool.Pool, resolver *Resolver) *Syslog {
	return &Syslog{pool: pool, resolver: resolver, queue: make(chan queued, queueSize)}
}

func (s *Syslog) accept(ctx context.Context, sourceIP string, line []byte, now time.Time) {
	s.Received.Add(1)
	ref, ok := s.resolver.lookup(ctx, sourceIP)
	if !ok {
		s.Unknown.Add(1)
		s.noteIgnored(sourceIP, now)
		return
	}
	msg := Parse(line, now)
	if !s.filters.apply(ref, &msg) || !s.keeps(ref.tenantID, msg.Severity) {
		s.Filtered.Add(1)
		return
	}
	select {
	case s.queue <- queued{ref: ref, source: sourceIP, msg: msg}:
	default:
		s.Dropped.Add(1) // losing messages is better than the whole server falling over
	}
}

// ServeUDP receives datagrams until ctx is cancelled.
func (s *Syslog) ServeUDP(ctx context.Context, addr string) error {
	conn, err := net.ListenPacket("udp", addr)
	if err != nil {
		return err
	}
	go func() {
		<-ctx.Done()
		conn.Close()
	}()
	buf := make([]byte, maxMessage)
	for {
		n, from, err := conn.ReadFrom(buf)
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
		if host, _, err := net.SplitHostPort(from.String()); err == nil {
			s.accept(ctx, host, buf[:n], time.Now())
		}
	}
}

// maxStreams is how many syslog streams may be open at once.
const maxStreams = 1024

// ServeTCP receives streams until ctx is cancelled. With a TLS config it serves RFC 5425.
func (s *Syslog) ServeTCP(ctx context.Context, addr string, tlsConfig *tls.Config) error {
	listener, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	if tlsConfig != nil {
		listener = tls.NewListener(listener, tlsConfig)
	}
	go func() {
		<-ctx.Done()
		listener.Close()
	}()
	// Streams are capped, so idle or slow connections can't pile up goroutines and buffers.
	slots := make(chan struct{}, maxStreams)
	for {
		conn, err := listener.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
		select {
		case slots <- struct{}{}:
		default:
			conn.Close()
			continue
		}
		go func() {
			defer func() { <-slots }()
			s.handleStream(ctx, conn)
		}()
	}
}

// handleStream reads both framings of RFC 6587: a length prefix or a line ending.
func (s *Syslog) handleStream(ctx context.Context, conn net.Conn) {
	defer conn.Close()
	host, _, err := net.SplitHostPort(conn.RemoteAddr().String())
	if err != nil {
		return
	}
	reader := bufio.NewReaderSize(conn, maxMessage)
	for ctx.Err() == nil {
		if err := conn.SetReadDeadline(time.Now().Add(5 * time.Minute)); err != nil {
			return
		}
		first, err := reader.Peek(1)
		if err != nil {
			return
		}
		var frame []byte
		if first[0] >= '1' && first[0] <= '9' {
			frame, err = readCounted(reader)
		} else {
			frame, err = readLine(reader)
		}
		if err != nil {
			return
		}
		if len(bytes.TrimSpace(frame)) > 0 {
			s.accept(ctx, host, frame, time.Now())
		}
	}
}

// readCounted reads an octet-counted frame. The length is read a byte at a time and may have at
// most as many digits as maxMessage, so a sender that never sends the space can't make it buffer.
func readCounted(r *bufio.Reader) ([]byte, error) {
	n := 0
	for digits := 0; ; digits++ {
		b, err := r.ReadByte()
		if err != nil {
			return nil, err
		}
		if b == ' ' && digits > 0 {
			break
		}
		if b < '0' || b > '9' || digits >= len(strconv.Itoa(maxMessage)) {
			return nil, errors.New("bad syslog frame length")
		}
		n = n*10 + int(b-'0')
	}
	if n <= 0 || n > maxMessage {
		return nil, errors.New("bad syslog frame length")
	}
	frame := make([]byte, n)
	_, err := io.ReadFull(r, frame)
	return frame, err
}

func readLine(r *bufio.Reader) ([]byte, error) {
	line, err := r.ReadSlice('\n')
	if errors.Is(err, bufio.ErrBufferFull) {
		// Keep what fits and discard the rest of the over-long line.
		kept := append([]byte(nil), line...)
		for errors.Is(err, bufio.ErrBufferFull) {
			_, err = r.ReadSlice('\n')
		}
		return kept, err
	}
	return line, err
}

// Writer stores queued messages until ctx is cancelled, then writes what's left.
func (s *Syslog) Writer(ctx context.Context) {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	batch := make([]queued, 0, batchSize)
	flush := func() {
		if len(batch) == 0 {
			return
		}
		writeCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		if err := s.write(writeCtx, batch); err != nil {
			slog.Error("store syslog", "error", err, "lost", len(batch))
			s.Dropped.Add(int64(len(batch)))
		}
		batch = batch[:0]
	}
	for {
		select {
		case <-ctx.Done():
			for {
				select {
				case item := <-s.queue:
					batch = append(batch, item)
				default:
					flush()
					return
				}
			}
		case item := <-s.queue:
			batch = append(batch, item)
			if len(batch) >= batchSize {
				flush()
			}
		case <-ticker.C:
			flush()
		}
	}
}

func (s *Syslog) write(ctx context.Context, batch []queued) error {
	keep := make([]bool, len(batch))
	for i := range batch {
		keep[i] = true
	}
	if s.logs != nil {
		s.toStore(ctx, batch)
		for i, item := range batch {
			keep[i] = s.wanted(ctx, item)
		}
	}
	return db.AsSystem(ctx, s.pool, func(tx pgx.Tx) error {
		days := map[string]time.Time{}
		for i, item := range batch {
			if keep[i] {
				days[item.msg.At.UTC().Format("20060102")] = item.msg.At.UTC()
			}
		}
		for name, at := range days {
			if err := EnsurePartition(ctx, tx, name, at); err != nil {
				return err
			}
		}
		// COPY isn't allowed on tables with row-level security, so this is a batch of inserts.
		queries := &pgx.Batch{}
		changed := map[string]bool{}
		for i, item := range batch {
			if keep[i] {
				queries.Queue(`INSERT INTO syslog_messages (tenant_id, device_id, source, facility, severity, app, message, at) VALUES ($1, $2, $3, $4, $5, $6, $7, $8)`,
					item.ref.tenantID, item.ref.deviceID, item.source, item.msg.Facility, item.msg.Severity, item.msg.App, strings.ReplaceAll(item.msg.Text, "\x00", ""), item.msg.At)
			}
			// A configuration change goes in the device's event log too, once per user every ten
			// minutes, as one commit can log many lines.
			if user, ok := ConfigChangeBy(item.msg.Text); ok {
				key := item.ref.deviceID + "|" + user
				if !changed[key] {
					changed[key] = true
					queries.Queue(`INSERT INTO device_events (tenant_id, device_id, severity, message, at)
						SELECT $1, $2, 'warning', $3, $4
						WHERE NOT EXISTS (SELECT 1 FROM device_events WHERE device_id = $2 AND message = $3 AND at > $4::timestamptz - interval '10 minutes')`,
						item.ref.tenantID, item.ref.deviceID, "Configuration changed by "+user+" (from the device's log)", item.msg.At)
				}
			}
		}
		if queries.Len() == 0 {
			return nil
		}
		return tx.SendBatch(ctx, queries).Close()
	})
}

// EnsurePartition creates the partition for one UTC day if it isn't there yet.
func EnsurePartition(ctx context.Context, tx pgx.Tx, name string, at time.Time) error {
	day := time.Date(at.Year(), at.Month(), at.Day(), 0, 0, 0, 0, time.UTC)
	_, err := tx.Exec(ctx, fmt.Sprintf(`CREATE TABLE IF NOT EXISTS syslog_messages_%s PARTITION OF syslog_messages FOR VALUES FROM ('%s') TO ('%s')`,
		name, day.Format(time.RFC3339), day.AddDate(0, 0, 1).Format(time.RFC3339)))
	return err
}
