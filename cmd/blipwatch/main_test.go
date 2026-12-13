package main

import (
	"bytes"
	"context"
	"fmt"
	"github.com/Tdude/blipwatch/internal/encounters"
	"github.com/Tdude/blipwatch/internal/feeds/digitraffic"
	"github.com/Tdude/blipwatch/internal/picture"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Tdude/blipwatch/internal/identity"
	"github.com/Tdude/blipwatch/internal/store"
	"github.com/Tdude/blipwatch/internal/web"
)

func env(values map[string]string) func(string) string {
	return func(name string) string { return values[name] }
}

func TestSettingsDefaultsAndRefusals(t *testing.T) {
	address, config, err := settings(env(nil))
	if err != nil || address != "127.0.0.1:8377" || config.Static == nil || config.Clock() <= 0 {
		t.Errorf("defaults: %q, %v", address, err)
	}
	if address, _, err := settings(env(map[string]string{"BLIPWATCH_HOST": "0.0.0.0", "BLIPWATCH_PORT": "9000"})); err != nil || address != "0.0.0.0:9000" {
		t.Errorf("set: %q, %v", address, err)
	}
	for _, bad := range []map[string]string{
		{"BLIPWATCH_PORT": "eighty"}, {"BLIPWATCH_PORT": "0"}, {"BLIPWATCH_PORT": "70000"},
		{"BLIPWATCH_PUBLIC_URL": "http://plain.example/"},
		{"BLIPWATCH_COOKIE_PATH": "/x; Domain=evil.example"}, {"BLIPWATCH_TRUSTED_PROXIES": "nginx"},
	} {
		if _, _, err := settings(env(bad)); err == nil {
			t.Errorf("%v was accepted", bad)
		}
	}
}

func TestUnknownCommandsAreRefused(t *testing.T) {
	if code := run([]string{"fly"}, env(nil)); code != 2 {
		t.Errorf("exit code %d, want 2", code)
	}
	if code := run([]string{"version"}, env(nil)); code != 0 {
		t.Errorf("version: exit code %d", code)
	}
}

func TestCookieSettings(t *testing.T) {
	if rules, err := cookieRules(env(nil)); err != nil || rules != (web.CookieRules{Secure: false, Path: "/"}) {
		t.Errorf("defaults: %+v %v", rules, err)
	}
	set := env(map[string]string{"BLIPWATCH_COOKIE_SECURE": "1", "BLIPWATCH_COOKIE_PATH": "/x/"})
	if rules, err := cookieRules(set); err != nil || rules != (web.CookieRules{Secure: true, Path: "/x/"}) {
		t.Errorf("set: %+v %v", rules, err)
	}
}

// tool runs "blipwatch user …" on a database file with a cheap password cost, as tests must.
type tool struct {
	t        *testing.T
	db       string
	env      map[string]string
	asked    int
	password string
	out, err bytes.Buffer
}

func (c *tool) run(args ...string) int {
	c.out.Reset()
	c.err.Reset()
	return runUser(append([]string{"--db", c.db}, args...), userTool{env: env(c.env), out: &c.out, errOut: &c.err,
		askPassword: func() (string, error) { c.asked++; return c.password, nil }, cost: identity.MinCost, now: time.Now})
}

func (c *tool) accounts() *identity.Accounts {
	c.t.Helper()
	db, err := store.Open(c.db)
	if err != nil {
		c.t.Fatal(err)
	}
	c.t.Cleanup(func() { db.Close() })
	accounts, err := identity.New(db, identity.MinCost)
	if err != nil {
		c.t.Fatal(err)
	}
	return accounts
}

func newTool(t *testing.T) *tool {
	return &tool{t: t, db: filepath.Join(t.TempDir(), "b.db"), password: "right-password-1"}
}

