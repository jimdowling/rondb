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

// Package sources reads the state of a RonDB cluster from its management,
// MySQL and REST servers.
package sources

import (
	"context"
	"errors"
	"time"

	"github.com/logicalclocks/rondb/tools/rondb-dashboard/internal/backup"
	"github.com/logicalclocks/rondb/tools/rondb-dashboard/internal/mgm"
)

// ErrLoginRefused: MySQL did not accept the account and password.
var ErrLoginRefused = errors.New("login refused")

// ErrChanged: somebody else changed the same limits.
var ErrChanged = errors.New("somebody else changed these limits in the meantime, look at them again")

// Cluster is everything the dashboard reads. Calls block until the servers
// answer or ctx ends. A server that does not answer is part of the result,
// not an error.
type Cluster interface {
	Management(ctx context.Context) []ManagementServer
	NDB(ctx context.Context) (*NDBSample, error)
	MySQL(ctx context.Context) []MySQLServer
	REST(ctx context.Context) []RESTServer
	Sync(ctx context.Context) []SyncServer
	TTL(ctx context.Context) []TTLServer

	Statements(ctx context.Context) []ServerStatements
	SlowScans(ctx context.Context) []ServerSlowScans
	Tables(ctx context.Context) (*TablesSample, error)
	FragmentLoad(ctx context.Context) (*FragmentSample, error)
	Transactions(ctx context.Context) (*TransactionsSample, error)

	// Listen delivers cluster log lines of one management server until it
	// loses the connection. connected is called once events can arrive.
	Listen(ctx context.Context, connected func(server string), event func(server, line string)) error
	// Quotas reads the use of the databases only if usage is set or a
	// database has a quota.
	Quotas(ctx context.Context, usage bool) (*QuotaSample, error)
	// ChangeQuota returns ErrChanged when the limits are not before any more.
	// nil stands for no entry.
	ChangeQuota(ctx context.Context, kind mgm.Kind, name string, before, after *mgm.Limits) error

	Backups(ctx context.Context) (*backup.List, error)
	// StartBackup returns the name of the job.
	StartBackup(ctx context.Context) (string, error)

	// Login returns ErrLoginRefused, or another error when no MySQL server
	// could be asked.
	Login(ctx context.Context, user, password string) error
}

// Server is what every kind of server has in common.
type Server struct {
	Name    string `json:"name"`
	Address string `json:"address"`
	// Error is why it did not answer. Empty means it did.
	Error string `json:"error,omitempty"`
	// At is when its counters were read.
	At time.Time `json:"-"`
}

type ManagementServer struct {
	Server
	Nodes    []mgm.Node
	Starting bool
	NeedsTLS bool
}

type MySQLServer struct {
	Server
	Version          string
	Uptime           time.Duration
	ThreadsConnected int64
	ThreadsRunning   int64
	Questions        float64
}

type RESTServer struct {
	Server
	Healthy bool
	Metrics *RESTMetrics // nil when they could not be read
	// MetricsError is why Metrics is nil on a server that answers.
	MetricsError string
}

// NDBSample is one reading of ndbinfo through one MySQL server.
type NDBSample struct {
	// Took is how long the server needed, without the servers tried before.
	Took time.Duration
	Time time.Time
	Via  string
	// Missing holds, by ndbinfo table, why it could not be read. The slices
	// of these tables are empty and say nothing about the cluster.
	Missing map[string]string

	ConfigNodes  []ConfigNode
	Nodes        []NodeRow
	Processes    []Process
	Membership   []Membership
	Memory       []MemoryRow
	Resources    []ResourceRow
	LogSpaces    []LogSpaceRow
	Counters     []CounterRow
	CPU          []CPURow
	Links        []LinkRow
	DiskPages    []DiskPageRow
	Restarts     []RestartRow
	Checkpoints  []CheckpointRow
	Certificates []CertificateRow
}

type ConfigNode struct {
	NodeID   int
	Type     string
	Hostname string
}

type NodeRow struct {
	NodeID     int
	Uptime     int64 // seconds
	Status     string
	StartPhase int
}

type Process struct {
	NodeID  int
	Type    string
	Version string
	Name    string
	URI     string
}

type Membership struct {
	NodeID        int
	Group         int
	Arbitrator    int
	ArbState      string
	ArbConnected  bool
	PresidentNode int
}

type MemoryRow struct {
	NodeID int
	Type   string
	Used   float64
	Total  float64
}

// PageSize is the unit of ResourceRow in bytes.
const PageSize = 32768

// NoLimit in ResourceRow.Max means that the resource takes from shared memory.
const NoLimit = 4294967295

type ResourceRow struct {
	NodeID   int
	Name     string
	Reserved float64
	Used     float64
	Max      float64
}

type LogSpaceRow struct {
	NodeID int
	Type   string // REDO or DD-UNDO
	Part   int
	Total  float64
	Used   float64
}

