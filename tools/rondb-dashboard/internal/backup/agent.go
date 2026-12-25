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

package backup

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/logicalclocks/rondb/tools/rondb-dashboard/internal/config"
)

const (
	// kubeTimeout leaves time for the storage before the page gives up.
	kubeTimeout  = 8 * time.Second
	startTimeout = 15 * time.Second
	// waitForStorage is how long a list waits. The page then shows the jobs
	// and what was read before, and the reading goes on.
	waitForStorage = 5 * time.Second
	storageTimeout = 2 * time.Minute
	listFor        = 15 * time.Second
	manualPrefix   = "rondb-backup-manual-"
	cleanupStep    = "cleanup-old-backups"
	manualLabel    = "cronjob.kubernetes.io/instantiate"
	// slotsPerGroup data node ids belong to a node group, used or not.
	slotsPerGroup = 3
)

// Agent runs kubectl and rclone.
type Agent struct {
	cfg    config.Backups
	expect []int // ids of the data nodes
	// readOnly: nobody may start a backup, and the chart gives no right to.
	readOnly bool
	run      func(ctx context.Context, name string, args ...string) ([]byte, error)
	now      func() time.Time

	kube chan struct{} // holds one token: one kubectl at a time

	mu      sync.Mutex
	files   []file        // of the last answer of the storage
	err     string        // of the last request
	read    time.Time     // when that ended, zero to ask again
	reading chan struct{} // closed when the request that runs ends
}

func NewAgent(cfg *config.Config) (*Agent, error) {
	b := cfg.Backups
	if b.Socket == "" || b.Namespace == "" || b.CronJob == "" || b.Remote == "" {
		return nil, errors.New("backups.socket, namespace, cronJob and remote are required for the backup agent")
	}
	a := &Agent{cfg: b, run: command, now: time.Now, kube: make(chan struct{}, 1), readOnly: len(cfg.AdminUsers) == 0}
	for g := range cfg.DataNodes.NodeGroups {
		for r := range cfg.DataNodes.ActiveReplicas {
			a.expect = append(a.expect, g*slotsPerGroup+r+1)
		}
	}
	return a, nil
}

// Serve answers on the socket until ctx ends.
func (a *Agent) Serve(ctx context.Context) error {
	// Of a run of this container that was killed.
	if err := os.Remove(a.cfg.Socket); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	l, err := net.Listen("unix", a.cfg.Socket)
	if err != nil {
		return err
	}
	// Only the containers of the pod share the directory, maybe as other users.
	if err := os.Chmod(a.cfg.Socket, 0o666); err != nil {
		return err
	}
	srv := &http.Server{Handler: a.handler(), ReadHeaderTimeout: 5 * time.Second}
	defer context.AfterFunc(ctx, func() { srv.Close() })()
	slog.Info("backup agent", "socket", a.cfg.Socket, "cronJob", a.cfg.CronJob, "location", a.cfg.Location)
	if err := srv.Serve(l); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

func (a *Agent) handler() http.Handler {
	answer := func(w http.ResponseWriter, v any, err error) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case errors.Is(err, ErrBusy):
			w.WriteHeader(http.StatusConflict)
		case err != nil:
			slog.Error("backup agent", "error", err)
			w.WriteHeader(http.StatusBadGateway)
		}
		if err != nil {
			v = map[string]string{"error": err.Error()}
		}
		json.NewEncoder(w).Encode(v)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /backups", func(w http.ResponseWriter, r *http.Request) {
		answer(w, a.List(r.Context()), nil)
	})
	mux.HandleFunc("POST /backups", func(w http.ResponseWriter, r *http.Request) {
		job, err := a.Start(r.Context())
		answer(w, map[string]string{"job": job}, err)
	})
	return mux
}

