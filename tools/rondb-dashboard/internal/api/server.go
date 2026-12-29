/*
   Copyright (c) 2026, 2026, Hopsworks and/or its affiliates.

   This program is free software; you can redistribute it and/or modify
   it under the terms of the GNU General Public License, version 2.0,
   as published by the Free Software Foundation.

   This program is designed to work with certain software (including
   but not limited to OpenSSL) that is licensed under separate terms,
   as designated in a particular file or component or in included license
   documentation.  The authors of MySQL hereby grant you an additional
   permission to link the program and your derivative works with the
   separately licensed software that they have either included with
   the program or referenced in the documentation.

   This program is distributed in the hope that it will be useful,
   but WITHOUT ANY WARRANTY; without even the implied warranty of
   MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE.  See the
   GNU General Public License, version 2.0, for more details.

   You should have received a copy of the GNU General Public License
   along with this program; if not, write to the Free Software
   Foundation, Inc., 51 Franklin St, Fifth Floor, Boston, MA 02110-1301  USA
*/

// Package api serves the UI and its data.
package api

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/logicalclocks/rondb/tools/rondb-dashboard/internal/backup"
	"github.com/logicalclocks/rondb/tools/rondb-dashboard/internal/collector"
	"github.com/logicalclocks/rondb/tools/rondb-dashboard/internal/config"
	"github.com/logicalclocks/rondb/tools/rondb-dashboard/internal/sources"
)

const (
	cacheFor = 5 * time.Second
	// loginTakes hides whether an account is on the list: without it, only
	// listed accounts would wait for MySQL.
	loginTakes    = 700 * time.Millisecond
	contentPolicy = "default-src 'none'; script-src 'self'; style-src 'self'; " +
		"img-src 'self' data:; font-src 'self'; connect-src 'self'; form-action 'self'; base-uri 'none'; frame-ancestors 'none'"
)

type Server struct {
	cfg       *config.Config
	collector *collector.Collector
	cluster   sources.Cluster
	ui        fs.FS
	version   string
	demo      bool
	sessions  *sessions
	limiter   *limiter
	cache     cache
}

func New(cfg *config.Config, col *collector.Collector, cluster sources.Cluster, ui fs.FS, version string, demo bool) *Server {
	return &Server{cfg: cfg, collector: col, cluster: cluster, ui: ui, version: version, demo: demo,
		sessions: newSessions(), limiter: newLimiter(), cache: cache{entries: map[string]*entry{}}}
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte("ok\n")) })
	mux.HandleFunc("POST /api/login", s.login)
	mux.HandleFunc("POST /api/logout", s.logout)
	for name, h := range map[string]func(*http.Request) (any, error){
		"me": s.me, "overview": s.overview, "topology": s.topology, "nodes": s.nodes,
		"mysql": s.mysql, "rest": s.rest, "slow-scans": s.slowScans, "tables": s.tables,
		"heatmap": s.heatmap, "transactions": s.transactions, "events": s.events,
		"quotas": s.quotas, "backups": s.backups, "sync": s.sync, "ttl": s.ttl,
	} {
		mux.HandleFunc("GET /api/"+name, s.authenticated(h))
	}
	mux.HandleFunc("POST /api/quotas", s.change(s.setQuota))
	mux.HandleFunc("POST /api/backups", s.change(s.startBackup))
	mux.HandleFunc("/api/", func(w http.ResponseWriter, _ *http.Request) { fail(w, http.StatusNotFound, "not found") })
	mux.HandleFunc("/", s.static)
	return headers(mux)
}

func headers(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", contentPolicy)
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Cross-Origin-Opener-Policy", "same-origin")
		h.Set("Cross-Origin-Resource-Policy", "same-origin")
		h.Set("Cache-Control", "no-store")
		if r.TLS != nil {
			h.Set("Strict-Transport-Security", "max-age=31536000")
		}
		next.ServeHTTP(w, r)
	})
}

// cookie has the __Host- prefix with TLS, which ties it to this host. Plain
// HTTP is only served on a loopback address, where Secure cannot be used in
// every browser.
func (s *Server) cookie(r *http.Request, value string) *http.Cookie {
	c := &http.Cookie{Name: "rondb-dashboard", Value: value, Path: "/", HttpOnly: true, SameSite: http.SameSiteStrictMode}
	if r.TLS != nil {
		c.Name, c.Secure = "__Host-rondb-dashboard", true
	}
	return c
}

