// Command hub is the harnessly hub: the server people sign in to, which keeps their spaces and machines and carries a
// browser to a machine's runtime (docs/hub/architecture.md). Everything is configured by HUB_* variables
// (docs/hub/deploy.md).
//
//	hub                run the hub
//	hub check-config   read the configuration and print what it switches on, without starting anything
//	hub config         check, explain or describe the installation document (docs/hub/installation.md)
//	hub healthcheck    ask a running hub on this host whether it is up (for container health checks)
//	hub sites          run the sites module on its own (docs/hub/sites.md)
//	hub seed           make organizations, tenants, teams and roles from a file (docs/hub/orgs.md, «Seeding»)
//	hub doctor         check what the hub depends on: the extension adapters (docs/hub/extensions.md)
//	hub machine-code   a registration code for a person's machine, without the page (AGENT_HUB_OBSERVE_FILE)
//	hub schema snapshot   write the expected database schema (internal/hub/store/schema/*.json) for the migrations
//	hub version
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/ly-solutions/harnessly/internal/designkit/kitadd"
	"github.com/ly-solutions/harnessly/internal/hub/api"
	"github.com/ly-solutions/harnessly/internal/hub/appsview"
	"github.com/ly-solutions/harnessly/internal/hub/buildinfo"
	"github.com/ly-solutions/harnessly/internal/hub/config"
	"github.com/ly-solutions/harnessly/internal/hub/designview"
	"github.com/ly-solutions/harnessly/internal/hub/diag"
	"github.com/ly-solutions/harnessly/internal/hub/mail"
	"github.com/ly-solutions/harnessly/web"
)

// shutdownGrace is how long the standalone sites server waits for its requests when it stops.
const shutdownGrace = 20 * time.Second

func main() {
	if len(os.Args) > 1 && os.Args[1] == kitadd.SandboxHelperArg {
		if err := kitadd.RunSandboxHelper(os.Args[2:]); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(2)
		}
		return
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()
	os.Exit(run(ctx, os.Args[1:], os.LookupEnv, os.Stdout, os.Stderr))
}

// run is main without the process around it: the arguments, the environment and the output are passed in, and the
// exit code is returned.
func run(ctx context.Context, args []string, lookup func(string) (string, bool), stdout, stderr io.Writer) int {
	cmd := "serve"
	if len(args) > 0 {
		cmd, args = args[0], args[1:]
	}
	switch cmd {
	case "version", "-v", "--version":
		fmt.Fprintln(stdout, buildinfo.Version)
		return 0
	case "healthcheck":
		return healthcheck(ctx, lookup, stdout, stderr)
	case "check-config":
		cfg, err := config.Load(lookup)
		if err != nil {
			printConfigError(stderr, err)
			return 2
		}
		describe(stdout, cfg)
		return 0
	case "serve":
		if len(args) > 0 {
			fmt.Fprintf(stderr, "hub serve takes no arguments, got %q\n", args[0])
			return 2
		}
		cfg, err := config.Load(lookup)
		if err != nil {
			printConfigError(stderr, err)
			return 2
		}
		if err := serve(ctx, cfg, nil, stderr); err != nil {
			fmt.Fprint(stderr, "hub: ", diag.Describe(err))
			return exitCode(err)
		}
		return 0
	case "config":
		return runConfig(ctx, args, lookup, stdout, stderr)
	case "schema":
		return runSchema(ctx, args, stdout, stderr)
	case "sites":
		return runSites(ctx, args, lookup, stdout, stderr)
	case "storage":
		return runStorage(ctx, args, lookup, stdout, stderr)
	case "store":
		return runStore(ctx, args, lookup, stdout, stderr)
	case "seed":
		return runSeed(ctx, args, lookup, stdout, stderr)
	case "design":
		return runDesign(ctx, args, lookup, stdout, stderr)
	case "env-seed":
		return runEnvSeed(ctx, args, lookup, stdout, stderr)
	case "postfilter-recovery":
		return runRecovery(ctx, args, lookup, stdout, stderr)
	case "doctor":
		return runDoctor(ctx, args, lookup, stdout, stderr)
	case "machine-code":
		return runMachineCode(ctx, args, lookup, stdout, stderr)
	case "help", "-h", "--help":
		fmt.Fprint(stdout, usage)
		return 0
	default:
		fmt.Fprintf(stderr, "hub: unknown command %q\n\n%s", cmd, usage)
		return 2
	}
}

