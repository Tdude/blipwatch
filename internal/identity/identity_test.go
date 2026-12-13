package identity

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Tdude/blipwatch/internal/store"
)

const secret = "correct-horse-battery" // a made-up test value

// Hashes of the secret made by the Python version (hashlib.scrypt), salt 00..0f.
const (
	pythonFirstFormat = "000102030405060708090a0b0c0d0e0f$5e8024724ca945dbe940a4517c079edcbe91186b07d9b87894049309f3ab1ee4"
	pythonCost15      = "scrypt$15$000102030405060708090a0b0c0d0e0f$78affb7a84713b0a7dddb3570e0df0b69011dcb6431e8aff02446276a7e3c409"
)

func open(t *testing.T, path string, cost int) (*Accounts, *sql.DB) {
	t.Helper()
	db, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	accounts, err := New(db, cost)
	if err != nil {
		t.Fatal(err)
	}
	return accounts, db
}

func memory(t *testing.T) *Accounts {
	accounts, _ := open(t, store.Memory, MinCost)
	return accounts
}

func must[T any](t *testing.T) func(T, error) T {
	return func(value T, err error) T {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		return value
	}
}

func TestPasswordsAreHashedAndChecked(t *testing.T) {
	stored := must[string](t)(HashPassword(secret, MinCost))
	if strings.Contains(stored, secret) || !PasswordMatches(secret, stored) {
		t.Error("the hash is wrong")
	}
	if PasswordMatches("wrong", stored) || PasswordMatches(secret, "not-a-hash") {
		t.Error("a wrong password or a broken hash matched")
	}
	if again := must[string](t)(HashPassword(secret, MinCost)); again == stored {
		t.Error("the same salt twice")
	}
}

func TestHashesFromThePythonVersionStillWork(t *testing.T) {
	for _, stored := range []string{pythonFirstFormat, pythonCost15} {
		if !PasswordMatches(secret, stored) || PasswordMatches("wrong", stored) {
			t.Errorf("%s…: wrong answer", stored[:12])
		}
	}
	for _, broken := range []string{"scrypt$99$00$00", "scrypt$x$00$00", "scrypt$13$00$00", "zz$00", ""} {
		if PasswordMatches(secret, broken) {
			t.Errorf("%q matched", broken)
		}
	}
	if !IsOutdated(pythonFirstFormat, 15) || IsOutdated(pythonCost15, 15) || !IsOutdated(pythonCost15, RecommendedCost) {
		t.Error("which hashes are outdated is wrong")
	}
	if RecommendedCost != 17 || MinCost != 14 {
		t.Error("the real cost must be the recommended one (D35)")
	}
}

func TestAccountsSessionsAndSavings(t *testing.T) {
	accounts := memory(t)
	if err := accounts.Add("anna", secret, true); err != nil {
		t.Fatal(err)
	}
	for _, bad := range [][2]string{{"anna", secret}, {"A", secret}, {"bo", "short"}, {"Bad Name!", secret}} {
		if err := accounts.Add(bad[0], bad[1], false); err == nil {
			t.Errorf("%q was added", bad[0])
		}
	}
	if token := must[string](t)(accounts.SignIn("anna", "wrong-password", 0)); token != "" {
		t.Error("a wrong password signed in")
	}
	if token := must[string](t)(accounts.SignIn("nobody", secret, 0)); token != "" {
		t.Error("an unknown name signed in")
	}
	token := must[string](t)(accounts.SignIn("anna", secret, 0))
	user := must[*User](t)(accounts.UserFor(token, 10))
	if user == nil || user.Name != "anna" || !user.Admin {
		t.Fatalf("got %+v", user)
	}
	if must[*User](t)(accounts.UserFor("made-up", 10)) != nil || must[*User](t)(accounts.UserFor("", 10)) != nil {
		t.Error("a made-up session was accepted")
	}
	if must[*User](t)(accounts.UserFor(token, 31*24*3600)) != nil {
		t.Error("sessions must run out")
	}
	if err := accounts.Save(user.ID, "layers", map[string]bool{"flow": false}); err != nil {
		t.Fatal(err)
	}
	if err := accounts.Save(user.ID, "rules", map[string][]int{"rules": {}}); err != nil {
		t.Fatal(err)
	}
	saved := must[map[string]json.RawMessage](t)(accounts.Saved(user.ID))
	if string(saved["layers"]) != `{"flow":false}` || string(saved["rules"]) != `{"rules":[]}` || len(saved) != 2 {
		t.Errorf("saved: %v", saved)
	}
	if err := accounts.SignOut(token); err != nil || must[*User](t)(accounts.UserFor(token, 10)) != nil {
		t.Error("signing out did not end the session")
	}
	if !must[bool](t)(accounts.Remove("anna")) || must[int](t)(accounts.Count()) != 0 || must[bool](t)(accounts.Remove("anna")) {
		t.Error("removing an account went wrong")
	}
}

