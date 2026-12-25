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

// Package backup shows the backups in object storage and starts new ones.
//
// The backups themselves are made by a CronJob of the RonDB Helm chart. The
// right to create a job is as good as the right to read every Secret of the
// namespace. Only the agent has it, a process in a container of its own. The
// web server talks to it over a unix socket and can ask for two things that
// take no argument: the list, and a new backup.
package backup

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"time"
)

// States of a Backup and a Job.
const (
	// Complete: the schema and the data of every expected data node are there.
	Complete = "complete"
	// Incomplete: something is missing, and no job works on it.
	Incomplete = "incomplete"
	Running    = "running"
	Failed     = "failed"
)

// Backup is one directory in object storage.
type Backup struct {
	ID    string    `json:"id"`
	State string    `json:"state"`
	Time  time.Time `json:"time"` // of its first file
	Bytes int64     `json:"bytes"`
	Files int       `json:"files"`
	// Schema: the SQL files with users, tables, views and procedures are there.
	Schema bool `json:"schema"`
	// Nodes are the ids of the data nodes with data in it.
	Nodes []int `json:"nodes"`
	// Missing are the ids of data nodes that should be in it.
	Missing []int  `json:"missing"`
	Job     string `json:"job"`
}

// Job is one run that Kubernetes still knows.
type Job struct {
	Name     string     `json:"name"`
	State    string     `json:"state"`
	Manual   bool       `json:"manual"`
	Started  time.Time  `json:"started"`
	Finished *time.Time `json:"finished"`
	// Step is what it does now, or what it failed at.
	Step    string `json:"step"`
	Message string `json:"message"`
}

type List struct {
	At        time.Time  `json:"at"`
	Location  string     `json:"location"`
	Retention string     `json:"retention"`
	Schedule  string     `json:"schedule"`
	Suspended bool       `json:"suspended"`
	Last      *time.Time `json:"last"` // scheduled run
	Backups   []Backup   `json:"backups"`
	Jobs      []Job      `json:"jobs"`
	// Problems say which part of the list could not be read.
	StorageError string `json:"storageError"`
	JobsError    string `json:"jobsError"`
}

var (
	ErrNoAgent = errors.New("backups are not set up")
	ErrBusy    = errors.New("a backup is running already")
)

// Client asks the agent.
type Client struct {
	http *http.Client
}

// NewClient returns nil for an empty socket. A nil Client answers ErrNoAgent.
func NewClient(socket string) *Client {
	if socket == "" {
		return nil
	}
	return &Client{&http.Client{Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return new(net.Dialer).DialContext(ctx, "unix", socket)
		},
		MaxIdleConns: 2,
	}}}
}

func (c *Client) List(ctx context.Context) (*List, error) {
	l := &List{}
	return l, c.call(ctx, http.MethodGet, l)
}

func (c *Client) Start(ctx context.Context) (string, error) {
	var r struct{ Job string }
	err := c.call(ctx, http.MethodPost, &r)
	return r.Job, err
}

func (c *Client) call(ctx context.Context, method string, out any) error {
	if c == nil {
		return ErrNoAgent
	}
	req, err := http.NewRequestWithContext(ctx, method, "http://agent/backups", nil)
	if err != nil {
		return err
	}
	r, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("the backup agent does not answer: %w", err)
	}
	defer r.Body.Close()
	switch r.StatusCode {
	case http.StatusOK:
		return json.NewDecoder(r.Body).Decode(out)
	case http.StatusConflict:
		return ErrBusy
	}
	var e struct{ Error string }
	if json.NewDecoder(r.Body).Decode(&e) != nil || e.Error == "" {
		e.Error = r.Status
	}
	return errors.New(e.Error)
}
