// Command nocone runs the NOCOne server and its admin tasks.
package main

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/base64"
	"errors"
	"flag"
	"fmt"
	"github.com/Pingomni/nocone/internal/buildinfo"
	"github.com/Pingomni/nocone/internal/netguard"
	"github.com/Pingomni/nocone/internal/update"
	"github.com/Pingomni/nocone/internal/webtls"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Pingomni/nocone/internal/alert"
	"github.com/Pingomni/nocone/internal/api"
	"github.com/Pingomni/nocone/internal/auth"
	"github.com/Pingomni/nocone/internal/billing"
	"github.com/Pingomni/nocone/internal/branding"
	"github.com/Pingomni/nocone/internal/checks"
	"github.com/Pingomni/nocone/internal/collector"
	"github.com/Pingomni/nocone/internal/config"
	"github.com/Pingomni/nocone/internal/configbackup"
	"github.com/Pingomni/nocone/internal/db"
	"github.com/Pingomni/nocone/internal/device"
	"github.com/Pingomni/nocone/internal/discovery"
	"github.com/Pingomni/nocone/internal/faults"
	"github.com/Pingomni/nocone/internal/flow"
	"github.com/Pingomni/nocone/internal/forward"
	"github.com/Pingomni/nocone/internal/gnmi"
	"github.com/Pingomni/nocone/internal/housekeeping"
	"github.com/Pingomni/nocone/internal/ingest"
	"github.com/Pingomni/nocone/internal/ipam"
	"github.com/Pingomni/nocone/internal/logstore"
	"github.com/Pingomni/nocone/internal/metrics"
	"github.com/Pingomni/nocone/internal/mitigate"
	"github.com/Pingomni/nocone/internal/poller"
	"github.com/Pingomni/nocone/internal/problem"
	"github.com/Pingomni/nocone/internal/profile"
	"github.com/Pingomni/nocone/internal/secret"
	"github.com/Pingomni/nocone/internal/sources"
	"github.com/Pingomni/nocone/internal/support"
	"github.com/Pingomni/nocone/internal/sysconfig"
	"github.com/Pingomni/nocone/internal/templates"
	"github.com/Pingomni/nocone/internal/trace"
	"github.com/Pingomni/nocone/internal/tracing"
	"github.com/Pingomni/nocone/internal/webpush"
	"github.com/Pingomni/nocone/web"
)

func main() {
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stderr, nil)))
	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	var err error
	switch os.Args[1] {
	case "server":
		err = runServer(ctx)
	case "migrate":
		err = runMigrate(ctx)
	case "user":
		err = runUser(ctx, os.Args[2:])
	case "profile":
		err = runProfile(os.Args[2:])
	case "cert":
		err = runCert(os.Args[2:])
	case "capture":
		err = runCapture(ctx, os.Args[2:])
	case "support":
		err = runSupport(ctx, os.Args[2:])
	case "collector":
		err = runCollector(ctx, os.Args[2:])
	case "netbox":
		err = runNetBox(ctx, os.Args[2:])
	case "device":
		err = runDevice(ctx, os.Args[2:])
	case "brand":
		err = runBrand(ctx, os.Args[2:])
	case "update":
		err = runUpdate(ctx, os.Args[2:])
	case "release":
		err = runRelease(os.Args[2:])
	default:
		usage()
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

func usage() {
	fmt.Fprintln(os.Stderr, `usage:
  nocone server
  nocone migrate
  nocone user create --username NAME [--role admin] [--tenant NAME] [--password-stdin]
  nocone brand show | set [--name NAME] [--accent #RRGGBB] [--logo FILE] [--login-note TEXT] [--support-url URL] | reset
  nocone device add --username ADMIN --host ADDRESS [--port 161] [--name NAME] [--version 2c]
  nocone profile lint [DIRECTORY]
  nocone cert generate --host NAME --cert FILE --key FILE
  nocone netbox sync --url URL --username ADMIN [--dry-run]    reads NOCONE_NETBOX_TOKEN, and the community from NOCONE_NETBOX_COMMUNITY_FILE
  nocone collector --server URL [--spool DIR]    reads the token from NOCONE_COLLECTOR_TOKEN
  nocone capture --host ADDRESS --out FILE [--port 161] [--version 2c]
  nocone support --out FILE    writes the support file: version, recorded errors, device models and compatibility; no secrets
  nocone update check    compares this installation with the latest release
  nocone release keygen --out FILE | public | sign --version X.Y.Z --package FILE`)
}

func runMigrate(ctx context.Context) error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	return db.Migrate(ctx, cfg.DatabaseURL)
}

