package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/sweeney/common/mqttpub"
	"github.com/sweeney/common/mqttpub/mqttpubtest"
	"github.com/sweeney/common/wire/washhouse"

	"github.com/sweeney/washhouse/internal/influx"
)

func TestVersionFlagPrintsVersion(t *testing.T) {
	var out, errOut bytes.Buffer
	if code := realMain([]string{"-version"}, &out, &errOut); code != 0 {
		t.Fatalf("exit %d, stderr %q", code, errOut.String())
	}
	if got := strings.TrimSpace(out.String()); got != "washhouse "+version {
		t.Errorf("got %q", got)
	}
}

func TestUnknownFlagIsAnError(t *testing.T) {
	var out, errOut bytes.Buffer
	if code := realMain([]string{"-nope"}, &out, &errOut); code != 2 {
		t.Errorf("exit %d, want 2", code)
	}
}

func TestMissingConfigIsAnError(t *testing.T) {
	var out, errOut bytes.Buffer
	if code := realMain([]string{"-config", filepath.Join(t.TempDir(), "nope.yaml")}, &out, &errOut); code != 1 {
		t.Errorf("exit %d, want 1", code)
	}
}

// writeConfig writes the example local config pointed at cs, with a
// client secret file.
func writeConfig(t *testing.T, cs *configService) string {
	t.Helper()
	s := readLocalExample(t)
	secret := filepath.Join(t.TempDir(), "client-secret")
	if err := os.WriteFile(secret, []byte("s3cret\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	token := filepath.Join(t.TempDir(), "influx-token")
	if err := os.WriteFile(token, []byte("tok\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for from, to := range map[string]string{"https://config.example": cs.URL, "https://id.example": cs.URL,
		"/etc/washhouse/client-secret": secret, "/etc/washhouse/influx-token": token} {
		if !strings.Contains(s, from) {
			t.Fatalf("%q isn't in the example", from)
		}
		s = strings.Replace(s, from, to, 1)
	}
	p := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(p, []byte(s), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

// -check-config checks the local config and fetches the namespace.
func TestCheckConfig(t *testing.T) {
	cs := newConfigService(t)
	var out, errOut bytes.Buffer
	if code := realMain([]string{"-config", writeConfig(t, cs), "-check-config"}, &out, &errOut); code != 0 {
		t.Fatalf("exit %d, stderr %q", code, errOut.String())
	}
	for _, want := range []string{": ok: 2 tanks (hot_water_cylinder_left, hot_water_cylinder_right), meter hot_water_meter",
		"reading water/hot/tanktemp and energy/boiler/sensor", "publishing to water/hot on tcp://broker.example:1883",
		"behaviour from washhouse_behaviour on " + cs.URL, "history to washhouse on http://localhost:8086 as site home"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("%q isn't in %q", want, out.String())
		}
	}
}

func TestCheckConfigRefusesABadNamespace(t *testing.T) {
	cs := newConfigService(t)
	cs.set(`{"colour":"blue"}`, http.StatusOK)
	var out, errOut bytes.Buffer
	if code := realMain([]string{"-config", writeConfig(t, cs), "-check-config"}, &out, &errOut); code != 1 || !strings.Contains(errOut.String(), "colour") {
		t.Errorf("exit %d, stderr %q", code, errOut.String())
	}
}

// -check-config reads the Influx token, as a start would.
func TestCheckConfigRefusesAMissingInfluxToken(t *testing.T) {
	cs := newConfigService(t)
	p := writeConfig(t, cs)
	b, _ := os.ReadFile(p)
	b = regexp.MustCompile(`token_file: \S+`).ReplaceAll(b, []byte("token_file: /nonexistent/influx-token"))
	if err := os.WriteFile(p, b, 0o600); err != nil {
		t.Fatal(err)
	}
	var out, errOut bytes.Buffer
	if code := realMain([]string{"-config", p, "-check-config"}, &out, &errOut); code != 1 || !strings.Contains(errOut.String(), "influx.token_file") {
		t.Errorf("exit %d, stderr %q", code, errOut.String())
	}
}

// washhouse never starts without its behaviour: systemd restarts it until
// the config service answers.
func TestBootRefusesWithoutTheNamespace(t *testing.T) {
	cs := newConfigService(t)
	cs.set("", http.StatusServiceUnavailable)
	var out, errOut bytes.Buffer
	if code := realMain([]string{"-config", writeConfig(t, cs)}, &out, &errOut); code != 1 || !strings.Contains(errOut.String(), "refusing to start") {
		t.Errorf("exit %d, stderr %q", code, errOut.String())
	}
}

// -check-behaviour checks a document before it is written to the
// namespace, with no config service and no local config.
func TestCheckBehaviour(t *testing.T) {
	var out, errOut bytes.Buffer
	if code := realMain([]string{"-check-behaviour", behaviourExample}, &out, &errOut); code != 0 {
		t.Fatalf("exit %d, stderr %q", code, errOut.String())
	}
	if want := behaviourExample + ": ok: 2 tanks (hot_water_cylinder_left, hot_water_cylinder_right), meter hot_water_meter, room house/state/devices/climate_groundfloor_boiler-room\n"; out.String() != want {
		t.Errorf("got  %q\nwant %q", out.String(), want)
	}
	bad := filepath.Join(t.TempDir(), "behaviour.json")
	if err := os.WriteFile(bad, []byte(`{"colour":"blue"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if code := realMain([]string{"-check-behaviour", bad}, &out, &errOut); code != 1 || !strings.Contains(errOut.String(), "colour") {
		t.Errorf("exit %d, stderr %q", code, errOut.String())
	}
}

// conn is the fake broker connection: mqttpubtest.Fake, plus Connect and
// Reconnected, refusing a Subscribe after Connect as MQTTPublisher does.
type conn struct {
	*mqttpubtest.Fake
	mu          sync.Mutex
	connected   bool
	reconnected chan struct{}
}

func (c *conn) Connect(context.Context) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.connected = true
	return nil
}

func (c *conn) Subscribe(filter string, qos byte, onMsg func(mqttpub.Received), onLost func()) error {
	c.mu.Lock()
	connected := c.connected
	c.mu.Unlock()
	if connected {
		return errors.New("Subscribe after Connect")
	}
	return c.Fake.Subscribe(filter, qos, onMsg, onLost)
}

func (c *conn) Reconnected() <-chan struct{} { return c.reconnected }

func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(time.Millisecond)
	}
}

func statuses(f *mqttpubtest.Fake) []washhouse.Status {
	var out []washhouse.Status
	for _, m := range f.All("water/hot/status") {
		s, err := washhouse.DecodeStatus([]byte(m.Payload))
		if err == nil {
			out = append(out, s)
		}
	}
	return out
}

// run end to end with every outside thing faked: STARTUP, ready once
// connected, inputs published, a HEARTBEAT on reconnect, /healthz, and
// SHUTDOWN last on a signal.
func TestRun(t *testing.T) {
	s, _, _ := newTestService(t, "water/hot")
	cs := newConfigService(t)
	r, err := newRemote(localFor(t, cs), "abc1234")
	if err != nil {
		t.Fatal(err)
	}
	logs := &syncBuffer{}
	s.log = log.New(logs, "", 0)
	c := &conn{Fake: &mqttpubtest.Fake{}, reconnected: make(chan struct{}, 1)}
	s.out = c
	s.wall = time.Now
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	sig := make(chan os.Signal, 1)
	tick := make(chan time.Time)
	done := make(chan error, 1)
	fi := newFakeInflux()
	sink := newInfluxSink(fi, nil, influx.Mapper{Base: "water/hot", Site: "home"}, time.Now)
	go func() {
		done <- run(context.Background(), s, deps{Conn: c, Wall: time.Now, Listener: ln, Signals: sig, Tick: tick,
			HeartbeatTick: make(chan time.Time), Logger: log.New(logs, "", 0), Version: "abc1234", Remote: r,
			Auth: tokenGate, Influx: sink})
	}()

	waitFor(t, "STARTUP", func() bool { return len(statuses(c.Fake)) >= 1 })
	if st := statuses(c.Fake)[0]; st.Event != washhouse.StatusStartup || st.Version != "abc1234" {
		t.Errorf("first status %+v", st)
	}
	if len(c.Subscriptions()) != 6 {
		t.Errorf("subscriptions %v", c.Subscriptions())
	}
	tick <- time.Now() // the first unit of work is immediate; this is the second
	waitFor(t, "the ready HEARTBEAT", func() bool {
		ss := statuses(c.Fake)
		return len(ss) >= 2 && ss[len(ss)-1].Event == washhouse.StatusHeartbeat && ss[len(ss)-1].Ready
	})

	// A boiler heartbeat, delivered as paho would, dated now.
	now := time.Now().UTC().Format(time.RFC3339)
	c.Deliver("energy/boiler/sensor/system", []byte(`{"status":{"event":"HEARTBEAT","ch":"OFF","hw":"ON","ready":true,"timestamp":"`+now+`"}}`), true)
	waitFor(t, "the state", func() bool { _, ok := c.Find("water/hot/state"); return ok })
	if m, _ := c.Find("water/hot/state"); !strings.Contains(m.Payload, `"boiler":{"hw":true,"ch":false}`) {
		t.Errorf("state %s", m.Payload)
	}
	// tanktemp's meter, dated now: /healthz is ok only once tanktemp is heard.
	for _, l := range readLines(t, showerFixture) {
		if l.topic == "water/hot/tanktemp/meter" {
			p := regexp.MustCompile(`"timestamp":"[^"]*"`).ReplaceAllString(string(l.payload), `"timestamp":"`+now+`"`)
			c.Deliver(l.topic, []byte(p), true)
			break
		}
	}
	waitFor(t, "the meter", func() bool { return s.health().received == 2 })

	n := len(statuses(c.Fake))
	c.reconnected <- struct{}{}
	waitFor(t, "the reconnect HEARTBEAT", func() bool { return len(statuses(c.Fake)) > n })

	healthz := func() string {
		resp, err := http.Get("http://" + ln.Addr().String() + "/healthz")
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(resp.Body)
		return string(body)
	}
	body := healthz()

	// The API, behind auth: the state as published.
	api := func(token string) (int, string) {
		req, _ := http.NewRequest(http.MethodGet, "http://"+ln.Addr().String()+"/api/v1/state", nil)
		if token != "" {
			req.Header.Set("Authorization", token)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(b)
	}
	if code, _ := api(""); code != http.StatusUnauthorized {
		t.Errorf("/api/v1/state without a token: %d", code)
	}
	if code, b := api("ok"); code != http.StatusOK || !strings.Contains(b, `"schema":"net.swee.washhouse.state.v1"`) {
		t.Errorf("/api/v1/state: %d %s", code, b)
	}
	for _, want := range []string{`"status": "ok"`, `"version": "abc1234"`, `"mqtt_connected": true`, `"ready": true`, `"received": 2`,
		`"influx": {`, `"dropped": 0`} {
		if !strings.Contains(body, want) {
			t.Errorf("%s isn't in /healthz:\n%s", want, body)
		}
	}

	sig <- syscall.SIGTERM
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("run didn't return")
	}
	ss := statuses(c.Fake)
	last := ss[len(ss)-1]
	if last.Event != washhouse.StatusShutdown || last.Online || last.Reason == nil || *last.Reason != "SIGTERM" {
		t.Errorf("last status %+v", last)
	}
	if !c.Closed {
		t.Error("the connection wasn't closed")
	}
	// The state's history: its last row, held for its final content, is
	// written at shutdown.
	hist := false
	for _, l := range fi.delivered() {
		hist = hist || strings.HasPrefix(l, "hot_water_system,site=home ") && strings.Contains(l, "boiler_hw=1i")
	}
	if !hist {
		t.Errorf("no state row in Influx: %q", fi.delivered())
	}
	if fi.flushed != 1 {
		t.Errorf("Influx flushed %d times at shutdown", fi.flushed)
	}
}

type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.String()
}

// tokenGate is a fake auth middleware: only "Authorization: ok" gets in.
func tokenGate(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "ok" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// withRoom is the example behaviour document with its room topic set to
// topic.
func withRoom(t *testing.T, topic string) []byte {
	t.Helper()
	b, err := os.ReadFile(behaviourExample)
	if err != nil {
		t.Fatal(err)
	}
	re := regexp.MustCompile(`"room_temperature_topic": "[^"]*"`)
	if !re.Match(b) {
		t.Fatal("no room_temperature_topic in the example")
	}
	q, _ := json.Marshal(topic)
	return re.ReplaceAll(b, append([]byte(`"room_temperature_topic": `), q...))
}

// -check-behaviour refuses every room topic a start refuses: the only way
// to apply a document is check, write, restart, so one the check passes
// must start.
func TestCheckBehaviourRefusesABadRoomTopic(t *testing.T) {
	for _, topic := range []string{"house/#", "house/+/temp", "/house/temp", "house/temp/"} {
		p := filepath.Join(t.TempDir(), "behaviour.json")
		if err := os.WriteFile(p, withRoom(t, topic), 0o600); err != nil {
			t.Fatal(err)
		}
		var out, errOut bytes.Buffer
		if code := realMain([]string{"-check-behaviour", p}, &out, &errOut); code != 1 || !strings.Contains(errOut.String(), "room topic") {
			t.Errorf("%s: exit %d, stdout %q, stderr %q", topic, code, out.String(), errOut.String())
		}
	}
}

// -check-config also refuses a room topic that would read washhouse's own
// messages, which needs the local config's base topic.
func TestCheckConfigRefusesARoomTopicReadingOwnTopics(t *testing.T) {
	cs := newConfigService(t)
	cs.set(string(withRoom(t, "water/hot/state")), http.StatusOK)
	var out, errOut bytes.Buffer
	if code := realMain([]string{"-config", writeConfig(t, cs), "-check-config"}, &out, &errOut); code != 1 || !strings.Contains(errOut.String(), "washhouse's own") {
		t.Errorf("exit %d, stdout %q, stderr %q", code, out.String(), errOut.String())
	}
}
