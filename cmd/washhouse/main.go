// Command washhouse turns tanktemp's probe and meter messages, and the
// boiler programmer's, into hot water state and draw events on MQTT
// (docs/WIRE.md), with /healthz over HTTP.
//
//	washhouse -config /etc/washhouse/config.yaml
//	washhouse -config /etc/washhouse/config.yaml -check-config
//	washhouse -check-behaviour behaviour.json
//	washhouse -version
//
// The local config (deploy/config.example.yaml) says how to reach the
// broker and where things are on it; the behaviour document
// (testdata/behaviour.example.json) says everything else. That is the
// config service's namespace: washhouse refuses to start without it, and
// SIGHUP fetches it again, keeping the running one if it is refused.
//
// This file only wires things together: the loop is service.go, the logic
// is in internal/, and run is tested with every outside dependency faked.
package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"log"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/sweeney/common/health"
	"github.com/sweeney/common/lifecycle"
	"github.com/sweeney/common/mqttpub"
	"github.com/sweeney/common/mqttpub/retry"
	"github.com/sweeney/common/web/apiauth"
	webserve "github.com/sweeney/common/web/serve"
	"github.com/sweeney/common/wire/washhouse"
	"github.com/sweeney/identity/common/auth"
	"github.com/sweeney/washhouse/internal/engine"
	"github.com/sweeney/washhouse/internal/httpapi"
)

// version is stamped at build time with -ldflags "-X main.version=<commit>".
var version = "dev"

const (
	// connectWait is how long startup waits for the broker before running
	// anyway, so STARTUP normally reaches it, while /healthz answers even
	// when the broker is down.
	connectWait = 10 * time.Second
	// tickEvery is how often the loop checks for a silence (service.tick).
	tickEvery = 5 * time.Second
	// bootWait bounds the first fetch of the behaviour namespace.
	bootWait = 30 * time.Second
)

func main() { os.Exit(realMain(os.Args[1:], os.Stdout, os.Stderr)) }

func realMain(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("washhouse", flag.ContinueOnError)
	fs.SetOutput(stderr)
	path := fs.String("config", "/etc/washhouse/config.yaml", "the local config file")
	check := fs.Bool("check-config", false, "check the config and fetch the behaviour namespace, then exit")
	checkBehaviour := fs.String("check-behaviour", "", "check a behaviour document `file` (before writing it to the namespace), then exit")
	showVersion := fs.Bool("version", false, "print the version and exit")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *showVersion {
		fmt.Fprintf(stdout, "washhouse %s\n", version)
		return 0
	}
	if *checkBehaviour != "" {
		b, err := os.ReadFile(*checkBehaviour)
		if err == nil {
			var d document
			if d, err = parseDocument(b); err == nil {
				fmt.Fprintf(stdout, "%s: ok: %s, room %s\n", *checkBehaviour, describe(d), d.bc.RoomTemperatureTopic)
				return 0
			}
		}
		fmt.Fprintf(stderr, "washhouse: %s: %v\n", *checkBehaviour, err)
		return 1
	}
	// SIGHUP's default is to exit: catch it before anything can take time.
	var hup chan os.Signal
	if !*check {
		hup = make(chan os.Signal, 1)
		signal.Notify(hup, syscall.SIGHUP)
	}
	lc, err := readConfig(*path)
	if err != nil {
		fmt.Fprintf(stderr, "washhouse: %v\n", err)
		return 1
	}
	r, err := newRemote(lc, version)
	if err != nil {
		fmt.Fprintf(stderr, "washhouse: %v\n", err)
		return 1
	}
	// Longer than a reload's wait: right after a host reboot, identity and
	// the config service may be up but slow.
	ctx, cancel := context.WithTimeout(context.Background(), bootWait)
	d, err := r.fetch(ctx)
	cancel()
	if err != nil {
		fmt.Fprintf(stderr, "washhouse: the behaviour namespace from %s: %v; refusing to start without it\n", r.base, err)
		return 1
	}
	var hist *influxSink
	if lc.Influx != (influxConfig{}) {
		if hist, err = dialInflux(lc.Influx, lc.Site.ID, lc.MQTT.BaseTopic, time.Now); err != nil {
			fmt.Fprintf(stderr, "washhouse: %v\n", err)
			return 1
		}
	}
	if *check {
		history := "no history"
		if hist != nil {
			history = fmt.Sprintf("history to %s on %s as site %s", lc.Influx.Bucket, lc.Influx.URL, lc.Site.ID)
		}
		fmt.Fprintf(stdout, "%s: ok: %s, reading %s and %s, publishing to %s on %s, behaviour from %s on %s, %s\n",
			*path, describe(d), lc.MQTT.TanktempTopic, lc.MQTT.BoilerTopic, lc.MQTT.BaseTopic, lc.MQTT.Broker, r.ns, r.base, history)
		hist.shutdown(time.Second)
		return 0
	}
	if err := serve(lc, r, d, hup, hist); err != nil {
		fmt.Fprintf(stderr, "washhouse: %v\n", err)
		return 1
	}
	return 0
}