// List never fails: what cannot be read is named in the result.
func (a *Agent) List(ctx context.Context) *List {
	l := &List{At: a.now(), Location: a.cfg.Location, Retention: a.cfg.Retention, Backups: []Backup{}, Jobs: []Job{}}
	stored, wait := a.startReading(), time.After(waitForStorage)
	ctx, cancel := context.WithTimeout(ctx, kubeTimeout)
	defer cancel()
	if err := a.exclusive(ctx, func() error { return a.cluster(ctx, l) }); err != nil {
		l.JobsError = err.Error()
	}
	late := ""
	select {
	case <-stored:
	case <-wait:
		late = "it has not answered yet"
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if l.StorageError = a.err; a.err == "" {
		l.StorageError = late
	}
	l.Backups = group(a.files, a.expect, l.Jobs)
	return l
}

// startReading reads the storage again if that was some time ago. The channel
// is closed when files is as new as it should be.
func (a *Agent) startReading() <-chan struct{} {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.reading != nil {
		return a.reading
	}
	done := make(chan struct{})
	if a.now().Sub(a.read) <= listFor {
		close(done)
		return done
	}
	a.reading = done
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), storageTimeout)
		defer cancel()
		f, err := a.storage(ctx)
		a.mu.Lock()
		defer a.mu.Unlock()
		if a.read, a.err = a.now(), ""; err != nil {
			a.err = err.Error()
		} else {
			a.files = f
		}
		a.reading = nil
		close(done)
	}()
	return done
}