// CounterRow is a counter of the transaction coordinators, summed per node.
type CounterRow struct {
	NodeID int
	Name   string
	Value  float64
}

// CPURow is the use of one thread over the last second, in percent.
type CPURow struct {
	NodeID     int
	Thread     int
	Name       string
	User       int
	System     int
	Exec       int
	Sending    int
	BufferFull int
}

type LinkRow struct {
	NodeID        int
	RemoteID      int
	Status        string
	RemoteAddress string
	BytesSent     float64
	BytesReceived float64
	ConnectCount  int64
	Overloaded    bool
	OverloadCount int64
	SlowdownCount int64
	Encrypted     bool
}

type DiskPageRow struct {
	NodeID     int
	Read       float64
	Written    float64
	DirectHits float64
	WaitQueue  float64
	WaitIO     float64
	LogWaits   float64
}

type RestartRow struct {
	NodeID    int
	Status    string
	StatusInt int
	TotalSecs int64
}

type CheckpointRow struct {
	Status string
	Tables int
}

type CertificateRow struct {
	NodeID  int
	Name    string
	Expires string
}

type ServerStatements struct {
	Server
	// Enabled is false when performance_schema is turned off.
	Enabled bool
	Since   time.Time
	Rows    []Statement
	// Total is the number of statements the server knows. Rows has the ones
	// that took the most time.
	Total int
	// Dropped counts executions that found the digest table full.
	Dropped float64
}

type Statement struct {
	Schema       string
	Digest       string
	Text         string
	Count        float64
	TotalMs      float64
	MaxMs        float64
	RowsExamined float64
	RowsSent     float64
	RowsAffected float64
	Errors       float64
	FirstSeen    time.Time
	LastSeen     time.Time
}

type ServerSlowScans struct {
	Server
	Enabled     bool
	ThresholdUs float64
	Total       float64
	Scans       []SlowScan
}

type SlowScan struct {
	Time      time.Time          `json:"time"`
	TotalUs   float64            `json:"totalUs"`
	Timings   map[string]float64 `json:"timings"`
	Database  string             `json:"database"`
	Table     string             `json:"table"`
	Index     string             `json:"index"`
	Rows      float64            `json:"rows"`
	Limit     float64            `json:"limit"`
	HasFilter bool               `json:"hasFilter"`
}

type TablesSample struct {
	Time      time.Time
	Missing   map[string]string
	Usage     []TableUsage
	Info      []TableInfo
	Names     []TableName
	Fragments []TableFragment
}

type TableUsage struct {
	Database, Table                string
	Memory, FreeMemory, DiskMemory float64
}

type TableInfo struct {
	TableID         int
	ReadBackup      bool
	FullyReplicated bool
	Storage         string
	Balance         string
}

type TableName struct {
	TableID int
	FQName  string // database/schema/table
}

type TableFragment struct {
	TableID, Partition, Fragment, Primary, Alive int
}

type FragmentSample struct {
	Time time.Time
	Took time.Duration
	Rows []FragmentRow
}

// FragmentRow holds the counters of one replica of one fragment since the
// start of its node. A write counts on every replica.
type FragmentRow struct {
	NodeID, Instance, TableID, Fragment                int
	Name, Parent, Type                                 string
	Reads, Inserts, Updates, Writes, Deletes, Scans    float64
	ScanRowsExamined, ScanRowsReturned, KeyBytes, Refs float64
	// Commits are committed changes of rows, without what the TTL purge deletes.
	Commits float64
}

type TransactionsSample struct {
	Time         time.Time
	Missing      map[string]string
	Transactions []Transaction
	Locks        []Lock
	Names        []TableName
	// Truncated is set when there were more rows than are read.
	Truncated bool
}

type Transaction struct {
	NodeID, Instance int
	ID               string // hexadecimal: exceeds the integers of JavaScript
	State            string
	Operations       int
	Outstanding      int
	InactiveSeconds  int
	ClientNodeID     int
}

type Lock struct {
	NodeID, Instance, TableID, Fragment int
	RowID, TransID                      string
	Mode, State, Operation              string
	DurationMs                          int64
	LockNum                             int64
	WaitingFor                          int64 // 0 when it does not wait
}

type QuotaSample struct {
	Time      time.Time
	Took      time.Duration
	Databases []mgm.Quota
	Users     []mgm.Quota
	// UsersError is why Users is empty.
	UsersError string

	// Usage and the switches come from ndbinfo. UsageError is why they are
	// missing.
	Usage      []DatabaseUsage
	UsageError string
	// LimitsOn and LimitsOff count the data nodes by ActivateRateLimits.
	LimitsOn, LimitsOff int
	// MySQLUsersOff: the MySQL server does not tell the data nodes which user
	// a transaction is of, so that limits of MySQL users have no effect.
	MySQLUsersOff bool
}

// DatabaseUsage is in bytes, of the data node that has most of the database.
type DatabaseUsage struct {
	Database     string
	Memory, Disk float64
}