const usage = `usage: hub [serve | check-config | config check|explain|schema | healthcheck | sites | storage migrate [--dry-run] [--remove-source] | store backup|gc|migrate | seed --file seed.yaml [--dry-run] | env-seed --file env.yaml [--dry-run] | design import-gateway [--dry-run] | postfilter-recovery --user ID --from RFC3339 --until RFC3339 [--dry-run | --apply-run ID] | doctor | schema snapshot [--dir d] [--postgres url] | machine-code --space <slug> --owner <email> [--profile p] | version]

The hub is configured by HUB_* environment variables; see docs/hub/deploy.md.
`

// logger writes to w at the configured level.
func logger(w io.Writer, level string) *slog.Logger {
	return serverLogger(w, level, "text")
}

func serverLogger(w io.Writer, level, format string) *slog.Logger {
	var l slog.Level
	switch level {
	case "debug":
		l = slog.LevelDebug
	case "warn":
		l = slog.LevelWarn
	case "error":
		l = slog.LevelError
	}
	opts := &slog.HandlerOptions{Level: l}
	if format == "json" {
		// Use the Elastic Common Schema event timestamp for JSON collectors.
		opts.ReplaceAttr = func(groups []string, a slog.Attr) slog.Attr {
			if len(groups) == 0 && a.Key == slog.TimeKey && a.Value.Kind() == slog.KindTime {
				a.Key = "@timestamp"
			}
			return a
		}
		return slog.New(slog.NewJSONHandler(w, opts))
	}
	return slog.New(slog.NewTextHandler(w, opts))
}