func TestNamesHaveOneSpelling(t *testing.T) {
	if name, err := CheckedName(" Granny"); err != nil || name != "granny" {
		t.Errorf("%q %v", name, err)
	}
	for _, bad := range []string{"Bad Name!", "a", "-anna", strings.Repeat("a", 33), ""} {
		if _, err := CheckedName(bad); !errors.Is(err, ErrBadName) {
			t.Errorf("%q was accepted", bad)
		}
	}
}

func TestThrottle(t *testing.T) {
	throttle := NewThrottle(2, 60)
	throttle.Add("k", 0)
	throttle.Add("k", 1)
	if !throttle.Full("k", 2) || throttle.Full("other", 2) || throttle.Full("k", 62) {
		t.Error("the throttle counts wrongly")
	}
}

func TestThrottleForgetsTheOldestKeyNotEverything(t *testing.T) {
	throttle := NewThrottle(1, 60)
	for n := range maxThrottleKeys {
		throttle.Add(fmt.Sprintf("k%d", n), 0)
	}
	throttle.Add("k1", 1)    // used again: now the newest
	throttle.Add("fresh", 2) // one over: k0 goes, nothing else
	if throttle.Full("k0", 3) {
		t.Error("the oldest key was kept")
	}
	if !throttle.Full("k1", 3) || !throttle.Full("k2", 3) || !throttle.Full("fresh", 3) {
		t.Error("more than the oldest key was forgotten")
	}
}

func storedPassword(t *testing.T, db *sql.DB) string {
	t.Helper()
	var stored string
	if err := db.QueryRow("SELECT password FROM users").Scan(&stored); err != nil {
		t.Fatal(err)
	}
	return stored
}

func TestOldHashesStillWorkAndAreUpgradedAtSignIn(t *testing.T) {
	accounts, db := open(t, filepath.Join(t.TempDir(), "a.db"), 15)
	if err := accounts.Add("anna", secret, false); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("UPDATE users SET password = ? WHERE name = 'anna'", pythonFirstFormat); err != nil {
		t.Fatal(err)
	}
	if token := must[string](t)(accounts.SignIn("anna", "wrong-password", 0)); token != "" || storedPassword(t, db) != pythonFirstFormat {
		t.Error("a wrong try must change nothing")
	}
	if token := must[string](t)(accounts.SignIn("anna", secret, 0)); token == "" {
		t.Fatal("the old hash did not sign in")
	}
	upgraded := storedPassword(t, db)
	if !strings.HasPrefix(upgraded, "scrypt$15$") || !PasswordMatches(secret, upgraded) {
		t.Errorf("not upgraded: %s…", upgraded[:12])
	}
	if token := must[string](t)(accounts.SignIn("anna", secret, 1)); token == "" {
		t.Error("the upgraded hash did not sign in")
	}
}

func TestANewPasswordSignsEveryoneOut(t *testing.T) {
	accounts := memory(t)
	if found := must[bool](t)(accounts.SetPassword("nobody", "first-password-1")); found {
		t.Error("a password was set for nobody")
	}
	if err := accounts.Add("anna", "first-password-1", false); err != nil {
		t.Fatal(err)
	}
	token := must[string](t)(accounts.SignIn("anna", "first-password-1", 0))
	if !must[bool](t)(accounts.SetPassword("anna", "second-password-2")) || must[*User](t)(accounts.UserFor(token, 2)) != nil {
		t.Error("the old session survived a new password")
	}
	if must[string](t)(accounts.SignIn("anna", "first-password-1", 3)) != "" || must[string](t)(accounts.SignIn("anna", "second-password-2", 3)) == "" {
		t.Error("the passwords were not swapped")
	}
	if _, err := accounts.SetPassword("anna", "short"); !errors.Is(err, ErrBadPassword) {
		t.Errorf("a short password: %v", err)
	}
}

