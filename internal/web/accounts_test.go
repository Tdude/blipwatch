package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/Tdude/blipwatch/internal/feeds/digitraffic"
	"github.com/Tdude/blipwatch/internal/identity"
	"github.com/Tdude/blipwatch/internal/picture"
	"github.com/Tdude/blipwatch/internal/rules"
)

const secret = "correct-horse-battery" // a made-up test value

// browser is one visitor: it keeps the cookies it is given, as a browser would.
type browser struct {
	t       *testing.T
	site    http.Handler
	cookies map[string]string
	from    string // the address requests come from
}

func visit(t *testing.T, site http.Handler) *browser {
	return &browser{t: t, site: site, cookies: map[string]string{}, from: "192.0.2.1:1234"}
}

// send makes a request. kind is the content type; "json" is short for application/json.
func (b *browser) send(method, address, kind, body string, headers ...string) *httptest.ResponseRecorder {
	b.t.Helper()
	request := httptest.NewRequest(method, address, strings.NewReader(body))
	request.RemoteAddr = b.from
	if kind == "json" {
		kind = "application/json"
	}
	if kind != "" {
		request.Header.Set("Content-Type", kind)
	}
	for i := 0; i+1 < len(headers); i += 2 {
		request.Header.Set(headers[i], headers[i+1])
	}
	for name, value := range b.cookies {
		request.AddCookie(&http.Cookie{Name: name, Value: value})
	}
	recorder := httptest.NewRecorder()
	b.site.ServeHTTP(recorder, request)
	for _, cookie := range recorder.Result().Cookies() {
		if cookie.MaxAge < 0 {
			delete(b.cookies, cookie.Name)
		} else {
			b.cookies[cookie.Name] = cookie.Value
		}
	}
	return recorder
}

func (b *browser) get(address string) map[string]any {
	b.t.Helper()
	var body map[string]any
	if err := json.Unmarshal(b.send("GET", address, "", "").Body.Bytes(), &body); err != nil {
		b.t.Fatalf("%s: %v", address, err)
	}
	return body
}

func (b *browser) login(name, password string) *httptest.ResponseRecorder {
	b.t.Helper()
	body, _ := json.Marshal(map[string]string{"name": name, "password": password})
	return b.send("POST", "/api/login", "json", string(body))
}

func (b *browser) join(invite, name, password string) *httptest.ResponseRecorder {
	b.t.Helper()
	body, _ := json.Marshal(map[string]string{"invite": invite, "name": name, "password": password})
	return b.send("POST", "/api/join", "json", string(body))
}

func add(t *testing.T, accounts *identity.Accounts, name string, admin bool) {
	t.Helper()
	if err := accounts.Add(name, secret, admin); err != nil {
		t.Fatal(err)
	}
}

func rulesCount(b *browser) int { return len(b.get("/api/rules")["rules"].([]any)) }

func TestOpenUntilTheFirstAccount(t *testing.T) {
	config := testConfig(t)
	web := visit(t, newServer(t, config))
	me := web.get("/api/me")
	if me["tail_defaults"].(map[string]any)["tanker"] != "#ee2a7b" {
		t.Errorf("tail defaults: %v", me["tail_defaults"])
	}
	delete(me, "tail_defaults")
	want := map[string]any{"user": nil, "login_required": false, "can_edit": true, "layers": nil, "tails": nil, "show_military": false}
	if !reflect.DeepEqual(me, want) {
		t.Errorf("me: %v", me)
	}
	if code := web.send("PUT", "/api/rules", "json", `{"rules": []}`).Code; code != 200 { // the shared rules, as before
		t.Errorf("the shared rules: %d", code)
	}
	add(t, config.Accounts, "anna", false)
	if web.get("/api/me")["can_edit"] != false {
		t.Error("a visitor may still edit after the first account")
	}
	for _, address := range []string{"/api/rules", "/api/layers", "/api/tails"} {
		if code := web.send("PUT", address, "json", `{}`).Code; code != 401 {
			t.Errorf("%s as a visitor: %d", address, code)
		}
	}
}

