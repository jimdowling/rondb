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

package collector

import (
	"context"
	"regexp"
	"strconv"
	"time"
)

// Event is one line of the cluster log. The time is the one of its receipt:
// the management server does not send one.
type Event struct {
	Seq    int64     `json:"seq"`
	Time   time.Time `json:"time"`
	Node   int       `json:"node"` // 0 when the line names none
	Text   string    `json:"text"`
	Server string    `json:"server"`
	// Gap marks a line of the dashboard itself: events before it may be missing.
	Gap bool `json:"gap"`
}

type events struct {
	seq    int64
	list   []Event
	server string // connected to, empty when not
	err    string
}

var nodeOfLine = regexp.MustCompile(`^Node (\d+): `)

func (c *Collector) addEvent(e Event) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.events.seq++
	e.Seq, e.Time = c.events.seq, c.now().UTC()
	c.events.list = append(c.events.list, e)
	if n := len(c.events.list); n > eventsKept+500 {
		c.events.list = append([]Event(nil), c.events.list[n-eventsKept:]...)
	}
}

func (c *Collector) runEvents(ctx context.Context) {
	wait := time.Second
	for ctx.Err() == nil {
		err := c.cluster.Listen(ctx, func(server string) {
			wait = time.Second
			c.mu.Lock()
			first := c.events.seq == 0
			c.events.server, c.events.err = server, ""
			c.mu.Unlock()
			text := "Connected to " + server + ". Events since the last connection were not received."
			if first {
				text = "Connected to " + server + ". Earlier events are in the log of the management server."
			}
			c.addEvent(Event{Server: server, Text: text, Gap: true})
		}, func(server, line string) {
			e := Event{Server: server, Text: line}
			if m := nodeOfLine.FindStringSubmatch(line); m != nil {
				e.Node, _ = strconv.Atoi(m[1])
				e.Text = line[len(m[0]):]
			}
			c.addEvent(e)
		})
		c.mu.Lock()
		c.events.server = ""
		if err != nil {
			c.events.err = err.Error()
		}
		c.mu.Unlock()
		select {
		case <-ctx.Done():
		case <-time.After(wait):
		}
		wait = min(2*wait, time.Minute)
	}
}

// Events returns the lines after seq, oldest first, the server they come
// from and why there is none.
func (c *Collector) Events(after int64) (list []Event, server, err string) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	list = []Event{}
	for _, e := range c.events.list {
		if e.Seq > after {
			list = append(list, e)
		}
	}
	return list, c.events.server, c.events.err
}
