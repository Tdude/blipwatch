package web

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"log"
	"net/http"
	"strings"

	"github.com/Tdude/blipwatch/internal/identity"
)

const (
	loginTries     = 5
	loginWindow    = 300.0
	joinSlips      = 10 // refused names or passwords per invite and per visitor, in the same window
	tooManyTries   = "Too many tries. Wait five minutes."
	militarySwitch = "show_military"
)

// broken answers a failure of the server's own (the database, mostly), saying no more than that.
func broken(w http.ResponseWriter, err error) {
	log.Printf("web: %v", err)
	fail(w, http.StatusInternalServerError, "Something went wrong on the server.")
}

// who tells who sent the request, answering the failure itself when that cannot be told.
func (s *server) who(w http.ResponseWriter, r *http.Request) (viewer, bool) {
	found, err := s.viewerOf(r)
	if err != nil {
		broken(w, err)
		return viewer{}, false
	}
	return found, true
}

// signedIn returns the account behind the request, or answers 401.
func (s *server) signedIn(w http.ResponseWriter, r *http.Request) (*identity.User, bool) {
	found, ok := s.who(w, r)
	if !ok {
		return nil, false
	}
	if found.user == nil {
		fail(w, http.StatusUnauthorized, signInFirst)
		return nil, false
	}
	return found.user, true
}

func (s *server) accountRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/me", s.me)
	mux.HandleFunc("POST /api/login", s.login)
	mux.HandleFunc("POST /api/logout", s.logout)
	mux.HandleFunc("POST /api/join", s.join)
	mux.HandleFunc("POST /api/admin/invites", s.newInvite)
	mux.HandleFunc("PUT /api/admin/military", s.putMilitary)
	mux.HandleFunc("PUT /api/layers", s.putLayers)
	mux.HandleFunc("PUT /api/tails", s.putTails)
}

type meUser struct {
	Name  string `json:"name"`
	Admin bool   `json:"admin"`
}

type meAnswer struct {
	User          *meUser `json:"user"`
	LoginRequired bool    `json:"login_required"`
	CanEdit       bool    `json:"can_edit"`
	Layers        *layers `json:"layers"`
	Tails         *tails  `json:"tails"`
	TailDefaults  tails   `json:"tail_defaults"`
	ShowMilitary  *bool   `json:"show_military"`
}

func (s *server) me(w http.ResponseWriter, r *http.Request) {
	found, ok := s.who(w, r)
	if !ok {
		return
	}
	reply := meAnswer{LoginRequired: !found.openMode, CanEdit: found.canEdit(), TailDefaults: defaultTails()}
	if found.seesMilitary() {
		shown := s.config.Picture.ShowMilitary()
		reply.ShowMilitary = &shown
	}
	if found.user != nil {
		saved, err := s.config.Accounts.Saved(found.user.ID)
		if err != nil {
			broken(w, err)
			return
		}
		reply.User = &meUser{Name: found.user.Name, Admin: found.user.Admin}
		kept := defaultLayers()
		if own, good := parseLayers(saved["layers"]); saved["layers"] != nil && good {
			kept = own
		}
		reply.Layers = &kept
		if own, good := parseTails(saved["tails"]); saved["tails"] != nil && good {
			reply.Tails = &own
		}
	}
	answer(w, r, reply)
}

// remember sets the session cookie: for this site only, out of reach of scripts, never sent along
// with a request another site started.
func (s *server) remember(w http.ResponseWriter, r *http.Request, token string) {
	_, https := s.sender(r)
	http.SetCookie(w, &http.Cookie{Name: cookieName, Value: token, MaxAge: identity.SessionSeconds, HttpOnly: true,
		SameSite: http.SameSiteStrictMode, Secure: s.config.Cookie.Secure || https, Path: s.config.Cookie.Path})
}

var ok = map[string]bool{"ok": true}

func (s *server) login(w http.ResponseWriter, r *http.Request) {
	var body loginBody
	if !readJSON(w, r, &body) {
		return
	}
	if !body.ok() {
		fail(w, http.StatusUnprocessableEntity, "Give a name and a password.")
		return
	}
	name := identity.NormalName(*body.Name) // one spelling, for the limit and for the sign-in alike
	host, _ := s.sender(r)
	now, keys := s.config.Clock(), []string{"ip:" + clientOf(host), "name:" + name}
	for _, key := range keys {
		if s.tries.Full(key, now) {
			fail(w, http.StatusTooManyRequests, tooManyTries)
			return
		}
	}
	token, err := s.config.Accounts.SignIn(name, *body.Password, now)
	if err != nil {
		broken(w, err)
		return
	}
	if token == "" {
		for _, key := range keys {
			s.tries.Add(key, now)
		}
		fail(w, http.StatusUnauthorized, "Wrong name or password.")
		return
	}
	s.remember(w, r, token)
	answer(w, r, ok)
}