func TestEachPersonHasTheirOwnRulesAndLayers(t *testing.T) {
	config := testConfig(t)
	add(t, config.Accounts, "anna", false)
	add(t, config.Accounts, "bo", false)
	site := newServer(t, config)
	anna, bo, visitor := visit(t, site), visit(t, site), visit(t, site)
	if code := anna.login("anna", "wrong-password").Code; code != 401 {
		t.Errorf("a wrong password: %d", code)
	}
	answer := anna.login("Anna", secret)
	cookie := strings.ToLower(answer.Header().Get("Set-Cookie"))
	if answer.Code != 200 || !strings.Contains(cookie, "httponly") || !strings.Contains(cookie, "samesite=strict") || strings.Contains(cookie, "secure") {
		t.Fatalf("sign-in: %d, cookie %q", answer.Code, cookie)
	}
	if code := bo.login("bo", secret).Code; code != 200 {
		t.Fatalf("bo: %d", code)
	}
	one, _ := json.Marshal(rules.Set{Rules: rules.Defaults().Rules[:1]})
	if code := anna.send("PUT", "/api/rules", "json", string(one)).Code; code != 200 {
		t.Fatalf("anna's rules: %d", code)
	}
	all := len(rules.Defaults().Rules)
	if rulesCount(anna) != 1 || rulesCount(bo) != all || rulesCount(visitor) != all {
		t.Errorf("rules: anna %d, bo %d, visitor %d", rulesCount(anna), rulesCount(bo), rulesCount(visitor))
	}
	if code := anna.send("PUT", "/api/layers", "json", `{"flow": false, "flow_group": "tanker"}`).Code; code != 200 {
		t.Fatalf("layers: %d", code)
	}
	want := map[string]any{"ships": true, "planes": true, "flow": false, "waiting": true, "flow_group": "tanker"}
	if got := anna.get("/api/me")["layers"]; !reflect.DeepEqual(got, want) {
		t.Errorf("anna's layers: %v", got)
	}
	if bo.get("/api/me")["layers"].(map[string]any)["flow"] != true {
		t.Error("bo got anna's layers")
	}
	refused := map[string]string{"/api/layers": `{"flow_group": "spaceship"}`, "/api/tails": `{"tanker": "red"}`}
	for address, body := range refused {
		if code := anna.send("PUT", address, "json", body).Code; code != 422 {
			t.Errorf("%s %s: %d", address, body, code)
		}
	}
	for _, body := range []string{`{"amount": 999999}`, `{"amount": 1600.5}`, `{"opacity": 0}`, `{"surprise": 1}`} {
		if code := anna.send("PUT", "/api/tails", "json", body).Code; code != 422 {
			t.Errorf("tails %s: %d", body, code)
		}
	}
	saved := anna.send("PUT", "/api/tails", "json", `{"tanker": "#00ff00", "length": 0.2}`)
	if !strings.Contains(saved.Body.String(), `"tanker":"#00ff00"`) || !strings.Contains(saved.Body.String(), `"amount":1600`) {
		t.Errorf("tails: %s", saved.Body)
	}
	if anna.get("/api/me")["tails"].(map[string]any)["length"] != 0.2 || bo.get("/api/me")["tails"] != nil {
		t.Error("tails are not kept per person")
	}
	if code := anna.send("POST", "/api/logout", "json", `{}`).Code; code != 200 || anna.get("/api/me")["user"] != nil {
		t.Errorf("signing out: %d", code)
	}
}

func TestLoginIsThrottledAndCountsOneSpellingOfAName(t *testing.T) {
	config := testConfig(t)
	add(t, config.Accounts, "anna", false)
	web := visit(t, newServer(t, config))
	codes := []int{}
	for _, name := range []string{"anna", " anna", "Anna ", "  ANNA", "anna  ", " aNNa "} {
		codes = append(codes, web.login(name, "wrong-password").Code)
	}
	if !reflect.DeepEqual(codes, []int{401, 401, 401, 401, 401, 429}) {
		t.Errorf("codes: %v", codes)
	}
	if code := web.login("anna", secret).Code; code != 429 {
		t.Errorf("the right password after too many tries: %d", code)
	}
	elsewhere := visit(t, web.site)
	elsewhere.from = "198.51.100.9:5"
	if code := elsewhere.login("anna", secret).Code; code != 429 { // the name is limited too, wherever the try comes from
		t.Errorf("from another address: %d", code)
	}
	if code := elsewhere.login("bo", "wrong-password").Code; code != 401 {
		t.Errorf("another name from another address: %d", code)
	}
}

func names(b *browser) []string {
	found := []string{}
	for _, blip := range b.get("/api/blips")["blips"].([]any) {
		found = append(found, blip.(map[string]any)["name"].(string))
	}
	slices.Sort(found)
	return found
}

