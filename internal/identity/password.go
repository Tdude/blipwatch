// Package identity is who may change things, and what each person has saved (docs/DECISIONS.md D20).
//
// With no accounts the app is open, as on a fresh clone. The first account switches that off: from
// then on visitors only look, and each signed-in person has their own rules and layers. Passwords
// are stored as scrypt hashes with a salt each; a session is a random token in a cookie, of which
// only a hash is stored.
package identity

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"unicode/utf8"

	"golang.org/x/crypto/scrypt"
)

const (
	// RecommendedCost is log2 of scrypt's N: 2^17, the OWASP figure for scrypt with r=8, p=1 (D35).
	RecommendedCost = 17
	// MinCost is the cheapest cost a stored hash may have, and what tests use.
	MinCost = 14
	maxCost = 20
	oldCost = 14 // the first format, "<salt>$<hash>", was always 2^14

	scryptR, scryptP, keyLength, saltLength = 8, 1, 32, 16
	minPassword, maxPassword                = 10, 200
	tokenBytes                              = 32
)

var name = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{1,31}$`)

// Messages a person may be shown.
var (
	ErrBadName      = errors.New("a name is 2–32 characters: letters a–z, digits, '-' and '_' (capitals are fine)")
	ErrBadPassword  = fmt.Errorf("a password is %d–%d characters", minPassword, maxPassword)
	ErrNameUnusable = errors.New("that name can't be used; try another") // says no more: it must not confirm who has an account
	ErrInviteGone   = errors.New("This invite has been used or has run out. Ask for a new one.")
)

// NormalName is the one spelling of an account name: "Granny " and "granny" are the same person, everywhere.
func NormalName(text string) string {
	return strings.ToLower(strings.TrimSpace(text))
}

// CheckedName returns the one spelling of a name, or ErrBadName.
func CheckedName(text string) (string, error) {
	normal := NormalName(text)
	if !name.MatchString(normal) {
		return "", ErrBadName
	}
	return normal, nil
}

func checkPassword(password string) error {
	if n := utf8.RuneCountInString(password); n < minPassword || n > maxPassword {
		return ErrBadPassword
	}
	return nil
}

// hashing lets one password be hashed at a time: 2^17 needs about 134 MB while it runs, and several
// at once could exhaust a small container.
var hashing sync.Mutex

func derive(password string, salt []byte, cost int) (string, error) {
	hashing.Lock()
	defer hashing.Unlock()
	key, err := scrypt.Key([]byte(password), salt, 1<<cost, scryptR, scryptP, keyLength)
	// One hash borrows 128 MB times 2^(cost-17). Left alone, Go keeps it for a long while and plans
	// its next clean-up around it, so two sign-ins leave the program at about 300 MB (measured, D47).
	// Handing it back at once costs a few milliseconds beside the hash's 170.
	debug.FreeOSMemory()
	if err != nil {
		return "", fmt.Errorf("hashing a password: %w", err)
	}
	return hex.EncodeToString(key), nil
}

// HashPassword returns "scrypt$<log2 N>$<salt hex>$<hash hex>" with a new salt: the cost is stored
// with the hash, so it can be raised later.
func HashPassword(password string, cost int) (string, error) {
	salt := make([]byte, saltLength)
	if _, err := rand.Read(salt); err != nil {
		return "", fmt.Errorf("hashing a password: %w", err)
	}
	hash, err := derive(password, salt, cost)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("scrypt$%d$%s$%s", cost, hex.EncodeToString(salt), hash), nil
}

// parts reads a stored password as (log2 N, salt, hash).
func parts(stored string) (cost int, salt []byte, hash string, ok bool) {
	fields := strings.Split(stored, "$")
	switch {
	case len(fields) == 4 && fields[0] == "scrypt":
		cost, err := strconv.Atoi(fields[1])
		salt, saltErr := hex.DecodeString(fields[2])
		if err != nil || saltErr != nil || cost < MinCost || cost > maxCost {
			return 0, nil, "", false
		}
		return cost, salt, fields[3], true
	case len(fields) == 2:
		salt, err := hex.DecodeString(fields[0])
		if err != nil {
			return 0, nil, "", false
		}
		return oldCost, salt, fields[1], true
	}
	return 0, nil, "", false
}

// PasswordMatches checks a password against a stored hash of either format.
func PasswordMatches(password, stored string) bool {
	cost, salt, wanted, ok := parts(stored)
	if !ok {
		return false
	}
	got, err := derive(password, salt, cost)
	return err == nil && subtle.ConstantTimeCompare([]byte(got), []byte(wanted)) == 1
}

// IsOutdated says whether a stored password was hashed more cheaply than cost.
func IsOutdated(stored string, cost int) bool {
	storedCost, _, _, ok := parts(stored)
	return ok && storedCost < cost
}

// newToken returns a random token for a cookie or an invite link: 43 characters, safe in an address.
func newToken() (string, error) {
	random := make([]byte, tokenBytes)
	if _, err := rand.Read(random); err != nil {
		return "", fmt.Errorf("making a token: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(random), nil
}

func tokenHash(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}