func describe(d document) string {
	var ids []string
	for _, t := range d.ec.Tanks {
		ids = append(ids, t.DeviceID)
	}
	return fmt.Sprintf("%d tanks (%s), meter %s", len(ids), strings.Join(ids, ", "), d.ec.Meter.DeviceID)
}

// readConfig reads the local config.
func readConfig(path string) (localConfig, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return localConfig{}, err
	}
	lc, err := loadLocal(b)
	if err != nil {
		return localConfig{}, fmt.Errorf("%s: %w", path, err)
	}
	return lc, nil
}

// serve builds the real dependencies and runs.
func serve(lc localConfig, r *remote, d document, hup <-chan os.Signal, hist *influxSink) error {
	logger := log.New(os.Stderr, "", 0) // journald adds timestamps
	id := lc.MQTT.ClientID
	if id == "" {
		host, _ := os.Hostname()
		id = "washhouse-" + host
	}
	password := ""
	if lc.MQTT.PasswordFile != "" {
		b, err := os.ReadFile(lc.MQTT.PasswordFile)
		if err != nil {
			return fmt.Errorf("mqtt password file: %w", err)
		}
		password = strings.TrimSpace(string(b))
	}
	pub, err := mqttpub.NewMQTTPublisher(mqttpub.Options{Broker: lc.MQTT.Broker, ClientID: id,
		Username: lc.MQTT.Username, Password: password, WillQOS: 1},
		washhouse.StatusTopic(lc.MQTT.BaseTopic), string(washhouse.LWT()))
	if err != nil {
		return err
	}
	s, err := newService(lc, d, pub, time.Now, logger)
	if err != nil {
		return err
	}
	mw, err := newAuth(lc, slog.New(slog.NewTextHandler(os.Stderr, nil)))
	if err != nil {
		return err
	}
	ln, err := net.Listen("tcp", lc.HTTP.Listen)
	if err != nil {
		return fmt.Errorf("http: %w", err)
	}
	return run(context.Background(), s, deps{Conn: pub, Wall: time.Now, Listener: ln, Logger: logger,
		Version: version, Heartbeat: time.Duration(lc.Heartbeat), Broker: lc.MQTT.Broker, ClientID: id,
		Remote: r, Reload: hup, Auth: mw, PublicURL: lc.HTTP.PublicURL, Influx: hist})
}