func runUser(ctx context.Context, args []string) error {
	if len(args) == 0 || args[0] != "create" {
		return errors.New("usage: nocone user create --username NAME")
	}
	flags := flag.NewFlagSet("user create", flag.ContinueOnError)
	username := flags.String("username", "", "sign-in name")
	display := flags.String("name", "", "display name")
	role := flags.String("role", "admin", "admin, operator or viewer")
	tenant := flags.String("tenant", "Default", "tenant name, created if new")
	fromStdin := flags.Bool("password-stdin", false, "read the password from standard input")
	platform := flags.Bool("platform-admin", false, "may also create tenants, across the whole installation")
	if err := flags.Parse(args[1:]); err != nil {
		return err
	}
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	pool, err := db.Connect(ctx, cfg.DatabaseURL)
	if err != nil {
		return err
	}
	defer pool.Close()

	var password string
	if *fromStdin {
		line, err := bufio.NewReader(os.Stdin).ReadString('\n')
		if err != nil && line == "" {
			return fmt.Errorf("read password: %w", err)
		}
		password = strings.TrimRight(line, "\r\n")
	} else {
		b := make([]byte, 18)
		if _, err := rand.Read(b); err != nil {
			return err
		}
		password = base64.RawURLEncoding.EncodeToString(b)
	}
	if err := auth.CreateUser(ctx, pool, *tenant, *username, *display, *role, password); err != nil {
		return err
	}
	if *platform {
		if err := auth.SetPlatformAdmin(ctx, pool, *username, true); err != nil {
			return err
		}
	}
	fmt.Printf("Created user %q with role %s.\n", auth.NormalizeUsername(*username), *role)
	if !*fromStdin {
		fmt.Printf("Generated password, shown once: %s\n", password)
	}
	return nil
}

