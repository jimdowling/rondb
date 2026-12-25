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
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/logicalclocks/rondb/tools/rondb-dashboard/internal/config"
)

var t0 = time.Date(2026, 12, 24, 2, 0, 0, 0, time.UTC)

const cron = `{"spec":{"schedule":"@daily","suspend":false},"status":{"lastScheduleTime":"2026-12-24T02:00:00Z"}}`

func job(name, status string) string {
	return `{"metadata":{"name":"` + name + `","creationTimestamp":"2026-12-24T02:00:00Z","annotations":{"cronjob.kubernetes.io/instantiate":"manual"},
		"ownerReferences":[{"kind":"CronJob","name":"create-rondb-backup"}]},"status":` + status + `}`
}

type fake struct {
	jobs, pods, files string
	mu                sync.Mutex // kubectl and rclone run at the same time
	ran               []string
}

func (f *fake) run(_ context.Context, name string, args ...string) ([]byte, error) {
	line := name + " " + strings.Join(args, " ")
	f.mu.Lock()
	defer f.mu.Unlock()
	f.ran = append(f.ran, line)
	switch {
	case strings.Contains(line, "get") && strings.Contains(line, "cronjob "):
		return []byte(cron), nil
	case strings.Contains(line, " jobs"):
		return []byte(`{"items":[` + f.jobs + `]}`), nil
	case strings.Contains(line, " pods"):
		return []byte(`{"items":[` + f.pods + `]}`), nil
	case name == "rclone" && f.files == "":
		return nil, errors.New("rclone: directory not found")
	case name == "rclone":
		return []byte(f.files), nil
	}
	return nil, nil
}

func agent(t *testing.T, f *fake) *Agent {
	t.Helper()
	a, err := NewAgent(&config.Config{AdminUsers: []string{"ops"}, DataNodes: config.DataNodes{NodeGroups: 2, ActiveReplicas: 2},
		Backups: config.Backups{Socket: filepath.Join(t.TempDir(), "s"), Namespace: "ns", CronJob: "create-rondb-backup", Remote: "r:b/p"}})
	if err != nil {
		t.Fatal(err)
	}
	a.run, a.now = f.run, func() time.Time { return t0.Add(time.Minute) }
	return a
}

func TestExpectedNodes(t *testing.T) {
	if a := agent(t, &fake{}); !reflect.DeepEqual(a.expect, []int{1, 2, 4, 5}) {
		t.Error(a.expect)
	}
}

func files(id string, at time.Time, paths ...string) []file {
	out := []file{}
	for _, p := range paths {
		out = append(out, file{id + "/" + p, 10, at})
	}
	return out
}

func name(node, kind string) string {
	if kind == ".Data" {
		return "BACKUP-7-0." + node + kind
	}
	return "BACKUP-7." + node + kind
}

func node(n, kinds string) []string {
	out := []string{}
	for k := range strings.FieldsSeq(kinds) {
		out = append(out, "rondb/"+n+"/"+name(n, k))
	}
	return out
}

func TestGroup(t *testing.T) {
	sql := []string{"users.sql", "databases.sql"}
	const all = ".ctl .Data .log"
	two := func(parts ...string) []string {
		out := []string{}
		for _, p := range parts {
			for k := range strings.FieldsSeq(all) {
				out = append(out, "rondb/1/BACKUP-7-PART-"+p+"-OF-2/"+name("1", k))
			}
		}
		return out
	}
	join := func(p ...[]string) (out []string) {
		for _, x := range p {
			out = append(out, x...)
		}
		return
	}
	for name, tc := range map[string]struct {
		paths   []string
		state   string
		missing []int
	}{
		"all there":             {join(sql, node("1", all), node("2", all)), Complete, []int{}},
		"a node is missing":     {join(sql, node("1", all)), Incomplete, []int{2}},
		"no rows of a node":     {join(sql, node("1", all), node("2", ".ctl .log")), Incomplete, []int{2}},
		"no schema":             {join(node("1", all), node("2", all)), Incomplete, []int{}},
		"both parts":            {join(sql, two("1", "2"), node("2", all)), Complete, []int{}},
		"a part is missing":     {join(sql, two("1"), node("2", all)), Incomplete, []int{1}},
		"a wrong part":          {join(sql, two("1", "3"), node("2", all)), Incomplete, []int{1}},
		"files of another node": {join(sql, node("1", all), []string{"rondb/2/BACKUP-7.1.ctl", "rondb/2/BACKUP-7-0.1.Data", "rondb/2/BACKUP-7.1.log"}), Incomplete, []int{2}},
		"another node is in it": {join(sql, node("1", all), node("2", all), node("4", ".ctl")), Incomplete, []int{4}},
	} {
		b := group(files("7", t0, tc.paths...), []int{1, 2}, nil)
		if len(b) != 1 || b[0].State != tc.state || !reflect.DeepEqual(b[0].Missing, tc.missing) {
			t.Errorf("%s: %+v", name, b)
		}
	}
	good := join(sql, node("1", all), node("2", all))
	end := t0.Add(5 * time.Minute)
	for name, tc := range map[string]struct {
		job  Job
		want string
	}{
		"running":              {Job{State: Running, Started: t0.Add(-time.Minute)}, Running},
		"failed":               {Job{State: Failed, Started: t0.Add(-time.Minute), Finished: &end, Step: "upload-native-backups"}, Failed},
		"only clean-up failed": {Job{State: Failed, Started: t0.Add(-time.Minute), Finished: &end, Step: cleanupStep}, Complete},
		"of a later job":       {Job{State: Running, Started: t0.Add(time.Hour)}, Complete},
	} {
		if b := group(files("7", t0, good...), []int{1, 2}, []Job{tc.job}); b[0].State != tc.want {
			t.Errorf("%s: %+v", name, b[0])
		}
	}
	b := group(append(files("7", t0, good...), append(files("8", end, good...), file{"other/file", 1, t0}, file{"9", 1, t0})...), nil, nil)
	if len(b) != 2 || b[0].ID != "8" || b[0].Bytes != 80 {
		t.Errorf("order: %+v", b)
	}
}

