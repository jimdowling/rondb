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
	"github.com/logicalclocks/rondb/tools/rondb-dashboard/internal/config"
	"github.com/logicalclocks/rondb/tools/rondb-dashboard/internal/demo"
	"github.com/logicalclocks/rondb/tools/rondb-dashboard/internal/mgm"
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

var dataPages = []string{"me", "overview", "topology", "nodes", "mysql", "rest", "slow-scans", "tables", "heatmap", "transactions", "events", "quotas", "backups", "sync", "ttl"}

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

func TestClientBehindAProxy(t *testing.T) {
	for _, x := range []struct {
		behind bool
		header []string
		want   string
	}{
		{false, []string{"203.0.113.7"}, "10.0.0.1"},
		{true, nil, "10.0.0.1"},
		{true, []string{"203.0.113.7"}, "203.0.113.7"},
		{true, []string{"198.51.100.1, 203.0.113.7"}, "203.0.113.7"},
		{true, []string{"198.51.100.1", "203.0.113.7"}, "203.0.113.7"},
		{true, []string{"203.0.113.7, junk"}, "10.0.0.1"},
		{true, []string{"2001:DB8::1"}, "2001:db8::1"},
		{true, []string{"203.0.113.7:4711"}, "203.0.113.7"},
	} {
		s := &Server{cfg: &config.Config{BehindProxy: x.behind}}
		r := httptest.NewRequest("POST", "/api/login", nil)
		r.RemoteAddr = "10.0.0.1:5000"
		for _, h := range x.header {
			r.Header.Add("X-Forwarded-For", h)
		}
		if got := s.client(r); got != x.want {
			t.Errorf("behind=%v %q: %s, want %s", x.behind, x.header, got, x.want)
		}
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

func post(t *testing.T, h *httptest.Server, path, origin, body string, c *http.Cookie) (int, map[string]any) {
	t.Helper()
	r, _ := http.NewRequest("POST", h.URL+path, strings.NewReader(body))
	r.Header.Set("Origin", origin)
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

func limitsOf(t *testing.T, h *httptest.Server, c *http.Cookie, kind, name string) any {
	t.Helper()
	_, v := get(t, h, "/api/quotas", c)
	for _, x := range v[kind].([]any) {
		if r := x.(map[string]any); r["name"] == name {
			return r["limits"].(map[string]any)["ratePerSec"]
		}
	}
	return nil
}

func TestOnlyAdministratorsChangeSomething(t *testing.T) {
	s, h := newServer(t, "healthy")
	c := login(t, h, h.URL, demo.User, demo.Password).Cookies()[0]
	const create = `{"kind":"user","name":"ann","before":null,"after":{"ratePerSec":5}}`
	for _, p := range []struct{ path, body string }{{"/api/quotas", create}, {"/api/backups", ""}} {
		if code, _ := post(t, h, p.path, h.URL, p.body, nil); code != http.StatusUnauthorized {
			t.Errorf("%s without a session: %d", p.path, code)
		}
		if code, _ := post(t, h, p.path, "https://evil.example", p.body, c); code != http.StatusForbidden {
			t.Errorf("%s from another site: %d", p.path, code)
		}
		s.cfg.AdminUsers = nil
		if code, _ := post(t, h, p.path, h.URL, p.body, c); code != http.StatusForbidden {
			t.Errorf("%s by a reader: %d", p.path, code)
		}
		if _, me := get(t, h, "/api/me", c); me["admin"] != false {
			t.Error("a reader is shown the controls")
		}
		s.cfg.AdminUsers = []string{demo.User}
	}
	if limitsOf(t, h, c, "users", "ann") != nil {
		t.Error("a refused change was made")
	}
}

func TestChangeLimits(t *testing.T) {
	_, h := newServer(t, "healthy")
	c := login(t, h, h.URL, demo.User, demo.Password).Cookies()[0]
	for _, step := range []struct {
		name, body string
		code       int
		rate       any
	}{
		{"create", `{"kind":"user","name":"ann","before":null,"after":{"ratePerSec":5}}`, 200, 5.0},
		{"create again", `{"kind":"user","name":"ann","before":null,"after":{"ratePerSec":6}}`, 409, 5.0},
		{"change what is not so any more", `{"kind":"user","name":"ann","before":{"ratePerSec":4},"after":{"ratePerSec":6}}`, 409, 5.0},
		{"change", `{"kind":"user","name":"ann","before":{"ratePerSec":5},"after":{"ratePerSec":7}}`, 200, 7.0},
		{"no limits is not a removal", `{"kind":"user","name":"ann","before":{"ratePerSec":7},"after":{}}`, 400, 7.0},
		{"neither", `{"kind":"user","name":"ann","before":{"ratePerSec":7}}`, 400, 7.0},
		{"both", `{"kind":"user","name":"ann","before":{"ratePerSec":7},"after":{"ratePerSec":1},"remove":true}`, 400, 7.0},
		{"unknown field", `{"kind":"user","name":"ann","before":{"ratePerSec":7},"after":{"rate":1}}`, 400, 7.0},
		{"negative", `{"kind":"user","name":"ann","before":{"ratePerSec":7},"after":{"ratePerSec":-1}}`, 400, 7.0},
		{"the value that means unchanged", `{"kind":"user","name":"ann","before":{"ratePerSec":7},"after":{"ratePerSec":4294967040}}`, 400, 7.0},
		{"memory of a user", `{"kind":"user","name":"ann","before":{"ratePerSec":7},"after":{"memoryMb":1}}`, 400, 7.0},
		{"transactions of a user", `{"kind":"user","name":"ann","before":{"ratePerSec":7},"after":{"transactions":1}}`, 400, 7.0},
		{"complex queries", `{"kind":"user","name":"ann","before":{"ratePerSec":7},"after":{"ratePerSec":7,"complexQueries":1}}`, 400, 7.0},
		{"more than one value", `{"kind":"user","name":"ann","before":{"ratePerSec":7},"after":{"ratePerSec":1}} {}`, 400, 7.0},
		{"kind", `{"kind":"x","name":"ann","before":null,"after":{"ratePerSec":1}}`, 400, 7.0},
		{"name", `{"kind":"user","name":"ann\nstop all","before":null,"after":{"ratePerSec":1}}`, 400, 7.0},
		{"large", `{"kind":"user","name":"` + strings.Repeat("a", 5000) + `"}`, 400, 7.0},
		{"remove", `{"kind":"user","name":"ann","before":{"ratePerSec":7},"remove":true}`, 200, nil},
	} {
		if code, v := post(t, h, "/api/quotas", h.URL, step.body, c); code != step.code {
			t.Errorf("%s: %d %v", step.name, code, v)
		}
		if rate := limitsOf(t, h, c, "users", "ann"); rate != step.rate {
			t.Errorf("%s: the rate is %v", step.name, rate)
		}
	}
}

func TestAPIKeysAreNotShown(t *testing.T) {
	_, h := newServer(t, "healthy")
	s, _ := newServer(t, "healthy")
	const secret = "s_-!short"
	key := "AbCdEfGh12345678." + secret
	if err := s.cluster.ChangeQuota(context.Background(), mgm.User, key, nil, &mgm.Limits{RatePerSec: 1}); err != nil {
		t.Fatal(err)
	}
	v, err := s.quotas(httptest.NewRequest("GET", "/", nil))
	b, _ := json.Marshal(v)
	if err != nil || strings.Contains(string(b), secret) || !strings.Contains(string(b), `"AbCdEfGh12345678.***"`) {
		t.Errorf("%s %v", b, err)
	}
	c := login(t, h, h.URL, demo.User, demo.Password).Cookies()[0]
	if code, _ := post(t, h, "/api/quotas", h.URL, `{"kind":"user","name":"`+key+`","before":null,"after":{"ratePerSec":1}}`, c); code != http.StatusBadRequest {
		t.Errorf("a key as a name: %d", code)
	}
}

func TestStartBackup(t *testing.T) {
	_, h := newServer(t, "healthy")
	c := login(t, h, h.URL, demo.User, demo.Password).Cookies()[0]
	code, v := post(t, h, "/api/backups", h.URL, "", c)
	if code != http.StatusOK || v["job"] == "" {
		t.Fatalf("%d %v", code, v)
	}
	if code, _ := post(t, h, "/api/backups", h.URL, "", c); code != http.StatusConflict {
		t.Errorf("a second one: %d", code)
	}
	if _, l := get(t, h, "/api/backups", c); l["jobs"].([]any)[0].(map[string]any)["state"] != "running" {
		t.Errorf("%v", l["jobs"])
	}
}

func TestCopiesAndTTL(t *testing.T) {
	_, h := newServer(t, "degraded")
	c := login(t, h, h.URL, demo.User, demo.Password).Cookies()[0]
	_, v := get(t, h, "/api/sync", c)
	states := map[string]any{}
	for _, x := range v["tables"].([]any) {
		x := x.(map[string]any)
		states[x["name"].(string)] = x["state"]
	}
	for name, want := range map[string]string{"shop.orders": "following", "shop.stock": "failing", "features.profiles_1": "current", "shop.invoices": "loading"} {
		if states[name] != want {
			t.Errorf("%s is %v, want %s", name, states[name], want)
		}
	}
	for path, want := range map[string]int{"ttl": 200, "ttl?minutes=1440&database=shop&table=carts": 200, "ttl?minutes=7": 400, "ttl?database=shop": 400, "sync?minutes=61": 400} {
		if code, _ := get(t, h, "/api/"+path, c); code != want {
			t.Errorf("%s: %d, want %d", path, code, want)
		}
	}
	_, all := get(t, h, "/api/ttl", c)
	_, one := get(t, h, "/api/ttl?database=shop&table=carts", c)
	sum := func(v map[string]any) (n float64) {
		for _, x := range v["series"].(map[string]any)["values"].(map[string]any)["rows"].([]any) {
			if x != nil {
				n += x.(float64)
			}
		}
		return n
	}
	if a, b := sum(all), sum(one); b == 0 || a <= b {
		t.Errorf("rows of all tables: %v, of one: %v", a, b)
	}
}