func runServer(ctx context.Context) error {
	// From here on every warning and error the server logs is also kept for Settings → System health.
	recorder := faults.NewRecorder()
	slog.SetDefault(slog.New(recorder.Handler(slog.NewJSONHandler(os.Stderr, nil))))
	if err := recorder.WatchCrashes(stateDir()); err != nil {
		slog.Warn("crashes won't be recorded", "error", err)
	}
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	if err := db.Migrate(ctx, cfg.DatabaseURL); err != nil {
		return err
	}
	pool, err := db.Connect(ctx, cfg.DatabaseURL)
	if err != nil {
		return err
	}
	defer pool.Close()
	netguard.SetInternalLookup(db.InternalTargets(pool))
	// Tenants' channels, checks and devices may never reach this installation's own services.
	netguard.Protect(cfg.VictoriaURL, cfg.DatabaseURL, cfg.OxidizedURL, cfg.LogsURL)
	box, err := secret.New(cfg.SecretKey)
	if err != nil {
		return err
	}
	authSvc, err := auth.NewService(pool, box, cfg.SessionIdle, cfg.SessionAbsolute)
	if err != nil {
		return err
	}
	ui, err := web.UI()
	if err != nil {
		return err
	}
	go cleanupLoop(ctx, authSvc)

	library, err := profile.Load()
	if err != nil {
		return fmt.Errorf("load device profiles: %w", err)
	}
	stopTracing, err := tracing.Setup(ctx, cfg.OTLPEndpoint)
	if err != nil {
		return err
	}
	defer func() {
		// The server context has ended by now, but the last spans still need sending.
		flush, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := stopTracing(flush); err != nil {
			slog.Warn("flush traces", "error", err)
		}
	}()
	metricsClient := metrics.New(cfg.VictoriaURL)
	// Optional: with it, syslog is kept there and only what detection reads stays in the database.
	var logStore *logstore.Client
	if cfg.LogsURL != "" {
		logStore = logstore.New(cfg.LogsURL)
		// It starts beside this server, so it may need a moment.
		var pingErr error
		for range 15 {
			pingCtx, cancelPing := context.WithTimeout(context.Background(), 2*time.Second)
			pingErr = logStore.Ping(pingCtx)
			cancelPing()
			if pingErr == nil || ctx.Err() != nil {
				break
			}
			time.Sleep(time.Second)
		}
		if pingErr != nil {
			slog.Warn("the log store isn't answering; syslog waits in memory until it does. Check the nocone-logs service, or set NOCONE_LOGS_URL=off to keep syslog in PostgreSQL", "error", pingErr)
		}
	}
	// Alert rules read graph history for conditions over a period, such as avg(value,5m).
	alert.History = metricsClient
	devices := device.NewStore(pool, box)
	var workers sync.WaitGroup
	defer workers.Wait()
	start := func(enabled bool, fn func()) {
		if !enabled {
			return
		}
		workers.Add(1)
		go func() {
			defer workers.Done()
			fn()
		}()
	}
	start(true, func() { recorder.Run(ctx, pool) })
	sender := alert.NewSender()
	push := webpush.New(pool, box)
	sender.Push = push
	checker := checks.NewService(pool)
	var writer poller.Writer = metricsClient
	if cfg.MetricSpool != "" {
		durable, err := metrics.NewDurable(metricsClient, cfg.MetricSpool, cfg.MetricSpoolMB<<20)
		if err != nil {
			return err
		}
		writer = durable
		start(true, func() { durable.Run(ctx) })
	}
	localPoller := poller.New(pool, box, writer, poller.Options{Library: library})
	start(cfg.Roles["poller"], func() { localPoller.Run(ctx) })
	start(cfg.Roles["alerts"], func() { alert.NewEngine(pool).Run(ctx) })
	start(cfg.Roles["alerts"], func() { alert.NewNotifier(pool, box, sender).Run(ctx) })
	start(cfg.Roles["alerts"], func() { alert.NewActionRunner(pool, box).Run(ctx) })
	start(cfg.Roles["alerts"], func() { forward.NewWorker(pool, box).Run(ctx) })
	// Blackholing over BGP. It does nothing until a tenant sets up a router and turns it on.
	start(cfg.Roles["alerts"], func() { mitigate.NewManager(pool).Run(ctx) })
	start(cfg.Roles["alerts"], func() { housekeeping.Run(ctx, pool, housekeeping.Default()) })
	start(cfg.Roles["alerts"], func() { billing.NewWorker(pool, metricsClient).Run(ctx) })
	start(cfg.Roles["alerts"], func() { problem.Run(ctx, pool) })
	start(cfg.Roles["alerts"], func() { ipam.Run(ctx, pool, poller.Probe) })
	start(cfg.Roles["alerts"], func() { trace.NewWorker(pool, writer, trace.Engine{}, net.DefaultResolver).Run(ctx) })
	start(cfg.Roles["checks"], func() { checker.Run(ctx) })
	start(cfg.Roles["alerts"], func() { devices.RunMaintenance(ctx) })
	var syslogManager *ingest.Manager
	if cfg.Roles["ingest"] {
		syslogManager = startIngest(ctx, cfg, pool, box, logStore, metricsClient, &workers)
	}
	if !cfg.Roles["api"] {
		slog.Info("worker started without the API", "roles", cfg.Roles)
		<-ctx.Done()
		return nil
	}
	apiServer := api.New(authSvc, devices, metricsClient, alert.NewStore(pool, box, sender), cfg.CookieSecure, ui)
	apiServer.TrustProxies(cfg.TrustedProxies)
	configRules := configbackup.NewRules(pool, box)
	apiServer.UseConfigRules(configRules)
	start(cfg.Roles["alerts"], func() { configRules.Run(ctx) })
	apiServer.UseForwarding(forward.NewStore(pool, box))
	apiServer.UsePush(push)
	metricSources := sources.NewStore(pool, box, writer)
	apiServer.UseSources(metricSources)
	deviceTemplates := templates.NewStore(pool, metricSources)
	apiServer.UseTemplates(deviceTemplates)
	start(cfg.Roles["poller"], func() { deviceTemplates.Run(ctx) })
	start(cfg.Roles["poller"], func() { metricSources.Run(ctx) })
	apiServer.UseUpdates(update.NewChecker(buildinfo.Version, netguard.HTTPClient(30*time.Second, true)))
	apiServer.UseSettings(settingsFrom(cfg))
	apiServer.UseLogStore(logStore)
	captures := support.NewCaptures(ctx, pool, devices)
	defer captures.Wait()
	apiServer.UseSupport(recorder, captures)
	apiServer.UsePortReader(localPoller)
	apiServer.UseOIDReader(localPoller)
	apiServer.UseSyslogManager(syslogManager)
	apiServer.ExposeMetrics(cfg.MetricsToken, pool)
	finder := discovery.New(ctx, pool, devices, poller.Addresses)
	finder.UseSecrets(box)
	defer finder.Wait()
	start(true, func() { finder.RunSchedules(ctx) })
	apiServer.UseDiscovery(finder, library)
	apiServer.UseChecks(checker)
	apiServer.UseCollectors(collector.NewStore(pool, box, localPoller))
	if configs := configbackup.NewStore(pool, box, cfg.OxidizedURL); configs != nil {
		apiServer.UseConfigBackup(configs)
		start(cfg.Roles["alerts"], func() { configs.Run(ctx) })
	}
	system := sysconfig.New(pool, box, sysconfig.Hooks{
		Auth: authSvc, SetSAML: apiServer.UseSAML, SetOIDC: apiServer.UseOIDC, SetOxidized: apiServer.UseConfigBackup, RunOxidized: cfg.Roles["alerts"],
		Fixed: map[string]bool{"ldap": cfg.LDAPURL != "", "saml": cfg.SAMLRootURL != "", "oidc": cfg.OIDCIssuer != "", "oxidized": cfg.OxidizedURL != "", "syslog_tls": cfg.SyslogTLS != ""},
	})
	apiServer.UseSystemConfig(system)
	start(true, func() { system.Run(ctx) })
	apiServer.UseGNMI(gnmi.NewStore(pool, box))
	streams, err := gnmi.NewCollector(pool, box, writer, cfg.GNMICAFile, cfg.GNMISkipVerify)
	if err != nil {
		return err
	}
	start(cfg.Roles["poller"], func() { streams.Run(ctx) })
	start(cfg.Roles["alerts"], func() { apiServer.RunSchedules(ctx) })
	if cfg.LDAPURL != "" {
		directory, err := auth.NewLDAP(authSvc, auth.LDAPConfig{
			URL: cfg.LDAPURL, StartTLS: cfg.LDAPStartTLS, CAFile: cfg.LDAPCAFile, BindDN: cfg.LDAPBindDN, BindPassword: cfg.LDAPBindPassword,
			BaseDN: cfg.LDAPBaseDN, UserFilter: cfg.LDAPUserFilter, AdminGroup: cfg.LDAPAdminGroup, OperatorGroup: cfg.LDAPOperatorGroup,
			DefaultRole: cfg.LDAPRole, TenantName: cfg.LDAPTenant,
		})
		if err != nil {
			return err
		}
		authSvc.UseLDAP(directory)
	}
	if cfg.SAMLRootURL != "" {
		sso, err := auth.NewSAML(ctx, authSvc, auth.SAMLConfig{
			RootURL: cfg.SAMLRootURL, IDPMetadataURL: cfg.SAMLMetadataURL, IDPMetadataFile: cfg.SAMLMetadataFile, CertFile: cfg.SAMLCert, KeyFile: cfg.SAMLKey,
			TenantName: cfg.SAMLTenant, DefaultRole: cfg.SAMLRole, Label: cfg.SAMLLabel,
		})
		if err != nil {
			return err
		}
		apiServer.UseSAML(sso)
	}
	if cfg.OIDCIssuer != "" {
		sso, err := auth.NewOIDC(ctx, authSvc, auth.OIDCConfig{
			Issuer: cfg.OIDCIssuer, ClientID: cfg.OIDCClientID, ClientSecret: cfg.OIDCClientSecret, RedirectURL: cfg.OIDCRedirectURL,
			TenantName: cfg.OIDCTenant, DefaultRole: cfg.OIDCRole, Label: cfg.OIDCLabel,
		})
		if err != nil {
			return err
		}
		apiServer.UseOIDC(sso)
	}
	srv := &http.Server{
		Addr:              cfg.Listen,
		Handler:           apiServer.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      60 * time.Second,
		IdleTimeout:       2 * time.Minute,
	}
	errc := make(chan error, 1)
	if cfg.TLSCert != "" {
		// The certificate can change from the settings page, so it's looked up on each connection.
		certs, err := webtls.New(ctx, pool, box, webtls.Options{CertFile: cfg.TLSCert, KeyFile: cfg.TLSKey, Listen: cfg.Listen, ACMEDirectory: cfg.ACMEDirectory})
		if err != nil {
			return err
		}
		go certs.Run(ctx)
		apiServer.UseWebTLS(certs)
		srv.TLSConfig = certs.TLSConfig()
		go func() { errc <- srv.ListenAndServeTLS("", "") }()
	} else {
		go func() { errc <- srv.ListenAndServe() }()
	}
	slog.Info("server started", "listen", cfg.Listen, "tls", cfg.TLSCert != "")
	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
	}
	shutdown, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	return srv.Shutdown(shutdown)
}