func TestStart(t *testing.T) {
	f := &fake{jobs: job("old", `{"conditions":[{"type":"Complete","status":"True"}]}`)}
	name, err := agent(t, f).Start(context.Background())
	last := f.ran[len(f.ran)-1]
	if err != nil || name != "rondb-backup-manual-20261224-0201" || last != "kubectl -n ns create job "+name+" --from=cronjob/create-rondb-backup" {
		t.Errorf("%s %v %s", name, err, last)
	}
	f = &fake{jobs: job("busy", `{"active":1}`)}
	if _, err := agent(t, f).Start(context.Background()); !errors.Is(err, ErrBusy) || strings.Contains(strings.Join(f.ran, ""), "create job") {
		t.Errorf("while one runs: %v", err)
	}
	f = &fake{}
	a := agent(t, f)
	a.readOnly = true
	if _, err := a.Start(context.Background()); err == nil || len(f.ran) != 0 {
		t.Error("started without administrators")
	}
}

func TestNobodyWaitsForTheStart(t *testing.T) {
	f := &fake{}
	a := agent(t, f)
	a.kube <- struct{}{} // another command runs
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if _, err := a.Start(ctx); err == nil {
		t.Error("started")
	}
	<-a.kube
	if len(f.ran) != 0 {
		t.Errorf("%v", f.ran)
	}
}

func TestListOverTheSocket(t *testing.T) {
	const pod = `{"metadata":{"ownerReferences":[{"kind":"Job","name":"j"}]},"status":{
		"initContainerStatuses":[{"name":"backup-metadata","state":{"terminated":{"exitCode":0}}},
			{"name":"run-native-backup","state":{"terminated":{"exitCode":1,"reason":"Error"}}}],
		"containerStatuses":[{"name":"upload-native-backups","state":{"waiting":{"reason":"PodInitializing"}}}]}}`
	fs, _ := json.Marshal(files("7", t0, "users.sql"))
	f := &fake{jobs: job("j", `{"startTime":"2026-12-24T02:00:00Z","conditions":[{"type":"Failed","status":"True","message":"limit","lastTransitionTime":"2026-12-24T02:01:00Z"}]}`),
		pods: pod, files: string(fs)}
	a := agent(t, f)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- a.Serve(ctx) }()
	c := NewClient(a.cfg.Socket)
	var l *List
	var err error
	for range 100 {
		if l, err = c.List(ctx); err == nil {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err != nil || len(l.Jobs) != 1 || len(l.Backups) != 1 || l.Schedule != "@daily" {
		t.Fatalf("%+v %v", l, err)
	}
	if j := l.Jobs[0]; j.State != Failed || !j.Manual || j.Step != "run-native-backup" || j.Message != "Error, exit code 1" || l.Backups[0].State != Failed {
		t.Errorf("%+v", l)
	}
	f.jobs = job("busy", `{}`)
	if _, err := c.Start(ctx); !errors.Is(err, ErrBusy) {
		t.Errorf("busy over the socket: %v", err)
	}
	cancel()
	if err := <-done; err != nil {
		t.Error(err)
	}
	if _, err := (*Client)(nil).List(context.Background()); !errors.Is(err, ErrNoAgent) {
		t.Error(err)
	}
}

func TestStorageThatStopsToAnswer(t *testing.T) {
	fs, _ := json.Marshal(files("7", t0, "users.sql"))
	f := &fake{files: string(fs)}
	a := agent(t, f)
	a.List(context.Background())
	now := a.now()
	a.now = func() time.Time { return now.Add(time.Minute) }
	a.run = func(ctx context.Context, name string, args ...string) ([]byte, error) {
		if name == "rclone" {
			f.mu.Lock()
			defer f.mu.Unlock()
			f.ran = append(f.ran, name)
			return nil, errors.New("no answer")
		}
		return f.run(ctx, name, args...)
	}
	f.ran = nil
	for range 2 {
		if l := a.List(context.Background()); l.StorageError != "no answer" || len(l.Backups) != 1 || l.Schedule == "" {
			t.Errorf("%+v", l)
		}
	}
	if n := strings.Count(strings.Join(f.ran, " "), "rclone"); n != 1 {
		t.Errorf("asked %d times", n)
	}
}

func TestBeforeTheFirstBackup(t *testing.T) {
	if l := agent(t, &fake{}).List(context.Background()); l.StorageError != "" || l.JobsError != "" || len(l.Backups) != 0 {
		t.Errorf("%+v", l)
	}
}