func (s *Server) sessionID(r *http.Request) string {
	c, err := r.Cookie(s.cookie(r, "").Name)
	if err != nil {
		return ""
	}
	return c.Value
}

type userKey struct{}

func (s *Server) authenticated(h func(*http.Request) (any, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		// The UI marks the requests that it repeats by itself.
		user := s.sessions.user(s.sessionID(r), r.Header.Get("X-Refresh") == "")
		if user == "" {
			fail(w, http.StatusUnauthorized, "log in first")
			return
		}
		v, err := h(r.WithContext(context.WithValue(r.Context(), userKey{}, user)))
		if err != nil {
			var b badRequest
			if errors.As(err, &b) {
				fail(w, http.StatusBadRequest, err.Error())
				return
			}
			fail(w, http.StatusServiceUnavailable, err.Error())
			return
		}
		reply(w, http.StatusOK, v)
	}
}

// change is for requests that change the cluster.
func (s *Server) change(h func(user, client string, r *http.Request) (any, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !sameOrigin(r) {
			fail(w, http.StatusForbidden, "request from another site")
			return
		}
		user := s.sessions.user(s.sessionID(r), true)
		if user == "" {
			fail(w, http.StatusUnauthorized, "log in first")
			return
		}
		client := s.client(r)
		if !s.cfg.MayChange(user) {
			slog.Warn("change refused", "user", user, "client", client, "path", r.URL.Path)
			fail(w, http.StatusForbidden, "This account may only look. The administrators of the dashboard are in its configuration.")
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 4096)
		v, err := h(user, client, r)
		var b badRequest
		switch {
		case errors.As(err, &b):
			fail(w, http.StatusBadRequest, err.Error())
		case errors.Is(err, sources.ErrChanged) || errors.Is(err, backup.ErrBusy):
			fail(w, http.StatusConflict, err.Error())
		case err != nil:
			fail(w, http.StatusBadGateway, err.Error())
		default:
			reply(w, http.StatusOK, v)
		}
	}
}

type badRequest string

func (b badRequest) Error() string { return string(b) }

func (s *Server) me(r *http.Request) (any, error) {
	return map[string]any{"user": r.Context().Value(userKey{}), "cluster": s.cfg.ClusterName, "version": s.version,
		"demo": s.demo, "management": len(s.cfg.Management.Addresses) > 0, "rest": len(s.cfg.REST.Addresses) > 0,
		"lakeSync": len(s.cfg.LakeSync.Addresses) > 0,
		"admin":    s.cfg.MayChange(r.Context().Value(userKey{}).(string)), "backups": s.cfg.Backups.Socket != ""}, nil
}

func (s *Server) login(w http.ResponseWriter, r *http.Request) {
	if !sameOrigin(r) {
		fail(w, http.StatusForbidden, "request from another site")
		return
	}
	var in struct{ User, Password string }
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&in); err != nil {
		fail(w, http.StatusBadRequest, "malformed request")
		return
	}
	client := s.client(r)
	if !s.limiter.begin(in.User, client) {
		fail(w, http.StatusTooManyRequests, "Too many failed logins. Try again in a few minutes.")
		return
	}
	done := time.After(loginTakes)
	err := sources.ErrLoginRefused
	if s.cfg.MayLogin(in.User) && in.Password != "" {
		ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
		err = s.cluster.Login(ctx, in.User, in.Password)
		cancel()
	}
	if errors.Is(err, sources.ErrLoginRefused) {
		<-done
		slog.Warn("login refused", "user", in.User, "client", client)
		fail(w, http.StatusUnauthorized, "The login was refused. The account must be a MySQL account that the dashboard allows.")
		return
	}
	if err != nil {
		<-done
		slog.Error("login not possible", "error", err)
		fail(w, http.StatusServiceUnavailable, "No MySQL server answers, so logins cannot be checked now.")
		return
	}
	id := s.sessions.create(in.User)
	if id == "" {
		fail(w, http.StatusServiceUnavailable, "Too many sessions.")
		return
	}
	s.limiter.succeed(in.User, client)
	slog.Info("login", "user", in.User, "client", client)
	http.SetCookie(w, s.cookie(r, id))
	reply(w, http.StatusOK, map[string]string{"user": in.User})
}