func startIngest(ctx context.Context, cfg config.Config, pool *pgxpool.Pool, box *secret.Box, logStore *logstore.Client, metricsClient *metrics.Client, workers *sync.WaitGroup) *ingest.Manager {
	resolver := ingest.NewResolver(pool)
	syslog := ingest.NewSyslog(pool, resolver)
	if logStore != nil {
		syslog.UseLogStore(logStore, problem.SyslogInterest)
		// Once per installation: what was in the database before goes to the store too.
		workers.Add(1)
		go func() {
			defer workers.Done()
			if err := ingest.CopyToLogStore(ctx, pool, logStore); err != nil && ctx.Err() == nil {
				slog.Error("copy stored syslog to the log store", "error", err)
			}
		}()
	}
	serve := func(name string, run func() error) {
		workers.Add(1)
		go func() {
			defer workers.Done()
			if err := run(); err != nil {
				slog.Error("listener stopped", "listener", name, "error", err)
			}
		}()
	}
	// The writer and clean-up always run, as listeners can be turned on from the settings page.
	workers.Add(1)
	go func() {
		defer workers.Done()
		syslog.Writer(ctx)
	}()
	workers.Add(1)
	go func() {
		defer workers.Done()
		ticker := time.NewTicker(time.Hour)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if err := ingest.PruneSyslog(ctx, pool, time.Now()); err != nil && ctx.Err() == nil {
					slog.Error("prune syslog", "error", err)
				}
			}
		}
	}()
	// Groups chosen by rules follow devices as they're added, renamed and moved.
	workers.Add(1)
	go func() {
		defer workers.Done()
		ticker := time.NewTicker(time.Minute)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				err := db.AsSystem(ctx, pool, func(tx pgx.Tx) error {
					_, err := device.RefreshRuleGroups(ctx, tx)
					return err
				})
				if err != nil && ctx.Err() == nil {
					slog.Error("refresh rule groups", "error", err)
				}
			}
		}
	}()
	manager := ingest.NewManager(pool, syslog, cfg.SyslogUDP, cfg.SyslogTCP)
	workers.Add(1)
	go func() {
		defer workers.Done()
		manager.Run(ctx)
	}()
	collector := flow.NewCollector(pool, resolver.Lookup)
	// The installation's own name, logo and colour, reread for changes made from the command line.
	workers.Add(1)
	go func() {
		defer workers.Done()
		branding.Run(ctx, pool)
	}()
	// DDoS detection reads the flows as they arrive and, without them, checks ports over SNMP.
	ddos := flow.NewDDoS(pool)
	// A port that is as busy as it usually is at this time of day isn't under attack.
	ddos.UseHistory(metricsClient)
	collector.WatchForDDoS(ddos)
	workers.Add(1)
	go func() {
		defer workers.Done()
		ddos.Run(ctx)
	}()
	traps := ingest.NewTraps(pool, box, resolver)
	manager.UseExtras(ingest.Extras{
		TLS: func(c context.Context, addr string) error {
			settings, _, err := sysconfig.SyslogTLS(c, pool, box)
			if err != nil {
				return err
			}
			return syslog.ServeTCP(c, addr, settings)
		},
		TLSVersion: func(c context.Context) string {
			_, version, err := sysconfig.SyslogTLS(c, pool, box)
			if err != nil {
				return ""
			}
			return version
		},
		Traps: traps.Serve, Flows: collector.Serve, TrapsRefused: traps.Refused,
		FixedTLS: cfg.SyslogTLS, FixedTraps: cfg.TrapListen, FixedFlows: cfg.FlowListen,
	})
	if cfg.FlowListen != "" {
		serve("flows", func() error { return collector.Serve(ctx, cfg.FlowListen) })
	}
	{
		workers.Add(1)
		go func() {
			defer workers.Done()
			ticker := time.NewTicker(time.Hour)
			defer ticker.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-ticker.C:
					if err := flow.Prune(ctx, pool, 7*24*time.Hour, time.Now()); err != nil && ctx.Err() == nil {
						slog.Error("prune flows", "error", err)
					}
				}
			}
		}()
	}
	if cfg.SyslogUDP != "" {
		serve("syslog-udp", func() error { return syslog.ServeUDP(ctx, cfg.SyslogUDP) })
	}
	if cfg.SyslogTCP != "" {
		serve("syslog-tcp", func() error { return syslog.ServeTCP(ctx, cfg.SyslogTCP, nil) })
	}
	if cfg.SyslogTLS != "" {
		cert, err := tls.LoadX509KeyPair(cfg.TLSCert, cfg.TLSKey)
		if err != nil {
			slog.Error("load certificate for syslog", "error", err)
		} else {
			serve("syslog-tls", func() error {
				return syslog.ServeTCP(ctx, cfg.SyslogTLS, &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12})
			})
		}
	}
	if cfg.TrapListen != "" {
		serve("traps", func() error { return traps.Serve(ctx, cfg.TrapListen) })
	}
	return manager
}

