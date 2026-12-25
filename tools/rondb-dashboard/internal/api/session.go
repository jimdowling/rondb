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
	"crypto/rand"
	"crypto/sha256"
	"sync"
	"time"
)

const (
	sessionMax  = 8 * time.Hour
	sessionIdle = 30 * time.Minute
	maxSessions = 1000

	failureWindow     = 5 * time.Minute
	failuresPerUser   = 10
	failuresPerClient = 30
	maxFailureKeys    = 10000
)

type session struct {
	user          string
	created, used time.Time
}

// sessions live in memory: a restart of the dashboard ends them. They are
// stored by the hash of the id, which only the browser has.
type sessions struct {
	now func() time.Time
	mu  sync.Mutex
	all map[[32]byte]*session
}

func newSessions() *sessions {
	return &sessions{now: time.Now, all: map[[32]byte]*session{}}
}

// create returns "" when there are too many sessions.
func (s *sessions) create(user string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	for k, v := range s.all {
		if v.expired(now) {
			delete(s.all, k)
		}
	}
	if len(s.all) >= maxSessions {
		return ""
	}
	id := rand.Text() + rand.Text()
	s.all[sha256.Sum256([]byte(id))] = &session{user: user, created: now, used: now}
	return id
}

func (v *session) expired(now time.Time) bool {
	return now.Sub(v.created) >= sessionMax || now.Sub(v.used) >= sessionIdle
}

// user returns "" for an unknown or expired session. Only touch extends the
// session: the periodic requests of an open page do not.
func (s *sessions) user(id string, touch bool) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	k := sha256.Sum256([]byte(id))
	v := s.all[k]
	if v == nil {
		return ""
	}
	now := s.now()
	if v.expired(now) {
		delete(s.all, k)
		return ""
	}
	if touch {
		v.used = now
	}
	return v.user
}

func (s *sessions) remove(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.all, sha256.Sum256([]byte(id)))
}

// limiter counts failed logins per account and per client address.
type limiter struct {
	now func() time.Time
	mu  sync.Mutex
	all map[string][]time.Time
}

func newLimiter() *limiter { return &limiter{now: time.Now, all: map[string][]time.Time{}} }

// begin counts an attempt as failed until succeed is called, so that attempts
// at the same time count too. It returns false when there were too many.
func (l *limiter) begin(user, client string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	if len(l.all) >= maxFailureKeys {
		for k := range l.all {
			if len(l.recent(k, now)) == 0 {
				delete(l.all, k)
			}
		}
		if len(l.all) >= maxFailureKeys {
			return false
		}
	}
	u, c := "u"+user, "c"+client
	if len(l.recent(u, now)) >= failuresPerUser || len(l.recent(c, now)) >= failuresPerClient {
		return false
	}
	l.all[u] = append(l.all[u], now)
	l.all[c] = append(l.all[c], now)
	return true
}

func (l *limiter) succeed(user, client string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.all, "u"+user)
	c := "c" + client
	if n := len(l.all[c]); n > 0 {
		l.all[c] = l.all[c][:n-1]
	}
}

func (l *limiter) recent(k string, now time.Time) []time.Time {
	v := l.all[k]
	for len(v) > 0 && now.Sub(v[0]) >= failureWindow {
		v = v[1:]
	}
	if len(v) == 0 {
		delete(l.all, k)
		return nil
	}
	l.all[k] = v
	return v
}
