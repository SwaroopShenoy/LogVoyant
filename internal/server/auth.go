package server

import (
	"crypto/rand"
	"crypto/subtle"
	"errors"
	"net/http"
	"time"
)

// The UI and API scripts prove they may use the API with a token. A header is
// used rather than a cookie, because browsers send 127.0.0.1 cookies to every
// port, including another user's server.
const tokenHeader = "X-Logvoyant-Token"

var errNoToken = errors.New("open the link that LogVoyant printed in its terminal; it changes on every start")

func equal(a, b string) bool {
	return a != "" && subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}

// authed requires the token. EventSource cannot set headers, so GET requests
// may pass it as a query parameter.
func (s *Server) authed(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		given := r.Header.Get(tokenHeader)
		if given == "" && r.Method == http.MethodGet {
			given = r.URL.Query().Get("token")
		}
		if !equal(given, s.token) {
			fail(w, http.StatusUnauthorized, errNoToken)
			return
		}
		next(w, r)
	}
}

// LaunchTicket returns a short-lived, single-use stand-in for the token. It is
// for the command line that opens the browser, which other users may see.
func (s *Server) LaunchTicket() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ticket, s.ticketExpires = rand.Text(), time.Now().Add(time.Minute)
	return s.ticket
}

// handleLogin exchanges a launch ticket for the token.
func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Ticket string `json:"ticket"`
	}
	if !decode(w, r, &req) {
		return
	}
	s.mu.Lock()
	ok := equal(req.Ticket, s.ticket) && time.Now().Before(s.ticketExpires)
	if ok {
		s.ticket = ""
	}
	s.mu.Unlock()
	if !ok {
		fail(w, http.StatusUnauthorized, errNoToken)
		return
	}
	respond(w, http.StatusOK, map[string]string{"token": s.token})
}
