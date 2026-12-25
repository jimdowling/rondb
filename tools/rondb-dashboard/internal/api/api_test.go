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

package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"github.com/logicalclocks/rondb/tools/rondb-dashboard/internal/collector"
	"github.com/logicalclocks/rondb/tools/rondb-dashboard/internal/demo"
	"github.com/logicalclocks/rondb/tools/rondb-dashboard/internal/sources"
)

func newServer(t *testing.T, scenario string) (*Server, *httptest.Server) {
	t.Helper()
	d, err := demo.New(scenario)
	if err != nil {
		t.Fatal(err)
	}
	cfg := demo.Config("127.0.0.1:0")
	col := collector.New(cfg, d)
	col.Prefill(context.Background(), 5*time.Minute, d.SetClock)
	s := New(cfg, col, d, fstest.MapFS{"index.html": {Data: []byte("page")}, "assets/a.js": {Data: []byte("js")}}, "test", true)
	h := httptest.NewServer(s.Handler())
	t.Cleanup(h.Close)
	return s, h
}

func login(t *testing.T, h *httptest.Server, origin, user, password string) *http.Response {
	t.Helper()
	b, _ := json.Marshal(map[string]string{"user": user, "password": password})
	r, _ := http.NewRequest("POST", h.URL+"/api/login", strings.NewReader(string(b)))
	if origin != "" {
		r.Header.Set("Origin", origin)
	}
	resp, err := h.Client().Do(r)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	return resp
}

func get(t *testing.T, h *httptest.Server, path string, c *http.Cookie) (int, map[string]any) {
	t.Helper()
	r, _ := http.NewRequest("GET", h.URL+path, nil)
	if c != nil {
		r.AddCookie(c)
	}
	resp, err := h.Client().Do(r)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var v map[string]any
	json.NewDecoder(resp.Body).Decode(&v)
	return resp.StatusCode, v
}

var dataPages = []string{"me", "overview", "topology", "nodes", "mysql", "rest", "slow-scans", "tables", "heatmap", "transactions", "events"}

func TestEveryPageNeedsALogin(t *testing.T) {
	_, h := newServer(t, "healthy")
	for _, p := range dataPages {
		for _, c := range []*http.Cookie{nil, {Name: "rondb-dashboard", Value: "guess"}, {Name: "rondb-dashboard", Value: ""}} {
			if code, _ := get(t, h, "/api/"+p, c); code != http.StatusUnauthorized {
				t.Errorf("%s without a session: %d", p, code)
			}
		}
	}
	if code, _ := get(t, h, "/api/other", nil); code != http.StatusNotFound {
		t.Errorf("unknown page: %d", code)
	}
}

func TestLogin(t *testing.T) {
	s, h := newServer(t, "healthy")
	resp := login(t, h, h.URL, demo.User, demo.Password)
	if resp.StatusCode != http.StatusOK || len(resp.Cookies()) != 1 {
		t.Fatalf("status %d", resp.StatusCode)
	}
	c := resp.Cookies()[0]
	if !c.HttpOnly || c.SameSite != http.SameSiteStrictMode {
		t.Errorf("cookie %+v", c)
	}
	for _, p := range dataPages {
		if code, v := get(t, h, "/api/"+p, c); code != http.StatusOK {
			t.Errorf("%s: %d %v", p, code, v)
		}
	}
	for _, q := range []string{"overview?minutes=0", "overview?minutes=61", "heatmap?minutes=x", "heatmap?metric=x", "events?after=x"} {
		if code, _ := get(t, h, "/api/"+q, c); code != http.StatusBadRequest {
			t.Errorf("%s: %d", q, code)
		}
	}
	for name, l := range map[string][3]string{
		"wrong password":     {h.URL, demo.User, "x"},
		"no password":        {h.URL, demo.User, ""},
		"not on the list":    {h.URL, "root", demo.Password},
		"collector account":  {h.URL, "dashboard", demo.Password},
		"from another site":  {"https://evil.example", demo.User, demo.Password},
		"without an origin":  {"", demo.User, demo.Password},
		"with a null origin": {"null", demo.User, demo.Password},
	} {
		if resp := login(t, h, l[0], l[1], l[2]); resp.StatusCode == http.StatusOK || len(resp.Cookies()) > 0 {
			t.Errorf("%s: %d", name, resp.StatusCode)
		}
	}

	s.cfg.AllowedUsers = nil
	if resp := login(t, h, h.URL, demo.User, demo.Password); resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("empty list: %d", resp.StatusCode)
	}

	r, _ := http.NewRequest("POST", h.URL+"/api/logout", nil)
	r.Header.Set("Origin", h.URL)
	r.AddCookie(c)
	if resp, err := h.Client().Do(r); err != nil || resp.StatusCode != http.StatusOK {
		t.Fatal(err)
	}
	if code, _ := get(t, h, "/api/me", c); code != http.StatusUnauthorized {
		t.Errorf("after the logout: %d", code)
	}
}