// serve runs the hub until ctx ends. ready, when set, gets the address it listens on once it does.
func serve(ctx context.Context, cfg *config.Config, ready chan<- string, logOut io.Writer) error {
	log := serverLogger(logOut, cfg.LogLevel, cfg.LogFormat)
	slog.SetDefault(log)

	if err := os.MkdirAll(cfg.DataDir, 0o700); err != nil {
		return &diag.Problem{Code: diag.DataDirError, What: "data folder " + cfg.DataDir, Err: err,
			Fix: "HUB_DATA_DIR must exist or be makeable, and be writable by the user the hub runs as"}
	}
	// The hub's own errors go to harnessly's makers like a runtime's, unless turned off (docs/self-host/telemetry.md).
	log = withHubTelemetry(ctx, cfg, log, osGetenv)
	slog.SetDefault(log)
	// Connect first and migrate second, so the two failures get their own codes; StartupError stays reachable
	// through Problem.Err for the exit code.
	db, err := connectDB(ctx, cfg, log)
	if err != nil {
		return &diag.Problem{Code: diag.DBUnreachable, What: "database", Err: err,
			Fix: "check HUB_DATABASE_URL (host, port, user, password, database name) and that the database accepts connections from this machine"}
	}
	if err := db.Migrate(ctx); err != nil {
		db.Close()
		return &diag.Problem{Code: diag.MigrationsLeft, What: "migrations", Err: err, Fix: "the database user needs rights to change the schema; a failed migration left the database as it was (each runs in a transaction)"}
	}
	defer db.Close()

	var mailer mail.Mailer
	if cfg.SMTPURL != "" {
		if mailer, err = mail.NewSMTP(cfg.SMTPURL, cfg.MailFrom); err != nil {
			return err
		}
	} else if cfg.AuthEmailOff {
		mailer = mail.Off{}
	} else {
		// config.Load refuses this already; a configuration built another way must not get a hub whose log is a mailbox.
		if cfg.MailLogRefused() {
			return errors.New("HUB_SMTP_URL is required on an https hub and in the cloud edition (or HUB_MAIL_LOG=allow): sign-in codes and invitation links must not be written to the log")
		}
		mailer = mail.Log{Logger: log}
	}
	// design projects are read and edited through the hub's store (the API does not import the view).
	api.DesignView = designview.Hub
	api.AppsView = appsview.Hub
	hub, err := api.New(api.Options{Config: cfg, DB: db, Mailer: mailer, Log: log, UI: web.HubDist(), Workspace: web.Dist()})
	if err != nil {
		return err
	}

	ln, err := net.Listen("tcp", cfg.Listen)
	if err != nil {
		return &diag.Problem{Code: diag.PortBusy, What: "listening on " + cfg.Listen, Err: err,
			Fix: "another process holds the port, or the user may not use it: change HUB_LISTEN or stop the other one (`ss -ltnp`)"}
	}
	srv := &http.Server{
		Handler:           hub.Handler,
		ReadHeaderTimeout: 10 * time.Second,
		// No read or write timeout: event streams, agent links and tunnelled WebSockets live for hours.
		IdleTimeout: 2 * time.Minute,
		ErrorLog:    slog.NewLogLogger(log.Handler(), slog.LevelWarn),
	}
	bg, stopBackground := context.WithCancel(ctx)
	defer stopBackground()
	go hub.Run(bg)
	go importDesignsAtStart(bg, cfg, hub.Design, log)
	go registerDesignsAtStart(bg, cfg, hub.Design, hub.Store, log)

	log.Info("hub started", "version", buildinfo.Version, "listen", ln.Addr().String(), "publicUrl", cfg.PublicURL,
		"edition", cfg.Edition, "database", dbKind(cfg), "mail", mailer.Mode(), "runtime", runtimeMode(cfg))
	for _, w := range cfg.Warnings {
		log.Error(w, notReported)
	}
	if doc := cfg.Installation; doc != nil {
		log.Info("installation document", "source", doc.Source, "hash", doc.ShortHash())
		for _, p := range append(cfg.InstallationWarnings, doc.Check(hubFacts(cfg))...) {
			log.Warn(p.Text(), "code", p.Code, "todo", p.Hint)
		}
	}
	for _, f := range config.OverdueFlags(time.Now()) {
		log.Info("temporary switch is past its removal date", "switch", f.Name, "removeAfter", f.RemoveAfter)
	}
	if !cfg.SubdomainMode() {
		log.Warn("no HUB_RUNTIME_DOMAIN: a machine's page runs on the hub's own origin, with the signed-in person's session, so connect only machines you trust as much as the hub (docs/hub/deploy.md)")
	}
	if cfg.Signup == "invite" && len(cfg.AdminEmails) == 0 && !cfg.OIDCEmailTrusted {
		log.Warn("HUB_SIGNUP=invite and no HUB_ADMIN_EMAILS: the first account becomes the administrator and must prove its email (an email code, GitHub); to take an OpenID Connect provider's address as proven set HUB_OIDC_EMAIL_TRUSTED=on, or name the administrator in HUB_ADMIN_EMAILS")
	}
	if mailer.Mode() == "log" {
		if cfg.Secure || cfg.Edition == config.EditionCloud {
			log.Warn("HUB_MAIL_LOG=allow and no HUB_SMTP_URL: every sign-in code and invitation link is written to this log, so whoever can read it can sign in as anyone; set HUB_SMTP_URL")
		} else {
			log.Warn("no HUB_SMTP_URL: sign-in codes and invitation links are written to this log (fine for one host on plain http, not for a shared hub)")
		}
	}
	if ready != nil {
		ready <- ln.Addr().String()
	}

	failed := make(chan error, 3)
	go func() {
		if err := srv.Serve(ln); !errors.Is(err, http.ErrServerClosed) {
			failed <- err
		}
	}()
	// The replicas' hop is served apart from everything a browser or a machine reaches.
	if hub.Internal != nil {
		iln, err := net.Listen("tcp", cfg.ReplicaListen)
		if err != nil {
			_ = srv.Close()
			return &diag.Problem{Code: diag.PortBusy, What: "listening on " + cfg.ReplicaListen, Err: err,
				Fix: "another process holds the port, or the user may not use it: change HUB_REPLICA_LISTEN or stop the other one (`ss -ltnp`)"}
		}
		internal := &http.Server{Handler: hub.Internal, ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 2 * time.Minute,
			ErrorLog: slog.NewLogLogger(log.Handler(), slog.LevelWarn)}
		defer func() { _ = internal.Close() }()
		log.Info("replica hop listening", "listen", iln.Addr().String())
		go func() {
			if err := internal.Serve(iln); !errors.Is(err, http.ErrServerClosed) {
				failed <- err
			}
		}()
	}
	// The numbers are served apart as well: they are open to whoever reaches the listener.
	if cfg.MetricsListen != "" {
		mln, err := net.Listen("tcp", cfg.MetricsListen)
		if err != nil {
			_ = srv.Close()
			return &diag.Problem{Code: diag.PortBusy, What: "listening on " + cfg.MetricsListen, Err: err,
				Fix: "another process holds the port, or the user may not use it: change HUB_METRICS_LISTEN or stop the other one (`ss -ltnp`)"}
		}
		ms := &http.Server{Handler: hub.Metrics, ReadHeaderTimeout: 10 * time.Second, ReadTimeout: 30 * time.Second,
			WriteTimeout: 30 * time.Second, IdleTimeout: 2 * time.Minute, ErrorLog: slog.NewLogLogger(log.Handler(), slog.LevelWarn)}
		defer func() { _ = ms.Close() }()
		log.Info("metrics listening", "listen", mln.Addr().String())
		go func() {
			if err := ms.Serve(mln); !errors.Is(err, http.ErrServerClosed) {
				failed <- err
			}
		}()
	}
	select {
	case err := <-failed:
		return err
	case <-ctx.Done():
	}

	log.Info("hub stopping", "grace", cfg.ShutdownGrace, "settle", cfg.DrainSettle, "links", cfg.DrainLinks)
	return stopHub(stopSteps{
		grace: cfg.ShutdownGrace, settle: cfg.DrainSettle, window: cfg.DrainLinks,
		unready: hub.BeginDrain,
		wait:    waitFor,
		drainLinks: func(ctx context.Context, window time.Duration) {
			log.Info("links drained", "asked", hub.DrainLinks(ctx, window))
		},
		stopBackground: stopBackground,
		closeStreams:   hub.Shutdown,
		shutdown: func(ctx context.Context) error {
			if err := srv.Shutdown(ctx); err != nil {
				_ = srv.Close()
				return fmt.Errorf("shutdown: %w", err)
			}
			return nil
		},
	})
}