// newAuth is the API's middleware: a token identity signed, a user's
// (active) or a service's, with the audience checked as configured.
func newAuth(lc localConfig, logger *slog.Logger) (func(http.Handler) http.Handler, error) {
	vc := auth.JWKSVerifierConfig{IssuerURL: lc.Identity.BaseURL, Issuer: lc.Identity.BaseURL, Logger: logger}
	switch lc.HTTP.Audience {
	case audienceOff:
	case audienceWarn:
		vc.RequiredAudience, vc.RequiredAudienceWarnOnly = audience, true
	case audienceEnforce:
		vc.RequiredAudience = audience
	default:
		return nil, fmt.Errorf("http.audience %q", lc.HTTP.Audience)
	}
	v, err := auth.NewJWKSVerifier(vc)
	if err != nil {
		return nil, err
	}
	return apiauth.New(apiauth.Config[*auth.TokenClaims, *auth.ServiceTokenClaims]{
		Verifier: v,
		UserOK: func(c *auth.TokenClaims) error {
			if !c.IsActive {
				return &apiauth.Refusal{Status: http.StatusUnauthorized, Code: "invalid_token", Description: "user account is not active"}
			}
			return nil
		},
		ServiceOK:       apiauth.AnyService[*auth.ServiceTokenClaims],
		KeysUnavailable: auth.ErrKeysUnavailable,
		TokenExpired:    auth.ErrTokenExpired,
	})
}

// audience is the aud a token names to read washhouse (http.audience).
const audience = "washhouse"

// connection is what run needs from MQTT: MQTTPublisher, faked in tests.
type connection interface {
	mqttpub.Publisher
	mqttpub.Subscriber
	Connect(context.Context) error
	Connected() bool
	Reconnected() <-chan struct{}
}

// deps is everything run takes from outside. Tests fake all of it.
type deps struct {
	Conn     connection
	Wall     func() time.Time
	Listener net.Listener // nil: no HTTP
	Logger   *log.Logger
	Version  string

	Heartbeat        time.Duration    // when HeartbeatTick is nil
	Tick             <-chan time.Time // nil: every tickEvery
	HeartbeatTick    <-chan time.Time
	Signals          <-chan os.Signal // nil: SIGINT and SIGTERM
	Broker, ClientID string           // for the log

	Remote *remote          // the behaviour namespace; nil: none
	Reload <-chan os.Signal // each a SIGHUP: fetch Remote again

	Auth      func(http.Handler) http.Handler // the API's; nil: no API (tests)
	PublicURL string

	Influx *influxSink // the history; nil: none
}

// run is washhouse: subscribe, connect, then the loop under lifecycle
// until a signal; SHUTDOWN is the last status.
func run(ctx context.Context, s *service, d deps) error {
	s.version, s.start, s.remote, s.hist = d.Version, d.Wall(), d.Remote, d.Influx
	// Deferred first, so it runs last: once the loop has stopped writing.
	defer s.hist.shutdown(influxWait)
	if err := s.subscribe(d.Conn); err != nil {
		return err
	}
	defer d.Conn.Close()

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	connected := make(chan struct{})
	go func() {
		_, err := retry.Connect(ctx, "MQTT broker "+d.Broker, mqttpub.DefaultTuning().Reconnect,
			func() error { return d.Conn.Connect(ctx) }, retry.Sleep)
		if err == nil {
			d.Logger.Printf("connected to %s as %s", d.Broker, d.ClientID)
			close(connected)
		}
	}()
	select {
	case <-connected:
	case <-time.After(connectWait):
		d.Logger.Printf("MQTT not connected after %v; running anyway", connectWait)
	}

	if d.Listener != nil {
		hz := health.Handler(func() health.Report { return s.report(d.Conn.Connected(), d.Wall()) })
		var h http.Handler
		if d.Auth == nil {
			mux := http.NewServeMux()
			mux.Handle("GET /healthz", hz)
			h = mux
		} else {
			var err error
			if h, err = httpapi.New(httpapi.Config{Snapshot: s.rec.Snapshot, Health: hz, Auth: d.Auth, PublicURL: d.PublicURL}); err != nil {
				return err
			}
		}
		httpCtx, stopHTTP := context.WithCancel(context.Background())
		httpDone := make(chan struct{})
		go func() {
			defer close(httpDone)
			if err := webserve.Run(httpCtx, d.Listener, h); err != nil {
				d.Logger.Printf("http: %v", err)
			}
		}()
		defer func() { stopHTTP(); <-httpDone }()
	}

	// The loop starts with the first unit of work, after STARTUP, so no
	// state goes out before it; messages queue until then.
	loopCtx, stopLoop := context.WithCancel(context.Background())
	var once sync.Once
	var loopDone sync.WaitGroup
	defer func() { stopLoop(); loopDone.Wait() }()
	if d.Remote != nil && d.Reload != nil {
		loopDone.Add(1)
		go func() {
			defer loopDone.Done()
			for {
				select {
				case <-loopCtx.Done():
					return
				case <-d.Reload:
					s.reloadFrom(loopCtx, d.Remote)
				}
			}
		}()
	}

	err := lifecycle.Run(ctx, lifecycle.Config{
		Work: func(wctx context.Context, _ time.Time) error {
			once.Do(func() {
				loopDone.Add(1)
				go func() { defer loopDone.Done(); s.loop(loopCtx, d.Conn.Reconnected()) }()
			})
			if d.Conn.Connected() {
				s.ready.Store(true) // subscribed: the subscriptions are made on connect
			}
			s.requestTick(wctx)
			return nil
		},
		Ready:         s.ready.Load,
		Emit:          s.emit,
		Interval:      tickEvery,
		Heartbeat:     d.Heartbeat,
		Immediate:     true,
		Now:           d.Wall,
		Tick:          d.Tick,
		HeartbeatTick: d.HeartbeatTick,
		Signals:       d.Signals,
		Logger:        d.Logger,
	})
	return err
}