func TestUserCommandAddListRemove(t *testing.T) {
	c := newTool(t)
	file := filepath.Join(t.TempDir(), "secret.txt")
	if err := os.WriteFile(file, []byte("correct-horse-battery\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if c.run("add", "anna", "--admin", "--password-file", file) != 0 || c.run("add", "anna", "--password-file", file) != 1 {
		t.Errorf("adding: %s", c.err.String())
	}
	if c.run("list") != 0 || !strings.Contains(c.out.String(), "anna (admin)") {
		t.Errorf("list: %s", c.out.String())
	}
	if c.run("remove", "anna") != 0 || !strings.Contains(c.out.String(), "open again") || c.run("remove", "anna") != 1 {
		t.Errorf("remove: %s", c.out.String())
	}
	if c.run("list") != 0 || !strings.Contains(c.out.String(), "the page is open") {
		t.Errorf("an empty list: %s", c.out.String())
	}
	if c.run("fly") != 2 || c.run() != 2 || c.asked != 0 {
		t.Error("an unknown command was not refused")
	}
}

func TestUserCommandTakesCapitalsAndChecksTheNameBeforeAsking(t *testing.T) {
	c := newTool(t)
	if c.run("add", "Bad Name!") != 1 || c.asked != 0 || !strings.Contains(c.err.String(), "capitals are fine") {
		t.Errorf("a bad name: asked %d, said %q", c.asked, c.err.String())
	}
	if c.run("add", " Granny", "--admin") != 0 || !strings.Contains(c.out.String(), "account granny made (admin)") {
		t.Errorf("add: %s %s", c.out.String(), c.err.String())
	}
	if token, err := c.accounts().SignIn("granny", "right-password-1", 0); err != nil || token == "" {
		t.Errorf("the new account does not sign in: %v", err)
	}
	if c.run("remove", "GRANNY") != 0 {
		t.Errorf("remove: %s", c.err.String())
	}
}

func TestPasswdCommandChangesThePasswordAndSignsPeopleOut(t *testing.T) {
	c := newTool(t)
	c.password = "first-password-1"
	if c.run("passwd", "nobody") != 1 || c.asked != 0 || !strings.Contains(c.err.String(), "no account called nobody") {
		t.Errorf("passwd for nobody: asked %d, said %q", c.asked, c.err.String())
	}
	if c.run("add", "Anna") != 0 {
		t.Fatal(c.err.String())
	}
	accounts := c.accounts()
	token, _ := accounts.SignIn("anna", "first-password-1", 0)
	c.password = "second-password-2"
	if c.run("passwd", " ANNA") != 0 || !strings.Contains(c.out.String(), "signed out") {
		t.Errorf("passwd: %s %s", c.out.String(), c.err.String())
	}
	if user, _ := accounts.UserFor(token, 2); user != nil {
		t.Error("the old session survived")
	}
	if old, _ := accounts.SignIn("anna", "first-password-1", 3); old != "" {
		t.Error("the old password still works")
	}
	if fresh, _ := accounts.SignIn("anna", "second-password-2", 3); fresh == "" {
		t.Error("the new password does not work")
	}
}

func TestInviteCommandsPrintALinkListAndRevoke(t *testing.T) {
	c := newTool(t)
	c.env = map[string]string{"BLIPWATCH_PUBLIC_URL": "https://blips.example/"}
	if c.run("invite") != 0 {
		t.Fatal(c.err.String())
	}
	link := strings.TrimSpace(c.out.String())
	if !strings.HasPrefix(link, "https://blips.example/#invite=") {
		t.Fatalf("the link: %s", link)
	}
	invite := strings.SplitN(link, "=", 2)[1]
	accounts := c.accounts()
	if open, _ := accounts.InviteOpen(invite, seconds(time.Now())); !open {
		t.Error("the printed invite does not work")
	}
	if c.run("invites") != 0 || !strings.Contains(c.out.String(), "made by the command line") || strings.Contains(c.out.String(), invite) {
		t.Errorf("invites: %s", c.out.String())
	}
	if c.run("invites", "--revoke-all") != 0 || !strings.Contains(c.out.String(), "1 unused invite(s) revoked") {
		t.Errorf("revoke: %s", c.out.String())
	}
	if open, _ := accounts.InviteOpen(invite, seconds(time.Now())); open {
		t.Error("a revoked invite still works")
	}
	if c.run("invites") != 0 || !strings.Contains(c.out.String(), "no unused invites") {
		t.Errorf("invites after revoking: %s", c.out.String())
	}
}

func TestTheJobsRunUntilToldToStopAndEndedEncountersAreKept(t *testing.T) {
	working, finish := context.WithCancel(context.Background())
	var jobs sync.WaitGroup
	ran := make(chan struct{}, 100)
	every(working, &jobs, time.Millisecond, func() { ran <- struct{}{} })
	<-ran
	<-ran
	finish()
	jobs.Wait() // returns only when the job has stopped

	db, err := store.Open(store.Memory)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	p, events := picture.New(false), encounters.NewEvents(db)
	tracker := encounters.NewTracker(func(lat, lon float64) float64 { return 10 })
	for _, mmsi := range []string{"1", "2"} {
		digitraffic.Apply(p, "vessels-v2/"+mmsi+"/metadata", []byte(`{"name": "S`+mmsi+`", "type": 70}`), nil)
	}
	for when := 0; when <= 660; when += 60 {
		for mmsi, lat := range map[string]string{"1": "60.0", "2": "60.002"} {
			digitraffic.Apply(p, "vessels-v2/"+mmsi+"/location", fmt.Appendf(nil, `{"lat": %s, "lon": 25, "sog": 1, "time": %d}`, lat, when), nil)
		}
		checkEncounters(p, tracker, events, float64(when))
	}
	digitraffic.Apply(p, "vessels-v2/2/location", []byte(`{"lat": 60.5, "lon": 25, "sog": 20, "time": 700}`), nil) // it sails off
	checkEncounters(p, tracker, events, 660+encounters.GraceSeconds+1)
	if kept, err := events.Recent(encounters.RecentShown); err != nil || len(kept) != 1 || kept[0].Minutes != 11 {
		t.Errorf("kept: %+v %v", kept, err)
	}
}

func TestHealthAsksTheServerOnThisMachine(t *testing.T) {
	status := http.StatusOK
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/about" {
			t.Errorf("asked for %s", r.URL.Path)
		}
		w.WriteHeader(status)
	}))
	defer server.Close()
	_, port, _ := net.SplitHostPort(server.Listener.Addr().String())
	there := env(map[string]string{"BLIPWATCH_PORT": port})
	if err := health(there, nil); err != nil {
		t.Errorf("a running server: %v", err)
	}
	status = http.StatusInternalServerError
	if err := health(there, nil); err == nil {
		t.Error("a broken server passed")
	}
	server.Close()
	if err := health(there, nil); err == nil {
		t.Error("no server passed")
	}
	if health(env(map[string]string{"BLIPWATCH_PORT": "many"}), nil) == nil || run([]string{"health"}, there) != 1 {
		t.Error("a bad port or a dead server was not reported")
	}
}
