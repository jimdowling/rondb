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

package demo

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/logicalclocks/rondb/tools/rondb-dashboard/internal/backup"
	"github.com/logicalclocks/rondb/tools/rondb-dashboard/internal/mgm"
	"github.com/logicalclocks/rondb/tools/rondb-dashboard/internal/sources"
)

func demoQuotas() map[mgm.Kind][]mgm.Quota {
	return map[mgm.Kind][]mgm.Quota{
		mgm.Database: {
			{Name: "features", Limits: mgm.Limits{MemoryMB: 24000, DiskGB: 200, RatePerSec: 6000000, Transactions: 400}},
			{Name: "audit", Limits: mgm.Limits{MemoryMB: 8000, DiskGB: 40, RatePerSec: 250000, TransactionRows: 1000}},
		},
		mgm.User: {{Name: "reporting", Limits: mgm.Limits{RatePerSec: 500000}}},
	}
}

func (c *Cluster) Quotas(ctx context.Context, _ bool) (*sources.QuotaSample, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	s := &sources.QuotaSample{Time: c.now(), LimitsOn: groups * replicas,
		Databases: append([]mgm.Quota{}, c.quotas[mgm.Database]...), Users: append([]mgm.Quota{}, c.quotas[mgm.User]...)}
	if err := c.noSQL(); err != nil {
		s.UsageError, s.LimitsOn = err.Error(), 0
		return s, nil
	}
	use := map[string]*sources.DatabaseUsage{}
	for _, t := range tables {
		u := use[t.db]
		if u == nil {
			u = &sources.DatabaseUsage{Database: t.db}
			use[t.db] = u
		}
		u.Memory += t.memory * gib
		u.Disk += t.disk * gib
	}
	for _, u := range use {
		s.Usage = append(s.Usage, *u)
	}
	return s, nil
}

func (c *Cluster) ChangeQuota(_ context.Context, kind mgm.Kind, name string, before, after *mgm.Limits) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	i := slices.IndexFunc(c.quotas[kind], func(q mgm.Quota) bool { return q.Name == name })
	if (i < 0) != (before == nil) || i >= 0 && c.quotas[kind][i].Limits != *before {
		return sources.ErrChanged
	}
	if i >= 0 {
		c.quotas[kind] = slices.Delete(c.quotas[kind], i, i+1)
	}
	if after != nil {
		c.quotas[kind] = append(c.quotas[kind], mgm.Quota{Name: name, Limits: *after})
	}
	return nil
}

const demoBackupTakes = 40 * time.Second

func (c *Cluster) Backups(context.Context) (*backup.List, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.now()
	last := now.Truncate(24 * time.Hour).Add(2 * time.Hour)
	if last.After(now) {
		last = last.Add(-24 * time.Hour)
	}
	l := &backup.List{At: now, Location: "s3://demo-bucket/rondb_backup", Retention: "7d", Schedule: "0 2 * * *", Last: &last,
		Backups: []backup.Backup{}, Jobs: []backup.Job{}}
	add := func(at time.Time, state string, bytes int64) {
		y, w := at.ISOWeek()
		b := backup.Backup{ID: fmt.Sprintf("%02d%02d%d%s", y%100, w, (int(at.Weekday())+6)%7+1, at.Format("1504")), State: state,
			Time: at, Bytes: bytes, Files: 98, Schema: true, Nodes: dataNodes(), Missing: []int{}}
		if state == backup.Incomplete || state == backup.Running {
			b.Nodes, b.Missing = b.Nodes[:2], b.Nodes[2:]
		}
		l.Backups = append(l.Backups, b)
	}
	if !c.job.IsZero() {
		j := backup.Job{Name: "rondb-backup-manual-" + c.job.Format("20060102-1504"), State: backup.Running, Manual: true,
			Started: c.job, Step: "upload-native-backups"}
		if end := c.job.Add(demoBackupTakes); now.After(end) {
			j.State, j.Finished, j.Step = backup.Complete, &end, ""
		} else if now.Before(c.job.Add(demoBackupTakes / 2)) {
			j.Step = "run-native-backup"
		}
		l.Jobs = append(l.Jobs, j)
		add(c.job, j.State, 61*gib)
	}
	for i := range 7 {
		at := last.AddDate(0, 0, -i)
		end := at.Add(11 * time.Minute)
		j := backup.Job{Name: fmt.Sprintf("create-rondb-backup-%d", at.Unix()/60), State: backup.Complete, Started: at, Finished: &end}
		state := backup.Complete
		if i == 2 {
			j.State, j.Step, j.Message = backup.Failed, "upload-native-backups", "Error, exit code 1"
			state = backup.Failed
		}
		add(at, state, int64((60-float64(i)*.4)*gib))
		if i < 3 {
			l.Jobs = append(l.Jobs, j)
		}
	}
	return l, nil
}

func (c *Cluster) StartBackup(context.Context) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if now := c.now(); now.Before(c.job.Add(demoBackupTakes)) {
		return "", backup.ErrBusy
	}
	c.job = c.now()
	return "rondb-backup-manual-" + c.job.Format("20060102-1504"), nil
}