// namespaceStatus is a namespace on /healthz: remoteconfig's Status, and
// how long ago (seconds), as statehouse shows it.
type namespaceStatus struct {
	OK         bool      `json:"ok"`
	FetchedAt  time.Time `json:"fetched_at"`
	FetchedAgo int       `json:"fetched_ago"`
	Error      string    `json:"error,omitempty"`
}

// report is /healthz: starting until the first input, degraded while the
// broker is unreachable, while inputs are being dropped, or while tanktemp
// is silent (no synced sweep or meter message; the room and the
// programmer don't count); ok otherwise.
func (s *service) report(connected bool, now time.Time) health.Report {
	h := s.health()
	r := health.Report{Status: health.StatusOK, Version: s.version, Start: s.start, Now: now}
	var why []string
	switch {
	case !connected:
		why = append(why, "MQTT not connected")
	case h.lastReceived.IsZero():
		r.Status = health.StatusStarting
	case h.lastTanktemp.IsZero():
		why = append(why, "no tanktemp input yet")
	case now.Sub(h.lastTanktemp) > s.silence():
		why = append(why, fmt.Sprintf("no tanktemp input for %v", now.Sub(h.lastTanktemp).Round(time.Second)))
	}
	if h.dropped > 0 {
		why = append(why, fmt.Sprintf("%d inputs dropped", h.dropped))
	}
	why = append(why, lostTanks(h.tanks, h.eventAt)...)
	var namespaces map[string]namespaceStatus
	if s.remote != nil {
		namespaces = map[string]namespaceStatus{}
		for ns, st := range s.remote.tracker.Statuses() {
			namespaces[ns] = namespaceStatus{OK: st.OK, FetchedAt: st.FetchedAt.UTC(),
				FetchedAgo: int(now.Sub(st.FetchedAt) / time.Second), Error: st.Error}
		}
		if st := s.remote.status(); !st.OK && !st.FetchedAt.IsZero() {
			why = append(why, "the last behaviour fetch failed or was refused (running the last good): "+st.Error)
		}
	}
	if len(why) > 0 {
		r.Status, r.Detail = health.StatusDegraded, strings.Join(why, "; ")
	}
	var eventAt, lastAt, lastTT *string
	s.mu.Lock()
	appliedAt := s.appliedAt
	s.mu.Unlock()
	var applied *string
	if !appliedAt.IsZero() {
		x := appliedAt.UTC().Format(time.RFC3339)
		applied = &x
	}
	if !h.lastTanktemp.IsZero() {
		x := h.lastTanktemp.UTC().Format(time.RFC3339)
		lastTT = &x
	}
	if !h.eventAt.IsZero() {
		x := h.eventAt.UTC().Format(time.RFC3339Nano)
		eventAt = &x
	}
	if !h.lastReceived.IsZero() {
		x := h.lastReceived.UTC().Format(time.RFC3339)
		lastAt = &x
	}
	r.Fields = []health.Field{
		{Key: "mqtt_connected", Value: connected},
		{Key: "ready", Value: s.ready.Load()},
		{Key: "event_time", Value: eventAt},
		{Key: "last_input_at", Value: lastAt},
		{Key: "last_tanktemp_at", Value: lastTT},
		{Key: "inputs", Value: map[string]int{"received": h.received, "refused": h.refused,
			"decode_errors": h.decodeErrors, "feed_errors": h.feedErrors, "dropped": h.dropped}},
		{Key: "published", Value: h.published},
		{Key: "publish_errors", Value: h.publishErrors},
		{Key: "remote_config", Value: namespaces},
		{Key: "behaviour_applied_at", Value: applied},
		{Key: "influx", Value: s.hist.report()},
		{Key: "tanks", Value: healthTanks(h.tanks)},
	}
	return r
}