func TestOnlyAnAdminSwitchesAndSeesMilitary(t *testing.T) {
	config := testConfig(t)
	add(t, config.Accounts, "boss", true)
	add(t, config.Accounts, "anna", false)
	site := newServer(t, config)
	boss, anna, visitor := visit(t, site), visit(t, site), visit(t, site)
	boss.login("boss", secret)
	anna.login("anna", secret)
	if code := anna.send("PUT", "/api/admin/military", "json", `{"on": true}`).Code; code != 403 {
		t.Errorf("anna: %d", code)
	}
	if code := visitor.send("PUT", "/api/admin/military", "json", `{"on": true}`).Code; code != 401 {
		t.Errorf("a visitor: %d", code)
	}
	if body := boss.send("PUT", "/api/admin/military", "json", `{"on": true}`).Body.String(); body != `{"show_military":true}` {
		t.Errorf("boss: %s", body)
	}
	if value, _, _ := config.Accounts.AppSetting("show_military"); value != "1" {
		t.Errorf("the saved switch: %q", value)
	}
	for mmsi, ship := range map[string]string{"1": `{"name": "GREY", "type": 35}`, "2": `{"name": "FERRY", "type": 60}`} {
		digitraffic.Apply(config.Picture, "vessels-v2/"+mmsi+"/metadata", []byte(ship), nil)
		digitraffic.Apply(config.Picture, "vessels-v2/"+mmsi+"/location", []byte(`{"lat": 60.0, "lon": 25.0, "sog": 5, "time": 990}`), nil)
	}
	config.Picture.SetPlanes([]picture.Blip{{ID: "plane:m", Domain: "plane", Name: "JET", Category: "military", Lat: 60, Lon: 25, Time: 990}})
	if got := names(boss); !reflect.DeepEqual(got, []string{"FERRY", "GREY", "JET"}) {
		t.Errorf("boss sees %v", got)
	}
	if !reflect.DeepEqual(names(anna), []string{"FERRY"}) || !reflect.DeepEqual(names(visitor), []string{"FERRY"}) {
		t.Errorf("anna sees %v, a visitor %v", names(anna), names(visitor))
	}
	if boss.get("/api/me")["show_military"] != true || anna.get("/api/me")["show_military"] != nil || visitor.get("/api/about")["show_military"] != false {
		t.Error("who is told about the switch is wrong")
	}
	if boss.get("/api/about")["show_military"] != true {
		t.Error("the admin is not told the switch is on")
	}
	boss.send("PUT", "/api/admin/military", "json", `{"on": false}`)
	if got := names(boss); !reflect.DeepEqual(got, []string{"FERRY"}) { // forgotten at once, not just hidden
		t.Errorf("after switching off: %v", got)
	}
}

func TestRequiredAccountsLockAnInstallationThatHasNone(t *testing.T) {
	config := testConfig(t)
	config.RequireAccounts = true
	config.Picture = picture.New(true)
	before := config.Rules.Get()
	web := visit(t, newServer(t, config))
	me := web.get("/api/me")
	if me["can_edit"] != false || me["login_required"] != true || me["show_military"] != nil {
		t.Errorf("me: %v", me)
	}
	if code := web.send("PUT", "/api/rules", "json", `{"rules": []}`).Code; code != 401 || !reflect.DeepEqual(config.Rules.Get(), before) {
		t.Errorf("changing the rules: %d", code)
	}
	if web.get("/api/about")["show_military"] != false {
		t.Error("a visitor is told the switch is on")
	}
}