// stopSteps is what a stop is made of. The order is stopHub's: the steps are named so it can be read, and tested.
type stopSteps struct {
	// grace bounds the whole stop; settle and window are the two waits of a drain (config.DrainSettle, DrainLinks).
	grace, settle, window time.Duration
	// unready takes the hub out of rotation: not ready, no new links; it still serves.
	unready func()
	// wait sleeps for d or until ctx ends.
	wait func(ctx context.Context, d time.Duration)
	// drainLinks asks the machines to dial again, one at a time over window.
	drainLinks func(ctx context.Context, window time.Duration)
	// stopBackground ends the hub's own loops; closeStreams the event streams and whatever links are left, which
	// never end by themselves; shutdown waits for the requests under way.
	stopBackground func()
	closeStreams   func()
	shutdown       func(ctx context.Context) error
}

// stopHub stops a hub without cutting what it serves: it first says it is not ready and waits for the balancer to
// hear it, then moves its machines away one by one, and only then ends its loops and streams and waits for the
// requests under way. Everything fits in grace: a step that runs out of it is cut short and the next ones still run.
func stopHub(s stopSteps) error {
	ctx, cancel := context.WithTimeout(context.Background(), s.grace)
	defer cancel()
	s.unready()
	if s.settle > 0 {
		s.wait(ctx, s.settle)
	}
	if s.window > 0 {
		s.drainLinks(ctx, s.window)
	}
	s.stopBackground()
	// Event streams and agent links never end by themselves: close them first, or the wait below lasts its whole grace.
	s.closeStreams()
	return s.shutdown(ctx)
}

func waitFor(ctx context.Context, d time.Duration) {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
	case <-t.C:
	}
}

func dbKind(cfg *config.Config) string {
	if cfg.IsPostgres() {
		return "postgres"
	}
	return "sqlite"
}

func runtimeMode(cfg *config.Config) string {
	if cfg.SubdomainMode() {
		return "subdomain " + cfg.RuntimeDomain
	}
	return "path"
}