// lostTanks is a degraded reason for each lost cylinder (blind for
// tank_fault_after): which, since when, for how long in event time, and
// why. Cylinders lost because tanktemp is offline are one reason, not one
// each.
func lostTanks(tanks []engine.TankState, at time.Time) []string {
	var out, offline []string
	for _, t := range tanks {
		if t.LostSince == nil {
			continue
		}
		since := t.LostSince.UTC().Format(time.RFC3339)
		var why string
		switch f := t.Fault; {
		case t.StoredKWh != nil:
			why = " (being read again; restored after tank_restore_after)"
		case f != nil && f.Reason == engine.FaultTanktempOffline:
			offline = append(offline, t.DeviceID)
			continue
		case f != nil:
			why = fmt.Sprintf(" (%s%s)", f.Reason, errorsText(f.Errors))
		}
		out = append(out, fmt.Sprintf("%s: blind since %s, for %v%s", t.DeviceID, since, at.Sub(*t.LostSince).Round(time.Second), why))
	}
	if len(offline) > 0 {
		out = append(out, fmt.Sprintf("tanktemp offline: %s blind", strings.Join(offline, ", ")))
	}
	return out
}

// healthTank is one cylinder on /healthz.
type healthTank struct {
	DeviceID    string       `json:"device_id"`
	SweepAt     *time.Time   `json:"sweep_at"`
	ProbesOK    *int         `json:"probes_ok"`
	ProbesTotal *int         `json:"probes_total"`
	Fault       *healthFault `json:"fault"`
	LostSince   *time.Time   `json:"lost_since"`
}

// healthFault is a cylinder's fault on /healthz, as on the wire.
type healthFault struct {
	Since  time.Time      `json:"since"`
	Reason string         `json:"reason"`
	Errors map[string]int `json:"errors"`
	LostAt *time.Time     `json:"lost_at"`
}

func healthTanks(tanks []engine.TankState) []healthTank {
	out := []healthTank{}
	for _, t := range tanks {
		h := healthTank{DeviceID: t.DeviceID, SweepAt: t.At, ProbesOK: t.ProbesOK, ProbesTotal: t.ProbesTotal, LostSince: t.LostSince}
		if f := t.Fault; f != nil {
			h.Fault = &healthFault{Since: f.Since.UTC(), Reason: string(f.Reason), Errors: f.Errors, LostAt: f.LostAt}
		}
		out = append(out, h)
	}
	return out
}
