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

// Package config reads and checks the configuration file of the dashboard.
package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"slices"
	"strings"
)

// TLS says how to connect to a tier of servers. The certificate of the server
// is always verified when TLS is enabled.
type TLS struct {
	Enabled bool `json:"enabled"`
	// CAFile is a PEM file. Empty means the CAs of the system.
	CAFile string `json:"caFile"`
	// ServerName is verified instead of the address, which is needed when a
	// name resolves to several servers.
	ServerName     string `json:"serverName"`
	ClientCertFile string `json:"clientCertFile"`
	ClientKeyFile  string `json:"clientKeyFile"`
}

// Tier is one kind of server.
type Tier struct {
	// Addresses are host:port. A host that resolves to several addresses
	// stands for one server per address.
	Addresses []string `json:"addresses"`
	// Expected is the number of servers there should be.
	Expected int `json:"expected"`
	TLS      TLS `json:"tls"`
}

type MySQL struct {
	Tier
	// User is the collector account, see README.md for its grants.
	User         string `json:"user"`
	PasswordFile string `json:"passwordFile"`
}

type DataNodes struct {
	NodeGroups     int `json:"nodeGroups"`
	ActiveReplicas int `json:"activeReplicas"`
}

type Config struct {
	ClusterName string `json:"clusterName"`
	Listen      string `json:"listen"`
	CertFile    string `json:"certFile"`
	KeyFile     string `json:"keyFile"`
	// AllowPlainHTTP permits to listen without a certificate, on a loopback
	// address only.
	AllowPlainHTTP bool `json:"allowPlainHttp"`
	// BehindProxy takes the address of the client from the last entry of
	// X-Forwarded-For. Only for a proxy that sets it and that nobody can
	// bypass, since clients can send the header too.
	BehindProxy bool `json:"behindProxy"`
	// AllowedUsers are the MySQL accounts that may log in. Empty admits nobody.
	AllowedUsers []string `json:"allowedUsers"`
	// AdminUsers are those of AllowedUsers that may also change quotas and
	// start backups. Empty makes the dashboard read-only.
	AdminUsers []string `json:"adminUsers"`

	DataNodes DataNodes `json:"dataNodes"`
	// Management and REST are optional sources: without addresses the
	// dashboard does not connect to them.
	Management Tier  `json:"management"`
	MySQL      MySQL `json:"mysql"`
	REST       Tier  `json:"rest"`
	// LakeSync is optional too.
	LakeSync LakeSync `json:"lakeSync"`
	// Backups is optional: without a socket there is no backup agent.
	Backups Backups `json:"backups"`
}

// LakeSync copies tables to Apache Iceberg.
type LakeSync struct {
	Tier
	// LateAfterSeconds is the delay from which on a table is late, 300 if it
	// is not set.
	LateAfterSeconds int `json:"lateAfterSeconds"`
	// Tables tells what the servers do not say about their tables.
	Tables []SyncTable `json:"tables"`
}

type SyncTable struct {
	Database string `json:"database"`
	Table    string `json:"table"`
	// Mode is append or mirror.
	Mode string `json:"mode"`
	// Deletes is record, ignore, or empty for the default of lakeSync.
	Deletes string `json:"deletes"`
	// Target is the name of the Iceberg table, only shown.
	Target string `json:"target"`
}

// Backups describes the backups that a CronJob in Kubernetes makes. All but
// Socket is only for the agent (-backup-agent).
type Backups struct {
	Socket    string `json:"socket"`
	Namespace string `json:"namespace"`
	CronJob   string `json:"cronJob"`
	// Remote is the directory of the backups as rclone names it.
	Remote string `json:"remote"`
	// Location and Retention are only shown.
	Location  string `json:"location"`
	Retention string `json:"retention"`
}

// Load reads the file at path. Unknown keys are an error, so that a misspelt
// security setting does not go unnoticed.
func Load(path string) (*Config, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	c := &Config{Listen: "127.0.0.1:8480"}
	d := json.NewDecoder(bytes.NewReader(b))
	d.DisallowUnknownFields()
	if err := d.Decode(c); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return c, c.Validate()
}

func (c *Config) Validate() error {
	if err := c.ValidateListen(); err != nil {
		return err
	}
	if c.DataNodes.NodeGroups < 1 || c.DataNodes.ActiveReplicas < 1 {
		return errors.New("dataNodes.nodeGroups and dataNodes.activeReplicas must be at least 1")
	}
	if len(c.MySQL.Addresses) == 0 {
		return errors.New("mysql.addresses is empty: at least one MySQL server is required")
	}
	if c.MySQL.User == "" || c.MySQL.PasswordFile == "" {
		return errors.New("mysql.user and mysql.passwordFile are required")
	}
	for _, u := range c.AdminUsers {
		if !c.MayLogin(u) {
			return fmt.Errorf("adminUsers: %q must be in allowedUsers too", u)
		}
	}
	for name, t := range map[string]Tier{"management": c.Management, "mysql": c.MySQL.Tier, "rest": c.REST, "lakeSync": c.LakeSync.Tier} {
		for _, a := range t.Addresses {
			if _, _, err := net.SplitHostPort(a); err != nil {
				return fmt.Errorf("%s.addresses: %w", name, err)
			}
		}
		if (t.TLS.ClientCertFile == "") != (t.TLS.ClientKeyFile == "") {
			return fmt.Errorf("%s.tls: clientCertFile and clientKeyFile belong together", name)
		}
	}
	for _, t := range c.LakeSync.Tables {
		if t.Mode != "append" && t.Mode != "mirror" {
			return fmt.Errorf("lakeSync.tables: the mode of %s.%s must be append or mirror", t.Database, t.Table)
		}
	}
	return nil
}

// ValidateListen checks only what is needed to serve the UI.
func (c *Config) ValidateListen() error {
	if (c.CertFile == "") != (c.KeyFile == "") {
		return errors.New("certFile and keyFile belong together")
	}
	if c.CertFile != "" {
		return nil
	}
	if !c.AllowPlainHTTP {
		return errors.New("no certificate configured: set certFile and keyFile, or allowPlainHttp for a loopback address")
	}
	host, _, err := net.SplitHostPort(c.Listen)
	if err != nil {
		return fmt.Errorf("listen: %w", err)
	}
	if ip := net.ParseIP(host); !strings.EqualFold(host, "localhost") && (ip == nil || !ip.IsLoopback()) {
		return fmt.Errorf("listen: %q is not a loopback address, plain HTTP is only served on one", c.Listen)
	}
	return nil
}

// MayLogin reports whether the MySQL account is on the list. The collector
// account is refused even when it is listed.
func (c *Config) MayLogin(user string) bool {
	if user == "" || user == c.MySQL.User {
		return false
	}
	for _, u := range c.AllowedUsers {
		if u == user {
			return true
		}
	}
	return false
}

// MayChange reports whether the account may change something.
func (c *Config) MayChange(user string) bool {
	return c.MayLogin(user) && slices.Contains(c.AdminUsers, user)
}