// Start creates a job from the CronJob, which makes the same backup as a
// scheduled one.
func (a *Agent) Start(ctx context.Context) (string, error) {
	if a.readOnly {
		return "", errors.New("adminUsers is empty: nobody may start a backup")
	}
	ctx, cancel := context.WithTimeout(ctx, startTimeout)
	defer cancel()
	// The id of a backup is the minute it starts in.
	name := manualPrefix + a.now().UTC().Format("20060102-1504")
	if err := a.exclusive(ctx, func() error {
		l := &List{}
		if err := a.cluster(ctx, l); err != nil {
			return err
		}
		if slices.ContainsFunc(l.Jobs, func(j Job) bool { return j.State == Running }) {
			return ErrBusy
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		_, err := a.run(ctx, "kubectl", "-n", a.cfg.Namespace, "create", "job", name, "--from=cronjob/"+a.cfg.CronJob)
		return err
	}); err != nil {
		return "", err
	}
	a.mu.Lock()
	a.read = time.Time{}
	a.mu.Unlock()
	slog.Info("backup started", "job", name)
	return name, nil
}

// exclusive calls f when no other call runs, unless ctx ends before that.
func (a *Agent) exclusive(ctx context.Context, f func() error) error {
	select {
	case a.kube <- struct{}{}:
		defer func() { <-a.kube }()
		return f()
	case <-ctx.Done():
		return errors.New("Kubernetes does not answer in time")
	}
}

type file struct {
	Path    string
	Size    int64
	ModTime time.Time
}

func (a *Agent) storage(ctx context.Context) ([]file, error) {
	// Without these two options rclone asks for every object on its own.
	b, err := a.run(ctx, "rclone", "lsjson", "--recursive", "--files-only", "--fast-list",
		"--no-mimetype", "--use-server-modtime", "--retries", "1", "--low-level-retries", "2", "--contimeout", "5s", "--timeout", "10s", a.cfg.Remote)
	if err != nil {
		// Before the first backup the directory does not exist.
		if strings.Contains(err.Error(), "directory not found") {
			return nil, nil
		}
		return nil, err
	}
	var f []file
	if err := json.Unmarshal(b, &f); err != nil {
		return nil, fmt.Errorf("rclone: %w", err)
	}
	return f, nil
}

// part matches the directory of one LDM group in a backup with several.
var part = regexp.MustCompile(`^BACKUP-(\d+)-PART-(\d+)-OF-(\d+)$`)

// complete reports whether files, the paths below the directory of a node,
// have all parts of the backup. Each part has a file that says what the
// tables are, one with the rows, and one with the changes during the backup.
func complete(files map[string]bool, id string, node int) bool {
	parts, dir := 1, ""
	for f := range files {
		if m := part.FindStringSubmatch(path.Dir(f)); m != nil && m[1] == id {
			parts, _ = strconv.Atoi(m[3])
			dir = "BACKUP-" + id + "-PART-%d-OF-" + m[3] + "/"
			break
		}
	}
	for i := range parts {
		d := dir
		if d != "" {
			d = fmt.Sprintf(dir, i+1)
		}
		for _, f := range []string{"BACKUP-%s.%d.ctl", "BACKUP-%s-0.%d.Data", "BACKUP-%s.%d.log"} {
			if !files[d+fmt.Sprintf(f, id, node)] {
				return false
			}
		}
	}
	return true
}

// group makes backups of files with the paths <id>/users.sql,
// <id>/databases.sql and <id>/rondb/<node id>/...
func group(files []file, expect []int, jobs []Job) []Backup {
	type found struct {
		Backup
		schema map[string]bool
		nodes  map[int]map[string]bool
	}
	all := map[string]*found{}
	for _, f := range files {
		p := strings.Split(f.Path, "/")
		if _, err := strconv.ParseUint(p[0], 10, 32); err != nil || len(p) < 2 {
			continue
		}
		b := all[p[0]]
		if b == nil {
			b = &found{Backup: Backup{ID: p[0], Time: f.ModTime}, schema: map[string]bool{}, nodes: map[int]map[string]bool{}}
			all[p[0]] = b
		}
		b.Files++
		b.Bytes += f.Size
		if f.ModTime.Before(b.Time) {
			b.Time = f.ModTime
		}
		if len(p) == 2 {
			b.schema[p[1]] = true
		}
		if n, err := strconv.Atoi(p[min(2, len(p)-1)]); err == nil && len(p) > 3 && p[1] == "rondb" {
			if b.nodes[n] == nil {
				b.nodes[n] = map[string]bool{}
			}
			b.nodes[n][strings.Join(p[3:], "/")] = true
		}
	}
	out := make([]Backup, 0, len(all))
	for _, b := range all {
		b.Schema = b.schema["users.sql"] && b.schema["databases.sql"]
		b.Nodes, b.Missing = []int{}, []int{}
		for _, n := range slices.Sorted(maps.Keys(b.nodes)) {
			if complete(b.nodes[n], b.ID, n) {
				b.Nodes = append(b.Nodes, n)
			} else {
				b.Missing = append(b.Missing, n)
			}
		}
		for _, n := range expect {
			if b.nodes[n] == nil {
				b.Missing = append(b.Missing, n)
			}
		}
		slices.Sort(b.Missing)
		b.State = Complete
		if !b.Schema || len(b.Missing) > 0 {
			b.State = Incomplete
		}
		// jobs has the newest first. The clocks of the storage and the
		// cluster can differ a little.
		for _, j := range jobs {
			if j.Started.After(b.Time.Add(5 * time.Second)) {
				continue
			}
			if j.Finished == nil || b.Time.Before(j.Finished.Add(time.Minute)) {
				b.Job = j.Name
				// The clean-up comes after the upload, and is of other backups.
				if j.State == Running || j.State == Failed && j.Step != cleanupStep {
					b.State = j.State
				}
			}
			break
		}
		out = append(out, b.Backup)
	}
	slices.SortFunc(out, func(a, b Backup) int { return cmp.Or(b.Time.Compare(a.Time), strings.Compare(b.ID, a.ID)) })
	return out
}

type meta struct {
	Name              string            `json:"name"`
	CreationTimestamp time.Time         `json:"creationTimestamp"`
	Annotations       map[string]string `json:"annotations"`
	OwnerReferences   []struct{ Kind, Name string }
}

type kubeJob struct {
	Metadata meta `json:"metadata"`
	Status   struct {
		StartTime      *time.Time
		CompletionTime *time.Time
		Conditions     []struct {
			Type, Status, Message string
			LastTransitionTime    time.Time
		}
	}
}

type kubePod struct {
	Metadata meta `json:"metadata"`
	Status   struct {
		InitContainerStatuses []containerStatus
		ContainerStatuses     []containerStatus
	}
}

type containerStatus struct {
	Name  string
	State struct {
		Waiting *struct{ Reason, Message string }
		Running *struct{}
		// Terminated.Message is not used: it can hold the end of a log.
		Terminated *struct {
			ExitCode int
			Reason   string
		}
	}
}

// cluster reads the CronJob and its jobs.
func (a *Agent) cluster(ctx context.Context, l *List) error {
	var cron struct {
		Spec struct {
			Schedule string
			Suspend  bool
		}
		Status struct{ LastScheduleTime *time.Time }
	}
	if err := a.kubectl(ctx, &cron, "cronjob", a.cfg.CronJob); err != nil {
		return err
	}
	l.Schedule, l.Suspended, l.Last = cron.Spec.Schedule, cron.Spec.Suspend, cron.Status.LastScheduleTime
	var jobs struct{ Items []kubeJob }
	if err := a.kubectl(ctx, &jobs, "jobs"); err != nil {
		return err
	}
	var pods struct{ Items []kubePod }
	if err := a.kubectl(ctx, &pods, "pods", "--selector=job-name"); err != nil {
		return err
	}
	owned := func(m meta, kind, name string) bool {
		return slices.ContainsFunc(m.OwnerReferences, func(o struct{ Kind, Name string }) bool { return o.Kind == kind && o.Name == name })
	}
	for _, k := range jobs.Items {
		if !owned(k.Metadata, "CronJob", a.cfg.CronJob) {
			continue
		}
		j := Job{Name: k.Metadata.Name, State: Running, Started: k.Metadata.CreationTimestamp,
			Manual: k.Metadata.Annotations[manualLabel] == "manual"}
		if k.Status.StartTime != nil {
			j.Started = *k.Status.StartTime
		}
		for _, c := range k.Status.Conditions {
			if c.Status != "True" {
				continue
			}
			switch c.Type {
			case "Complete":
				j.State, j.Finished = Complete, k.Status.CompletionTime
			case "Failed":
				j.State, j.Finished, j.Message = Failed, &c.LastTransitionTime, c.Message
			}
		}
		if j.State != Complete {
			for _, p := range pods.Items {
				if owned(p.Metadata, "Job", j.Name) {
					j.progress(p)
				}
			}
		}
		l.Jobs = append(l.Jobs, j)
	}
	slices.SortFunc(l.Jobs, func(a, b Job) int { return b.Started.Compare(a.Started) })
	return nil
}

// progress finds the first step that is not done.
func (j *Job) progress(p kubePod) {
	for _, c := range slices.Concat(p.Status.InitContainerStatuses, p.Status.ContainerStatuses) {
		t := c.State.Terminated
		if t != nil && t.ExitCode == 0 {
			continue
		}
		j.Step = c.Name
		if t != nil {
			j.Message = fmt.Sprintf("%s, exit code %d", t.Reason, t.ExitCode)
		} else if w := c.State.Waiting; w != nil && w.Reason != "PodInitializing" && w.Reason != "ContainerCreating" {
			j.Message = strings.TrimSuffix(w.Reason+": "+w.Message, ": ")
		}
		return
	}
}

func (a *Agent) kubectl(ctx context.Context, out any, what ...string) error {
	// Not with --request-timeout: kubectl then ignores the service account.
	b, err := a.run(ctx, "kubectl", append([]string{"-n", a.cfg.Namespace, "get", "--output=json"}, what...)...)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(b, out); err != nil {
		return fmt.Errorf("kubectl: %w", err)
	}
	return nil
}

func command(ctx context.Context, name string, args ...string) ([]byte, error) {
	c := exec.CommandContext(ctx, name, args...)
	var out, errs bytes.Buffer
	c.Stdout, c.Stderr = &out, &errs
	err := c.Run()
	if err == nil {
		return out.Bytes(), nil
	}
	if ctx.Err() != nil {
		return nil, fmt.Errorf("%s: no answer in time", name)
	}
	lines := strings.Split(strings.TrimSpace(errs.String()), "\n")
	msg := lines[len(lines)-1]
	if msg == "" {
		msg = err.Error()
	}
	if len(msg) > 400 {
		msg = msg[:400]
	}
	return nil, fmt.Errorf("%s: %s", name, msg)
}
