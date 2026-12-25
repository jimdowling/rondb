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

// rondb-dashboard is a web UI for a RonDB cluster.
package main

import (
	"context"
	"crypto/tls"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/logicalclocks/rondb/tools/rondb-dashboard/internal/api"
	"github.com/logicalclocks/rondb/tools/rondb-dashboard/internal/backup"
	"github.com/logicalclocks/rondb/tools/rondb-dashboard/internal/collector"
	"github.com/logicalclocks/rondb/tools/rondb-dashboard/internal/config"
	"github.com/logicalclocks/rondb/tools/rondb-dashboard/internal/demo"
	"github.com/logicalclocks/rondb/tools/rondb-dashboard/internal/sources"
	"github.com/logicalclocks/rondb/tools/rondb-dashboard/ui"
)

// version is set by the linker.
var version = "dev"

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "rondb-dashboard:", err)
		os.Exit(1)
	}
}

func run() error {
	file := flag.String("config", "/etc/rondb-dashboard/config.json", "configuration file")
	demoName := flag.String("demo", "", "show a cluster that does not exist: "+strings.Join(demo.Scenarios, ", "))
	demoListen := flag.String("demo-listen", "127.0.0.1:8480", "loopback address of the demo")
	health := flag.Bool("health-check", false, "ask the running dashboard whether it is alive, then exit")
	agent := flag.Bool("backup-agent", false, "list and start backups for the dashboard, over backups.socket")
	install := flag.String("install", "", "copy this program to a path, then exit")
	showVersion := flag.Bool("version", false, "print the version and exit")
	flag.Parse()
	if *showVersion {
		fmt.Println(version)
		return nil
	}
	if *install != "" {
		return installAt(*install)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	var (
		cfg     *config.Config
		cluster sources.Cluster
		col     *collector.Collector
	)
	if *demoName != "" {
		d, err := demo.New(*demoName)
		if err != nil {
			return err
		}
		cfg, cluster = demo.Config(*demoListen), d
		if err := cfg.ValidateListen(); err != nil {
			return err
		}
		col = collector.New(cfg, cluster)
		col.Prefill(ctx, time.Hour, d.SetClock)
		slog.Info("demo", "user", demo.User, "password", demo.Password)
	} else {
		var err error
		if cfg, err = config.Load(*file); err != nil {
			return err
		}
		if *health {
			return healthCheck(cfg)
		}
		if *agent {
			a, err := backup.NewAgent(cfg)
			if err != nil {
				return err
			}
			return a.Serve(ctx)
		}
		if cluster, err = sources.NewLive(cfg); err != nil {
			return err
		}
		col = collector.New(cfg, cluster)
		if len(cfg.AllowedUsers) == 0 {
			slog.Warn("allowedUsers is empty: nobody can log in")
		}
	}
	dist, err := fs.Sub(ui.Files, "dist")
	if err != nil {
		return err
	}
	if _, err := fs.Stat(dist, "index.html"); err != nil {
		return errors.New("this binary was built without the web UI, see README.md")
	}
	srv := &http.Server{
		Addr:              cfg.Listen,
		Handler:           api.New(cfg, col, cluster, dist, version, *demoName != "").Handler(),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      60 * time.Second,
		IdleTimeout:       2 * time.Minute,
		MaxHeaderBytes:    16 << 10,
	}
	l, err := net.Listen("tcp", cfg.Listen)
	if err != nil {
		return err
	}
	if cfg.CertFile != "" {
		k := &keyPair{cert: cfg.CertFile, key: cfg.KeyFile}
		if _, err := k.get(nil); err != nil {
			return err
		}
		l = tls.NewListener(l, &tls.Config{MinVersion: tls.VersionTLS12, GetCertificate: k.get, NextProtos: []string{"h2", "http/1.1"}})
	}
	var wg sync.WaitGroup
	wg.Go(func() { col.Run(ctx) })
	wg.Go(func() {
		<-ctx.Done()
		c, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		srv.Shutdown(c)
	})
	slog.Info("listening", "address", cfg.Listen, "tls", cfg.CertFile != "", "version", version)
	if err = srv.Serve(l); errors.Is(err, http.ErrServerClosed) {
		err = nil
	}
	stop()
	wg.Wait()
	return err
}

// installAt is for the backup agent, which needs this program in a container
// with other tools. The image of the dashboard has no shell and no cp.
func installAt(path string) error {
	self, err := os.Executable()
	if err != nil {
		return err
	}
	b, err := os.ReadFile(self)
	if err != nil {
		return err
	}
	return os.WriteFile(path, b, 0o755)
}

// keyPair reads the certificate again when the file changes, which is how a
// renewed one arrives.
type keyPair struct {
	cert, key string
	mu        sync.Mutex
	checked   time.Time
	changed   time.Time
	pair      *tls.Certificate
}

func (k *keyPair) get(*tls.ClientHelloInfo) (*tls.Certificate, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.pair != nil && time.Since(k.checked) < time.Minute {
		return k.pair, nil
	}
	k.checked = time.Now()
	st, err := os.Stat(k.cert)
	if err == nil && k.pair != nil && st.ModTime().Equal(k.changed) {
		return k.pair, nil
	}
	pair, loadErr := tls.LoadX509KeyPair(k.cert, k.key)
	if loadErr != nil {
		if k.pair != nil {
			slog.Error("the new certificate cannot be used, the old one stays", "error", loadErr)
			return k.pair, nil
		}
		return nil, loadErr
	}
	if err == nil {
		k.changed = st.ModTime()
	}
	k.pair = &pair
	return k.pair, nil
}

// healthCheck is for a probe inside the container: without a certificate the
// dashboard only listens on a loopback address, which kubelet cannot reach.
func healthCheck(cfg *config.Config) error {
	_, port, err := net.SplitHostPort(cfg.Listen)
	if err != nil {
		return err
	}
	scheme := "http"
	if cfg.CertFile != "" {
		scheme = "https"
	}
	// The connection stays on this host, and the certificate is for another name.
	c := &http.Client{Timeout: 3 * time.Second, Transport: &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}}
	r, err := c.Get(scheme + "://" + net.JoinHostPort("127.0.0.1", port) + "/healthz")
	if err != nil {
		return err
	}
	defer r.Body.Close()
	if r.StatusCode != http.StatusOK {
		return fmt.Errorf("status %d", r.StatusCode)
	}
	return nil
}