// describe prints what a configuration switches on. It never prints a secret.
func describe(w io.Writer, cfg *config.Config) {
	on := func(b bool) string {
		if b {
			return "on"
		}
		return "off"
	}
	fmt.Fprintf(w, "public URL     %s\n", cfg.PublicURL)
	fmt.Fprintf(w, "listen         %s\n", cfg.Listen)
	fmt.Fprintf(w, "edition        %s, sign-up %s\n", cfg.Edition, cfg.Signup)
	fmt.Fprintf(w, "database       %s\n", dbKind(cfg))
	if cfg.AuthEmailOff {
		fmt.Fprintln(w, "email code     off (HUB_AUTH_EMAIL=off): sign-in only through OpenID Connect, GitHub, Yandex or the gateway; invitations are links")
	} else if cfg.SMTPURL != "" {
		fmt.Fprintln(w, "email code     mailed over SMTP")
	} else {
		fmt.Fprintln(w, "email code     written to the hub log (no HUB_SMTP_URL; accepted by HUB_MAIL_LOG=allow or plain http)")
	}
	fmt.Fprintf(w, "passkeys       %s (RP ID %s)\n", on(cfg.Passkey), cfg.RPID)
	fmt.Fprintf(w, "GitHub         %s\n", on(cfg.GitHubOn()))
	fmt.Fprintf(w, "Yandex ID      %s\n", on(cfg.YandexOn()))
	ids := make([]string, 0, len(cfg.OIDC))
	for _, p := range cfg.OIDC {
		ids = append(ids, p.ID)
	}
	if len(ids) == 0 {
		ids = append(ids, "none")
	}
	fmt.Fprintf(w, "OIDC           %s\n", strings.Join(ids, ", "))
	if cfg.SubdomainMode() {
		fmt.Fprintf(w, "runtime origin %s\n", runtimeMode(cfg))
	} else {
		fmt.Fprintf(w, "runtime origin path (a machine's page runs on the hub's origin: machines are trusted as much as the hub)\n")
	}
	fmt.Fprintf(w, "installation   %s\n", cfg.InstallationLine())
	printProblems(w, append(cfg.InstallationWarnings, cfg.Installation.Check(hubFacts(cfg))...))
	for _, warning := range cfg.Warnings {
		fmt.Fprintf(w, "WARNING        %s\n", warning)
	}
	if cfg.StorageS3() {
		fmt.Fprintf(w, "files          s3 %s/%s (HUB_STORAGE=s3)\n", cfg.S3.Endpoint, cfg.S3.Bucket)
	} else {
		fmt.Fprintf(w, "files          the data folder %s (HUB_STORAGE=s3 moves them to a bucket)\n", cfg.DataDir)
	}
	describeSites(w, cfg)
	describeStore(w, cfg)
	fmt.Fprintf(w, "SSH install    %s\n", on(cfg.SSH))
	fmt.Fprintf(w, "container      %s\n", on(cfg.ContainerImage != ""))
	fmt.Fprintf(w, "local machine  %s\n", on(cfg.LocalCodeFile != ""))
	fmt.Fprintf(w, "binaries       %s\n", cfg.DistDir)
}

// healthcheck asks the hub that listens on HUB_LISTEN (on this host) for /healthz. It needs no other setting, so a
// container's health check works with whatever the hub was given.
func healthcheck(ctx context.Context, lookup func(string) (string, bool), stdout, stderr io.Writer) int {
	listen := "0.0.0.0:8040"
	if v, ok := lookup("HUB_LISTEN"); ok && strings.TrimSpace(v) != "" {
		listen = strings.TrimSpace(v)
	}
	host, port, err := net.SplitHostPort(listen)
	if err != nil {
		fmt.Fprintln(stderr, "HUB_LISTEN:", err)
		return 2
	}
	if ip := net.ParseIP(host); host == "" || (ip != nil && ip.IsUnspecified()) {
		host = "127.0.0.1"
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+net.JoinHostPort(host, port)+"/healthz", nil)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 2
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		fmt.Fprintln(stderr, "healthz answered", res.Status)
		return 1
	}
	fmt.Fprintln(stdout, "ok")
	return 0
}

// describeSites says by which scheme published sites will be reached.
func describeSites(w io.Writer, cfg *config.Config) {
	files := "folder " + cfg.SitesDir
	if cfg.SitesS3.Endpoint != "" {
		files = "s3 " + cfg.SitesS3.Endpoint + "/" + cfg.SitesS3.Bucket
	}
	switch cfg.SitesMode() {
	case "subdomain":
		fmt.Fprintf(w, "sites          subdomain: <site>--<space>.%s, files in %s (the wildcard *.%s must reach the hub, with a certificate)\n", cfg.SitesDomain, files, cfg.SitesDomain)
	case "path":
		fmt.Fprintf(w, "sites          path: %s/sites/<site>--<space>/, static only, sandboxed without allow-same-origin, files in %s (set HARNESSLY_SITES_DOMAIN for an address per site)\n", cfg.PublicURL, files)
	default:
		if cfg.SitesOff {
			fmt.Fprintln(w, "sites          off (HARNESSLY_SITES=off)")
		} else {
			fmt.Fprintln(w, "sites          off (the cloud edition publishes sites only on a domain of their own: set HARNESSLY_SITES_DOMAIN)")
		}
	}
}