func TestWithoutMySQLServers(t *testing.T) {
	s, h := newServer(t, "nosql")
	c := &http.Cookie{Name: "rondb-dashboard", Value: s.sessions.create("demo")}
	code, v := get(t, h, "/api/overview", c)
	if code != http.StatusOK || v["verdict"] != "degraded" {
		t.Errorf("%d %v", code, v["verdict"])
	}
	if n := v["dataNodes"].(map[string]any)["ready"]; n != 4.0 {
		t.Errorf("the management servers report %v data nodes", n)
	}
	if code, _ := get(t, h, "/api/tables", c); code != http.StatusServiceUnavailable {
		t.Errorf("tables: %d", code)
	}
}

func TestSessionsEnd(t *testing.T) {
	s := newSessions()
	now := time.Unix(1_800_000_000, 0)
	s.now = func() time.Time { return now }
	id := s.create("a")
	now = now.Add(sessionIdle - time.Second)
	if s.user(id, false) != "a" {
		t.Fatal("ended early")
	}
	now = now.Add(time.Second)
	if s.user(id, true) != "" {
		t.Error("the refresh of an open page kept the session alive")
	}
	id = s.create("a")
	for range int(sessionMax/time.Minute) - 1 {
		now = now.Add(time.Minute)
		if s.user(id, true) == "" {
			t.Fatal("ended although used")
		}
	}
	now = now.Add(time.Minute)
	if s.user(id, true) != "" {
		t.Error("lives longer than the maximum")
	}
}

func TestLimiter(t *testing.T) {
	l := newLimiter()
	now := time.Unix(1_800_000_000, 0)
	l.now = func() time.Time { return now }
	for range failuresPerUser {
		if !l.begin("a", "1") {
			t.Fatal("refused early")
		}
	}
	if l.begin("a", "2") {
		t.Error("another address gets around the limit of the account")
	}
	if !l.begin("b", "1") {
		t.Error("another account is refused")
	}
	for i := range failuresPerClient {
		l.begin(string(rune('c'+i)), "1")
	}
	if l.begin("z", "1") {
		t.Error("no limit per address")
	}
	now = now.Add(failureWindow)
	if !l.begin("a", "1") {
		t.Error("the limit does not end")
	}
	for range 100 {
		l.begin("ok", "9")
		l.succeed("ok", "9")
	}
	if !l.begin("ok", "9") {
		t.Error("successful logins count")
	}
}

func TestStaticFiles(t *testing.T) {
	_, h := newServer(t, "healthy")
	for path, want := range map[string]int{"/": 200, "/index.html": 0, "/assets/a.js": 200, "/assets/": 200, "/assets/none.js": 404, "/healthz": 200} {
		resp, err := h.Client().Get(h.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if path == "/assets/" && string(body) != "page" {
			t.Errorf("%s lists files: %s", path, body)
		}
		if want != 0 && resp.StatusCode != want {
			t.Errorf("%s: %d", path, resp.StatusCode)
		}
		if p := resp.Header.Get("Content-Security-Policy"); !strings.Contains(p, "default-src 'none'") || strings.Contains(p, "unsafe") {
			t.Errorf("%s: policy %q", path, p)
		}
	}
}

func TestRequestsShareAQuery(t *testing.T) {
	c := &cache{entries: map[string]*entry{}}
	var calls atomic.Int32
	release := make(chan struct{})
	load := func(context.Context) (int, error) {
		calls.Add(1)
		<-release
		return 7, nil
	}
	gone, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := cached(c, gone, "k", load); !errors.Is(err, context.Canceled) {
		t.Error(err)
	}
	results := make(chan int, 5)
	for range 5 {
		go func() {
			v, _ := cached(c, context.Background(), "k", load)
			results <- v
		}()
	}
	close(release)
	for range 5 {
		if v := <-results; v != 7 {
			t.Errorf("got %d", v)
		}
	}
	if calls.Load() != 1 {
		t.Errorf("%d queries", calls.Load())
	}
}

func TestMergeStatements(t *testing.T) {
	at := time.Unix(1_800_000_000, 0)
	row := func(digest string, count, total, most float64, first time.Time) sources.Statement {
		return sources.Statement{Schema: "s", Digest: digest, Count: count, TotalMs: total, MaxMs: most, FirstSeen: first, LastSeen: first}
	}
	all := []sources.ServerStatements{
		{Server: sources.Server{Name: "a"}, Rows: []sources.Statement{row("1", 10, 100, 50, at), row("", 99, 1e9, 1, at)}},
		{Server: sources.Server{Name: "b"}, Rows: []sources.Statement{row("1", 30, 100, 70, at.Add(-time.Hour)), row("2", 1, 900, 900, at)}},
	}
	m := mergeStatements(all, "")
	if len(m) != 2 || m[0].Digest != "2" {
		t.Fatalf("%+v", m)
	}
	if x := m[1]; x.Count != 40 || x.MeanMs != 5 || x.MaxMs != 70 || !x.First.Equal(at.Add(-time.Hour)) || len(x.Servers) != 2 {
		t.Errorf("%+v", x)
	}
	if m := mergeStatements(all, "a"); len(m) != 1 || m[0].Count != 10 {
		t.Errorf("%+v", m)
	}
}