func TestCookieSettingsProxiesAndIPv6Clients(t *testing.T) {
	config := testConfig(t)
	add(t, config.Accounts, "anna", false)
	config.Cookie = CookieRules{Secure: true, Path: "/blipwatch-live/"}
	set := visit(t, newServer(t, config)).login("anna", secret).Header().Get("Set-Cookie")
	for _, wanted := range []string{"Secure", "Path=/blipwatch-live/", "HttpOnly", "Max-Age=2592000"} {
		if !strings.Contains(set, wanted) {
			t.Errorf("the cookie lacks %s: %s", wanted, set)
		}
	}
	if clientOf("2001:db8:1:2:aaaa::1") != "2001:db8:1:2::/64" || clientOf("2001:db8:1:2:bbbb::9") != "2001:db8:1:2::/64" ||
		clientOf("2001:db8:1:3::1") == clientOf("2001:db8:1:2::1") || clientOf("203.0.113.7") != "203.0.113.7" || clientOf("testclient") != "testclient" {
		t.Error("who limits are counted against is wrong")
	}

	plain := testConfig(t)
	add(t, plain.Accounts, "anna", false)
	var err error
	if plain.Proxies, err = ParseProxies("127.0.0.1, 10.0.0.0/8"); err != nil {
		t.Fatal(err)
	}
	site := newServer(t, plain)
	viaProxy := visit(t, site)
	viaProxy.from = "10.200.4.1:999"
	body := `{"name": "anna", "password": "` + secret + `"}`
	if set := viaProxy.send("POST", "/api/login", "json", body, "X-Forwarded-Proto", "https").Header().Get("Set-Cookie"); !strings.Contains(set, "Secure") {
		t.Errorf("https at a named proxy must make the cookie Secure: %s", set)
	}
	stranger := visit(t, site)
	if set := stranger.send("POST", "/api/login", "json", body, "X-Forwarded-Proto", "https").Header().Get("Set-Cookie"); strings.Contains(set, "Secure") {
		t.Errorf("a stranger's word about https was believed: %s", set)
	}
	// Wrong passwords through the proxy are counted against the visitor the proxy names, not the proxy.
	for n := range 5 {
		viaProxy.send("POST", "/api/login", "json", `{"name": "x`+string(rune('a'+n))+`", "password": "wrong-password"}`, "X-Forwarded-For", "203.0.113.7, 10.1.1.1")
	}
	limited := viaProxy.send("POST", "/api/login", "json", `{"name": "zed", "password": "wrong-password"}`, "X-Forwarded-For", "203.0.113.7")
	other := viaProxy.send("POST", "/api/login", "json", `{"name": "zed", "password": "wrong-password"}`, "X-Forwarded-For", "203.0.113.8")
	if limited.Code != 429 || other.Code != 401 {
		t.Errorf("limits behind a proxy: %d and %d", limited.Code, other.Code)
	}
	for _, bad := range []string{"not-an-address", "10.0.0.0/99"} {
		if _, err := ParseProxies(bad); err == nil {
			t.Errorf("%q was accepted", bad)
		}
	}
}

func TestSignInAndOutTakeJSONOnly(t *testing.T) {
	config := testConfig(t)
	add(t, config.Accounts, "anna", false)
	web := visit(t, newServer(t, config))
	body := `{"name": "anna", "password": "` + secret + `"}`
	for _, kind := range []string{"text/plain", "application/x-www-form-urlencoded", ""} {
		if code := web.send("POST", "/api/login", kind, body).Code; code != 415 || web.get("/api/me")["user"] != nil {
			t.Errorf("content type %q: %d", kind, code)
		}
	}
	for _, malformed := range []string{`{"name": "anna"}`, `{"name": "anna", "password": "x", "extra": 1}`, `[]`, `{"name": "", "password": "x"}`} {
		if code := web.send("POST", "/api/login", "json", malformed).Code; code != 422 {
			t.Errorf("%s: %d", malformed, code)
		}
	}
	if code := web.send("POST", "/api/login", "application/json; charset=utf-8", body).Code; code != 200 {
		t.Fatalf("JSON with a charset: %d", code)
	}
	if code := web.send("POST", "/api/logout", "", "").Code; code != 415 || web.get("/api/me")["user"] == nil {
		t.Errorf("signing out without JSON: %d", code)
	}
	if code := web.send("POST", "/api/logout", "json", `{}`).Code; code != 200 || web.get("/api/me")["user"] != nil {
		t.Errorf("signing out: %d", code)
	}
}

func TestAnInviteMakesOneOrdinaryAccountOnce(t *testing.T) {
	config := testConfig(t)
	add(t, config.Accounts, "boss", true)
	site := newServer(t, config)
	boss, friend, stranger := visit(t, site), visit(t, site), visit(t, site)
	stranger.from = "198.51.100.9:5"
	if code := stranger.send("POST", "/api/admin/invites", "json", `{}`).Code; code != 401 {
		t.Errorf("a stranger asking for an invite: %d", code)
	}
	boss.login("boss", secret)
	var made struct {
		Invite string
		Days   int
	}
	if err := json.Unmarshal(boss.send("POST", "/api/admin/invites", "json", `{}`).Body.Bytes(), &made); err != nil || made.Days != 7 || len(made.Invite) != 43 {
		t.Fatalf("the invite: %+v %v", made, err)
	}
	// Honest slips keep the invite; a wrong invite does not make an account.
	if code := friend.join(made.Invite, "Bo", "short").Code; code != 400 {
		t.Errorf("a short password: %d", code)
	}
	taken := friend.join(made.Invite, "boss", secret)
	if taken.Code != 400 || strings.Contains(taken.Body.String(), "already") || !strings.Contains(taken.Body.String(), "That name can't be used; try another.") {
		t.Errorf("a taken name: %d %s", taken.Code, taken.Body)
	}
	if code := friend.join(strings.Repeat("x", 43), "bo", secret).Code; code != 410 {
		t.Errorf("a wrong invite: %d", code)
	}
	if code := friend.send("POST", "/api/join", "text/plain", `{}`).Code; code != 415 {
		t.Errorf("joining without JSON: %d", code)
	}
	if code := friend.join("short", "bo", secret).Code; code != 422 {
		t.Errorf("an invite of the wrong shape: %d", code)
	}
	joined := friend.join(made.Invite, " Bo ", secret)
	if joined.Code != 200 || !strings.Contains(joined.Header().Get("Set-Cookie"), "HttpOnly") {
		t.Fatalf("joining: %d", joined.Code)
	}
	me := friend.get("/api/me")
	if !reflect.DeepEqual(me["user"], map[string]any{"name": "bo", "admin": false}) || me["show_military"] != nil {
		t.Errorf("the friend: %v", me)
	}
	if code := friend.send("POST", "/api/admin/invites", "json", `{}`).Code; code != 403 { // a friend cannot invite further
		t.Errorf("a friend inviting: %d", code)
	}
	if code := stranger.join(made.Invite, "eve", secret).Code; code != 410 {
		t.Errorf("a second use: %d", code)
	}
}

