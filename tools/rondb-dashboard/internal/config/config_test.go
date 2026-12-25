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

package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestMayLogin(t *testing.T) {
	c := &Config{AllowedUsers: []string{"admin", "collector", ""}, MySQL: MySQL{User: "collector"}}
	for user, want := range map[string]bool{"admin": true, "collector": false, "": false, "Admin": false, "exporter": false} {
		if got := c.MayLogin(user); got != want {
			t.Errorf("MayLogin(%q) = %v", user, got)
		}
	}
	if (&Config{}).MayLogin("root") {
		t.Error("an empty list must admit nobody")
	}
}

func TestValidateListen(t *testing.T) {
	for _, tc := range []struct {
		c  Config
		ok bool
	}{
		{Config{Listen: "127.0.0.1:1", AllowPlainHTTP: true}, true},
		{Config{Listen: "[::1]:1", AllowPlainHTTP: true}, true},
		{Config{Listen: "localhost:1", AllowPlainHTTP: true}, true},
		{Config{Listen: "127.0.0.1:1"}, false},
		{Config{Listen: ":1", AllowPlainHTTP: true}, false},
		{Config{Listen: "0.0.0.0:1", AllowPlainHTTP: true}, false},
		{Config{Listen: ":1", CertFile: "c", KeyFile: "k"}, true},
		{Config{Listen: ":1", CertFile: "c"}, false},
	} {
		if err := tc.c.ValidateListen(); (err == nil) != tc.ok {
			t.Errorf("%+v: %v", tc.c, err)
		}
	}
}

func TestLoadRefusesUnknownKeys(t *testing.T) {
	p := filepath.Join(t.TempDir(), "c.json")
	if err := os.WriteFile(p, []byte(`{"allowedUser":["x"]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(p); err == nil {
		t.Error("misspelt key accepted")
	}
}

func TestAdministratorsMustBeAbleToLogIn(t *testing.T) {
	c := &Config{AllowedUsers: []string{"ops", "dev"}, AdminUsers: []string{"ops"}}
	if !c.MayChange("ops") || c.MayChange("dev") || c.MayChange("") {
		t.Error("wrong administrators")
	}
	p := filepath.Join(t.TempDir(), "c.json")
	if err := os.WriteFile(p, []byte(`{"allowPlainHttp":true,"dataNodes":{"nodeGroups":1,"activeReplicas":1},"mysql":{"addresses":["m:3306"],"user":"d","passwordFile":"p"},"allowedUsers":["dev"],"adminUsers":["ops"]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(p); err == nil || !strings.Contains(err.Error(), "adminUsers") {
		t.Errorf("an administrator who cannot log in: %v", err)
	}
}