func (s *Server) logout(w http.ResponseWriter, r *http.Request) {
	if !sameOrigin(r) {
		fail(w, http.StatusForbidden, "request from another site")
		return
	}
	s.sessions.remove(s.sessionID(r))
	c := s.cookie(r, "")
	c.MaxAge = -1
	http.SetCookie(w, c)
	reply(w, http.StatusOK, struct{}{})
}

// client is the address that failed logins are counted for and that is logged.
func (s *Server) client(r *http.Request) string {
	host, _, _ := net.SplitHostPort(r.RemoteAddr)
	if !s.cfg.BehindProxy {
		return host
	}
	v := r.Header.Values("X-Forwarded-For")
	if len(v) == 0 {
		return host
	}
	// The entries before the last one are what the client sent.
	last := v[len(v)-1]
	last = strings.TrimSpace(last[strings.LastIndex(last, ",")+1:])
	if a, err := netip.ParseAddrPort(last); err == nil {
		return a.Addr().String()
	}
	if ip, err := netip.ParseAddr(last); err == nil {
		return ip.String()
	}
	return host
}

// sameOrigin requires the Origin header, which browsers send with every POST.
func sameOrigin(r *http.Request) bool {
	u, err := url.Parse(r.Header.Get("Origin"))
	return err == nil && u.Host != "" && strings.EqualFold(u.Host, r.Host)
}

func (s *Server) static(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		fail(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	p := strings.TrimPrefix(path.Clean(r.URL.Path), "/")
	if strings.HasPrefix(p, "assets/") {
		// The names of these files contain a hash of their content.
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	} else if p != "favicon.svg" {
		p = "index.html"
	}
	if f, err := fs.Stat(s.ui, p); err != nil || f.IsDir() {
		w.Header().Set("Cache-Control", "no-store")
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	http.ServeFileFS(w, r, s.ui, p)
}

func reply(w http.ResponseWriter, status int, v any) {
	b, err := json.Marshal(v)
	if err != nil {
		slog.Error("reply", "error", err)
		status, b = http.StatusInternalServerError, []byte(`{"error":"internal error"}`)
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	w.Write(b)
}

func fail(w http.ResponseWriter, status int, msg string) {
	reply(w, status, map[string]string{"error": msg})
}

// minutes reads the time range of a request.
func minutes(r *http.Request, def, most int) (time.Duration, error) {
	v := r.URL.Query().Get("minutes")
	if v == "" {
		return time.Duration(def) * time.Minute, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 1 || n > most {
		return 0, badRequest("minutes must be a number from 1 to " + strconv.Itoa(most))
	}
	return time.Duration(n) * time.Minute, nil
}

// cache lets requests for the same data share one query to the cluster.
type cache struct {
	mu      sync.Mutex
	entries map[string]*entry
}

// drop makes the next request read again.
func (c *cache) drop(key string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.entries, key)
}

type entry struct {
	done chan struct{}
	at   time.Time
	val  any
	err  error
}

// cached calls load at most once per cacheFor and key. load does not end with
// the request that started it, since others can wait for it.
func cached[T any](c *cache, ctx context.Context, key string, load func(context.Context) (T, error)) (T, error) {
	c.mu.Lock()
	e := c.entries[key]
	if e != nil {
		select {
		case <-e.done:
			if time.Since(e.at) > cacheFor {
				e = nil
			}
		default:
		}
	}
	if e == nil {
		e = &entry{done: make(chan struct{})}
		c.entries[key] = e
		go func(e *entry) {
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			v, err := load(ctx)
			e.val, e.err, e.at = v, err, time.Now()
			close(e.done)
		}(e)
	}
	c.mu.Unlock()
	var zero T
	select {
	case <-ctx.Done():
		return zero, ctx.Err()
	case <-e.done:
	}
	if e.err != nil {
		return zero, e.err
	}
	return e.val.(T), nil
}