func TestAnInviteMakesOneOrdinaryAccountOnce(t *testing.T) {
	accounts, db := open(t, store.Memory, MinCost)
	if err := accounts.Add("boss", secret, true); err != nil {
		t.Fatal(err)
	}
	invite := must[string](t)(accounts.Invite(1000, nil))
	var kept string
	if err := db.QueryRow("SELECT token_hash FROM invites").Scan(&kept); err != nil || kept == invite || len(invite) != 43 {
		t.Errorf("the invite itself must not be stored (%v)", err)
	}
	refusals := []struct {
		invite, name, password string
		want                   error
	}{
		{invite, "Bo", "short", ErrBadPassword}, {invite, "boss", secret, ErrNameUnusable},
		{invite, "Bad Name!", secret, ErrBadName}, {strings.Repeat("x", 43), "bo", secret, ErrInviteGone},
	}
	for _, refusal := range refusals {
		if _, err := accounts.Join(refusal.invite, refusal.name, refusal.password, 1000); !errors.Is(err, refusal.want) {
			t.Errorf("%s/%s: %v, want %v", refusal.name, refusal.password, err, refusal.want)
		}
	}
	if must[int](t)(accounts.Count()) != 1 || !must[bool](t)(accounts.InviteOpen(invite, 1000)) {
		t.Error("an honest slip must keep the invite and make no account")
	}
	session := must[string](t)(accounts.Join(invite, " Bo ", secret, 1000))
	if user := must[*User](t)(accounts.UserFor(session, 1001)); user == nil || user.Name != "bo" || user.Admin {
		t.Errorf("joined as %+v", user)
	}
	if _, err := accounts.Join(invite, "eve", secret, 1000); !errors.Is(err, ErrInviteGone) {
		t.Errorf("a second use: %v", err)
	}
	old := must[string](t)(accounts.Invite(1000, nil))
	if _, err := accounts.Join(old, "late", secret, 1000+InviteSeconds+1); !errors.Is(err, ErrInviteGone) {
		t.Errorf("an invite past its week: %v", err)
	}
	later := float64(1000 + InviteSeconds + 1)
	for range maxOpenInvites {
		must[string](t)(accounts.Invite(later, nil))
	}
	if _, err := accounts.Invite(later, nil); !errors.Is(err, ErrTooManyInvites) {
		t.Errorf("one invite too many: %v", err)
	}
}

func TestInvitesGoWithTheirMakerAndCanBeListedAndRevoked(t *testing.T) {
	accounts := memory(t)
	for _, name := range []string{"boss", "other"} {
		if err := accounts.Add(name, secret, true); err != nil {
			t.Fatal(err)
		}
	}
	people := must[[]User](t)(accounts.People())
	if len(people) != 2 || people[0].Name != "boss" {
		t.Fatalf("people: %+v", people)
	}
	fromBoss := must[string](t)(accounts.Invite(100, &people[0].ID))
	fromCLI := must[string](t)(accounts.Invite(101, nil))
	listed := must[[]OpenInvite](t)(accounts.OpenInvites(100))
	if len(listed) != 2 || listed[0].MadeBy != "boss" || listed[1].MadeBy != "" {
		t.Errorf("listed: %+v", listed)
	}
	if !must[bool](t)(accounts.Remove("boss")) || must[bool](t)(accounts.InviteOpen(fromBoss, 100)) || !must[bool](t)(accounts.InviteOpen(fromCLI, 100)) {
		t.Error("an invite must go with its maker, and only that one")
	}
	if revoked := must[int64](t)(accounts.RevokeInvites()); revoked != 1 || must[bool](t)(accounts.InviteOpen(fromCLI, 100)) {
		t.Errorf("revoked %d", revoked)
	}
}

func TestSettingsForTheWholeInstallation(t *testing.T) {
	accounts := memory(t)
	if _, set, err := accounts.AppSetting("show_military"); set || err != nil {
		t.Errorf("a setting nobody set: %v %v", set, err)
	}
	for _, value := range []string{"1", "0"} {
		if err := accounts.SetAppSetting("show_military", value); err != nil {
			t.Fatal(err)
		}
		if got, set, _ := accounts.AppSetting("show_military"); !set || got != value {
			t.Errorf("got %q", got)
		}
	}
}

func TestSavedThatCannotBeReadCountsAsNothing(t *testing.T) {
	accounts, db := open(t, store.Memory, MinCost)
	if err := accounts.Add("anna", secret, false); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("UPDATE users SET saved = '[broken'"); err != nil {
		t.Fatal(err)
	}
	if saved := must[map[string]json.RawMessage](t)(accounts.Saved(1)); len(saved) != 0 {
		t.Errorf("saved: %v", saved)
	}
	if saved := must[map[string]json.RawMessage](t)(accounts.Saved(99)); len(saved) != 0 {
		t.Errorf("nobody's savings: %v", saved)
	}
}