func cleanupLoop(ctx context.Context, svc *auth.Service) {
	ticker := time.NewTicker(time.Hour)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := svc.Cleanup(ctx); err != nil {
				slog.Error("session cleanup", "error", err)
			}
		}
	}
}

// settingsFrom picks what the settings page may show. Secrets and addresses stay out.
// stateDir is where the server may keep small files of its own. systemd sets STATE_DIRECTORY from
// the unit's StateDirectory; NOCONE_STATE_DIR names one anywhere else. Without either there is none.
func stateDir() string {
	if dir := os.Getenv("NOCONE_STATE_DIR"); dir != "" {
		return dir
	}
	// systemd gives a colon-separated list; ours has one entry.
	return strings.SplitN(os.Getenv("STATE_DIRECTORY"), ":", 2)[0]
}

func settingsFrom(cfg config.Config) api.ServerSettings {
	roles := make([]string, 0, len(cfg.Roles))
	for role, on := range cfg.Roles {
		if on {
			roles = append(roles, role)
		}
	}
	sort.Strings(roles)
	return api.ServerSettings{
		Roles:              roles,
		SessionIdleHours:   int(cfg.SessionIdle.Hours()),
		SessionMaxHours:    int(cfg.SessionAbsolute.Hours()),
		SecureCookies:      cfg.CookieSecure,
		BuiltInTLS:         cfg.TLSCert != "",
		TrustedProxies:     len(cfg.TrustedProxies),
		MetricSpool:        cfg.MetricSpool != "",
		PrometheusEndpoint: cfg.MetricsToken != "",
		Tracing:            cfg.OTLPEndpoint != "",
		LogStore:           map[bool]string{false: "PostgreSQL", true: "VictoriaLogs"}[cfg.LogsURL != ""],
		Listeners: []api.Toggle{
			{Name: "Syslog over UDP", On: cfg.SyslogUDP != ""},
			{Name: "Syslog over TCP", On: cfg.SyslogTCP != ""},
			{Name: "Syslog over TLS", On: cfg.SyslogTLS != ""},
			{Name: "SNMP traps", On: cfg.TrapListen != ""},
			{Name: "NetFlow and IPFIX", On: cfg.FlowListen != ""},
		},
		SignIn: []api.Toggle{
			{Name: "LDAP or Active Directory", On: cfg.LDAPURL != ""},
			{Name: "SAML", On: cfg.SAMLMetadataURL != "" || cfg.SAMLMetadataFile != ""},
			{Name: "OpenID Connect", On: cfg.OIDCIssuer != ""},
		},
		Integrations: []api.Toggle{
			{Name: "Configuration backup with Oxidized", On: cfg.OxidizedURL != ""},
		},
	}
}