func (s *server) logout(w http.ResponseWriter, r *http.Request) {
	if !jsonOnly(w, r) {
		return
	}
	if cookie, err := r.Cookie(cookieName); err == nil {
		if err := s.config.Accounts.SignOut(cookie.Value); err != nil {
			broken(w, err)
			return
		}
	}
	http.SetCookie(w, &http.Cookie{Name: cookieName, Value: "", MaxAge: -1, HttpOnly: true,
		SameSite: http.SameSiteStrictMode, Path: s.config.Cookie.Path})
	answer(w, r, ok)
}

// newInvite makes an invite for one friend. The page turns it into a link; it is shown once and not stored.
func (s *server) newInvite(w http.ResponseWriter, r *http.Request) {
	if !jsonOnly(w, r) {
		return
	}
	admin, signed := s.signedIn(w, r)
	if !signed {
		return
	}
	if !admin.Admin {
		fail(w, http.StatusForbidden, "Only an admin may invite people.")
		return
	}
	invite, err := s.config.Accounts.Invite(s.config.Clock(), &admin.ID)
	if errors.Is(err, identity.ErrTooManyInvites) {
		fail(w, http.StatusConflict, err.Error())
		return
	}
	if err != nil {
		broken(w, err)
		return
	}
	answer(w, r, map[string]any{"invite": invite, "days": identity.InviteSeconds / 86400})
}

// sentence turns a message into one a page can show: a capital first, a full stop last.
func sentence(message string) string {
	if message == "" {
		return message
	}
	return strings.ToUpper(message[:1]) + message[1:] + "."
}

// join makes an ordinary account from an invite and signs it in.
func (s *server) join(w http.ResponseWriter, r *http.Request) {
	var body joinBody
	if !readJSON(w, r, &body) {
		return
	}
	if !body.ok() {
		fail(w, http.StatusUnprocessableEntity, "Give the invite, a name and a password.")
		return
	}
	host, _ := s.sender(r)
	now, key := s.config.Clock(), "join:"+clientOf(host)
	// A refused name or password is usually an honest slip, so it gets more room than a wrong invite,
	// but not endless room: counted per visitor and per invite, so one link cannot be hammered.
	sum := sha256.Sum256([]byte(*body.Invite))
	slipKeys := []string{key, "invite:" + hex.EncodeToString(sum[:])}
	if s.tries.Full(key, now) || s.slips.Full(slipKeys[0], now) || s.slips.Full(slipKeys[1], now) {
		fail(w, http.StatusTooManyRequests, tooManyTries)
		return
	}
	token, err := s.config.Accounts.Join(*body.Invite, *body.Name, *body.Password, now)
	switch {
	case errors.Is(err, identity.ErrInviteGone):
		s.tries.Add(key, now)
		fail(w, http.StatusGone, identity.ErrInviteGone.Error())
	case errors.Is(err, identity.ErrBadName), errors.Is(err, identity.ErrBadPassword), errors.Is(err, identity.ErrNameUnusable):
		for _, slip := range slipKeys {
			s.slips.Add(slip, now)
		}
		fail(w, http.StatusBadRequest, sentence(err.Error()))
	case err != nil:
		broken(w, err)
	default:
		s.remember(w, r, token)
		answer(w, r, ok)
	}
}

func (s *server) putMilitary(w http.ResponseWriter, r *http.Request) {
	admin, signed := s.signedIn(w, r)
	if !signed {
		return
	}
	if !admin.Admin {
		fail(w, http.StatusForbidden, "Only an admin may change this.")
		return
	}
	var body switchBody
	if !readJSON(w, r, &body) {
		return
	}
	if body.On == nil {
		fail(w, http.StatusUnprocessableEntity, "Say 'on': true or false.")
		return
	}
	value := "0"
	if *body.On {
		value = "1"
	}
	if err := s.config.Accounts.SetAppSetting(militarySwitch, value); err != nil { // saved first: the switch must survive a restart
		broken(w, err)
		return
	}
	s.config.Picture.SetShowMilitary(*body.On)
	answer(w, r, map[string]bool{"show_military": s.config.Picture.ShowMilitary()})
}

func (s *server) putLayers(w http.ResponseWriter, r *http.Request) {
	user, signed := s.signedIn(w, r)
	if !signed {
		return
	}
	text, read := readBody(w, r)
	if !read {
		return
	}
	wanted, good := parseLayers(text)
	if !good {
		fail(w, http.StatusUnprocessableEntity, "Those layers could not be read.")
		return
	}
	if err := s.config.Accounts.Save(user.ID, "layers", wanted); err != nil {
		broken(w, err)
		return
	}
	answer(w, r, wanted)
}

func (s *server) putTails(w http.ResponseWriter, r *http.Request) {
	user, signed := s.signedIn(w, r)
	if !signed {
		return
	}
	text, read := readBody(w, r)
	if !read {
		return
	}
	wanted, good := parseTails(text)
	if !good {
		fail(w, http.StatusUnprocessableEntity, "Those tail settings could not be read. Check the values.")
		return
	}
	if err := s.config.Accounts.Save(user.ID, "tails", wanted); err != nil {
		broken(w, err)
		return
	}
	answer(w, r, wanted)
}
