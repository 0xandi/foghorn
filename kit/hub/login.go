package hub

import (
	"crypto/hmac"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// MinPassword is the shortest password: the page may be on the internet, and
// one password opens everything.
const MinPassword = 14

const (
	scheme     = "pbkdf2-sha256"
	iterations = 600_000
	cookie     = "foghorn_hub"
	loginDays  = 90
)

func passwordFile(data string) string { return filepath.Join(data, "password") }

// SetPassword stores a salted hash of password in the folder data. Everyone
// is logged out, and a running hub uses it at once.
func SetPassword(data, password string) error {
	if utf8.RuneCountInString(password) < MinPassword {
		return fmt.Errorf("the password needs at least %d characters: a few random words are easy to type", MinPassword)
	}
	salt := make([]byte, 16)
	rand.Read(salt)
	key, err := derive(password, salt, iterations)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(data, 0o700); err != nil {
		return err
	}
	name := passwordFile(data)
	line := fmt.Sprintf("%s$%d$%x$%x\n", scheme, iterations, salt, key)
	if err := os.WriteFile(name+".new", []byte(line), 0o600); err != nil {
		return err
	}
	return os.Rename(name+".new", name)
}

func derive(password string, salt []byte, n int) ([]byte, error) {
	return pbkdf2.Key(sha256.New, password, salt, n, sha256.Size)
}

// stored is the content of the password file; "" when there is none yet.
func (h *Hub) stored() string {
	b, err := os.ReadFile(passwordFile(h.Data))
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			h.Log.Error("read the password file", "err", err)
		}
		return ""
	}
	return strings.TrimSpace(string(b))
}

func matches(stored, password string) bool {
	part := strings.Split(stored, "$")
	if len(part) != 4 || part[0] != scheme {
		return false
	}
	n, err := strconv.Atoi(part[1])
	salt, err2 := hex.DecodeString(part[2])
	want, err3 := hex.DecodeString(part[3])
	if errors.Join(err, err2, err3) != nil || n < 1 || len(want) != sha256.Size {
		return false
	}
	got, err := derive(password, salt, n)
	return err == nil && hmac.Equal(got, want)
}

// session is the value of the login cookie until the time expires: the time
// and a signature with the stored hash as its key, so a new password ends
// every login.
func session(stored string, expires time.Time) string {
	at := strconv.FormatInt(expires.Unix(), 10)
	mac := hmac.New(sha256.New, []byte(stored))
	mac.Write([]byte("foghorn-hub session " + at))
	return at + "." + hex.EncodeToString(mac.Sum(nil))
}

func (h *Hub) loggedIn(r *http.Request) bool {
	c, err := r.Cookie(cookie)
	if err != nil {
		return false
	}
	at, _, _ := strings.Cut(c.Value, ".")
	sec, err := strconv.ParseInt(at, 10, 64)
	stored := h.stored()
	return err == nil && stored != "" && time.Now().Unix() < sec &&
		hmac.Equal([]byte(c.Value), []byte(session(stored, time.Unix(sec, 0))))
}

// Attempts take turns, and a wrong password keeps the turn for a second:
// about one guess a second, however many are sent at once.
var (
	turn  = make(chan struct{}, 1)
	delay = time.Second
)

func (h *Hub) loginPage(w http.ResponseWriter, r *http.Request) {
	switch {
	case h.loggedIn(r):
		http.Redirect(w, r, "/", http.StatusSeeOther)
	case h.stored() == "":
		h.render(w, http.StatusServiceUnavailable, "unset", view{Title: "No password yet"})
	default:
		h.render(w, http.StatusOK, "login", view{Title: "Log in"})
	}
}

func (h *Hub) login(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 4<<10)
	password := r.PostFormValue("password")
	select {
	case turn <- struct{}{}:
	case <-r.Context().Done():
		return
	}
	stored := h.stored()
	ok := stored != "" && matches(stored, password)
	if !ok {
		time.Sleep(delay)
	}
	<-turn
	if !ok {
		h.render(w, http.StatusUnauthorized, "login", view{Title: "Log in", Err: "That is not the password."})
		return
	}
	expires := time.Now().AddDate(0, 0, loginDays)
	http.SetCookie(w, h.cookie(r, session(stored, expires), loginDays*24*3600))
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (h *Hub) logout(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, h.cookie(r, "", -1))
	http.Redirect(w, r, "/login", http.StatusSeeOther)
}

func (h *Hub) cookie(r *http.Request, value string, age int) *http.Cookie {
	return &http.Cookie{Name: cookie, Value: value, Path: "/", MaxAge: age, HttpOnly: true, SameSite: http.SameSiteLaxMode,
		Secure: r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https")}
}