func TestWrongInvitesAreLimitedAndOneInviteCannotBeHammered(t *testing.T) {
	config := testConfig(t)
	add(t, config.Accounts, "boss", true)
	web := visit(t, newServer(t, config))
	codes := []int{}
	for range loginTries + 1 {
		codes = append(codes, web.join(strings.Repeat("y", 43), "eve", secret).Code)
	}
	if !reflect.DeepEqual(codes, []int{410, 410, 410, 410, 410, 429}) {
		t.Errorf("wrong invites: %v", codes)
	}
	invite, err := config.Accounts.Invite(0, nil)
	if err != nil {
		t.Fatal(err)
	}
	slipping := visit(t, web.site)
	slipping.from = "198.51.100.9:5"
	codes = []int{}
	for range joinSlips + 1 {
		codes = append(codes, slipping.join(invite, "boss", secret).Code)
	}
	if !slices.Equal(codes[:joinSlips], slices.Repeat([]int{400}, joinSlips)) || codes[joinSlips] != 429 {
		t.Errorf("slips on one invite: %v", codes)
	}
	third := visit(t, web.site)
	third.from = "203.0.113.50:5"
	if code := third.join(invite, "boss", secret).Code; code != 429 { // the link itself is limited, whoever tries
		t.Errorf("the same invite from elsewhere: %d", code)
	}
	if open, _ := config.Accounts.InviteOpen(invite, 1000); !open { // still good for the friend it was meant for, later
		t.Error("the invite was spent by slips")
	}
}

func TestAnInvitedAccountChangesOnlyItsOwnThings(t *testing.T) {
	config := testConfig(t)
	config.Picture = picture.New(true)
	add(t, config.Accounts, "boss", true)
	before := config.Rules.Get()
	site := newServer(t, config)
	friend, visitor := visit(t, site), visit(t, site)
	invite, err := config.Accounts.Invite(0, nil)
	if err != nil {
		t.Fatal(err)
	}
	if code := friend.join(invite, "bo", secret).Code; code != 200 {
		t.Fatalf("joining: %d", code)
	}
	if code := friend.send("PUT", "/api/rules", "json", `{"rules": []}`).Code; code != 200 || rulesCount(friend) != 0 {
		t.Errorf("the friend's own rules: %d", code)
	}
	if !reflect.DeepEqual(config.Rules.Get(), before) || rulesCount(visitor) != len(before.Rules) {
		t.Error("the shared rules were touched")
	}
	if code := friend.send("PUT", "/api/admin/military", "json", `{"on": false}`).Code; code != 403 || !config.Picture.ShowMilitary() {
		t.Errorf("a friend at the military switch: %d", code)
	}
	if friend.get("/api/me")["show_military"] != nil || friend.get("/api/about")["show_military"] != false {
		t.Error("a friend is told about the military switch")
	}
}

func TestAccountsSurviveARestartOnTheSameFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sub", "blipwatch.db")
	first := testConfig(t)
	first.Accounts = newAccounts(t, path)
	add(t, first.Accounts, "anna", false)
	web := visit(t, newServer(t, first))
	web.login("anna", secret)
	second := testConfig(t)
	second.Accounts = newAccounts(t, path)
	web.site = newServer(t, second)
	if user := web.get("/api/me")["user"]; user == nil {
		t.Error("the session did not survive a restart")
	}
}
