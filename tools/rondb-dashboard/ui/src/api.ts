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

import { useCallback, useEffect, useRef, useState } from "react";

export interface SourceState {
  name: string;
  at: string | null;
  stale: boolean;
  error?: string;
}
export interface Page {
  at: string;
  sources: SourceState[];
  notes: string[];
}
export interface Series {
  times: number[];
  values: Record<string, (number | null)[]>;
}
export interface Me {
  user: string;
  cluster: string;
  version: string;
  demo: boolean;
  management: boolean;
  rest: boolean;
  lakeSync: boolean;
  /** May change limits and start backups. */
  admin: boolean;
  backups: boolean;
}
export type Severity = "critical" | "warning" | "info";
export interface Finding {
  rule: string;
  subject: string;
  severity: Severity;
  title: string;
  value: string;
  limit: string;
  action: string;
  page: string;
  since: string;
}
export interface Ready {
  configured: boolean;
  ready: number;
  expected: number;
  stale: boolean;
}
export type Verdict = "healthy" | "degraded" | "down" | "unknown";
export interface Overview extends Page {
  verdict: Verdict;
  findings: Finding[];
  dataNodes: Ready;
  nodeGroups: number;
  replicas: number;
  management: Ready;
  mysql: Ready;
  rest: Ready;
  lakeSync: Ready;
  memory: { node: string; used: number; total: number }[];
  series: Series;
}
export type State = "up" | "starting" | "stopping" | "down" | "unused" | "unknown";
export interface DataNode {
  id: number;
  name: string;
  state: State;
  phase: number;
  version: string;
  address: string;
  uptime: number;
  president: boolean;
}
export interface TierServer {
  name: string;
  address: string;
  state: State;
  detail?: string;
  version: string;
  uptime: number;
  nodeIds: number[];
}
export interface Tier extends Ready {
  servers: TierServer[];
}
export interface Link {
  from: number;
  to: number;
  state: State;
  overloaded: boolean;
  encrypted: boolean;
  reconnects: number;
  sendRate: number | null;
}
export interface Topology extends Page {
  nodeGroups: { id: number; expected: number; started: number; nodes: DataNode[] }[];
  replicasExpected: number;
  management: Tier;
  mysql: Tier;
  rest: Tier;
  lakeSync: Tier;
  others: { process: string; host: string; version: string; nodeIds: number[] }[];
  links: Link[];
  arbitrator: number;
  arbitratorKnown: boolean;
  arbitratorRunning: boolean;
}
export interface Use {
  name: string;
  used: number;
  total: number;
}
export interface NodeDetail extends DataNode {
  group: number;
  memory: Use[];
  resources: { name: string; used: number; reserved: number; max: number }[];
  threads: { number: number; name: string; user: number; system: number; bufferFull: number }[];
  redo: Use[];
  undo: Use[];
  diskPages: { hitRatio: number | null; logWaits: number } | null;
  restart: { status: string; seconds: number } | null;
}
export interface Nodes extends Page {
  nodes: NodeDetail[];
  checkpoints: { status: string; tables: number }[];
  series: Series;
}
export interface Statement {
  schema: string;
  digest: string;
  text: string;
  count: number;
  totalMs: number;
  meanMs: number;
  maxMs: number;
  examined: number;
  sent: number;
  affected: number;
  errors: number;
  first: string;
  last: string;
  servers: string[];
}
export interface MySQL extends Page {
  tier: Ready;
  servers: (TierServer & {
    connections: number | null;
    running: number | null;
    statements: string;
    since: string | null;
    dropped: number;
  })[];
  statements: Statement[];
  series: Series;
}
export interface Latency {
  requests: number;
  mean: number | null;
  p50: number | null;
  p95: number | null;
  p99: number | null;
}
export interface Rest extends Page {
  tier: Ready;
  servers: (TierServer & {
    connections: number | null;
    buffers: Record<string, Record<string, number>> | null;
    bufferEvents: Record<string, Record<string, number>> | null;
  })[];
  endpoints: { name: string; latency: Latency | null }[];
  series: Series;
}
export interface SlowScans {
  servers: { name: string; error: string; enabled: boolean; thresholdUs: number; total: number }[];
  scans: {
    time: string;
    totalUs: number;
    timings: Record<string, number>;
    database: string;
    table: string;
    index: string;
    rows: number;
    limit: number;
    hasFilter: boolean;
    server: string;
  }[];
}
export interface TableRow {
  id: number;
  database: string;
  name: string;
  memory: number;
  free: number;
  disk: number;
  partitions: number;
  readBackup: boolean;
  fullyReplicated: boolean;
  reads: number | null;
  writes: number | null;
  scans: number | null;
  skew: number;
  busiest: number;
}
export interface Tables extends Page {
  tables: TableRow[];
  loadMinutes: number;
}
export interface HeatRow {
  table: string;
  fragment: number;
  node: number;
  mean: number;
  values: (number | null)[];
}
export interface Heatmap extends Page {
  times: number[];
  rows: HeatRow[];
  hidden: number;
  tables: string[];
}
export interface Transactions extends Page {
  taken: string;
  transactions: {
    node: number;
    id: string;
    state: string;
    operations: number;
    outstanding: number;
    inactive: number;
    client: string;
    locks: number;
    waiting: boolean;
  }[];
  waits: {
    node: number;
    table: string;
    fragment: number;
    row: string;
    waiter: string;
    waiterMode: string;
    operation: string;
    waitMs: number;
    holder: string;
    holderMode: string;
    holderWaits: boolean;
  }[];
}
export interface Event {
  seq: number;
  time: string;
  node: number;
  text: string;
  server: string;
  gap: boolean;
}
export interface Events {
  events: Event[];
  server: string;
  error: string;
  configured: boolean;
}

export interface Limits {
  memoryMb: number;
  diskGb: number;
  ratePerSec: number;
  transactionRows: number;
  transactions: number;
  complexQueries: number;
}
export interface QuotaRow {
  name: string;
  limits: Limits;
  set: boolean;
  memory: number | null;
  disk: number | null;
  locked: boolean;
}
export interface Quotas extends Page {
  databases: QuotaRow[];
  users: QuotaRow[];
  /** Whether the data nodes limit rates. Empty when that is not known. */
  rateLimits: "" | "on" | "off" | "partly";
  mysqlUsersOff: boolean;
  maxLimit: number;
}
export type BackupState = "complete" | "incomplete" | "running" | "failed";
export interface Backup {
  id: string;
  state: BackupState;
  time: string;
  bytes: number;
  files: number;
  schema: boolean;
  nodes: number[];
  missing: number[];
  job: string;
}
export interface BackupJob {
  name: string;
  state: BackupState;
  manual: boolean;
  started: string;
  finished: string | null;
  step: string;
  message: string;
}
export type Backups =
  | { configured: false; at?: undefined; jobs?: undefined }
  | {
      configured: true;
      at: string;
      location: string;
      retention: string;
      schedule: string;
      suspended: boolean;
      last: string | null;
      backups: Backup[];
      jobs: BackupJob[];
      storageError: string;
      jobsError: string;
    };

export class LoggedOut extends Error {}

export async function get<T>(path: string, signal?: AbortSignal, refresh = false): Promise<T> {
  const r = await fetch(`/api/${path}`, { signal, headers: refresh ? { "X-Refresh": "1" } : {} });
  return read<T>(r);
}

export async function post<T>(path: string, body?: unknown): Promise<T> {
  const r = await fetch(`/api/${path}`, {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(body ?? {}),
  });
  return read<T>(r);
}

async function read<T>(r: Response): Promise<T> {
  const body = await r.json().catch(() => ({ error: `The dashboard answered with status ${r.status}.` }));
  if (r.status === 401) throw new LoggedOut(body.error);
  if (!r.ok) throw new Error(body.error);
  return body as T;
}

export const REFRESH_MS = 10_000;

let onLoggedOut = () => {};
export function setLoggedOut(f: () => void) {
  onLoggedOut = f;
}

export interface Loaded<T> {
  data: T | null;
  /** Of the last request. data is then the one before. */
  error: string;
  reload: () => void;
}

/** Loads path and repeats it while the page is visible. The old data stays until the new is there. */
export function useApi<T>(path: string, everyMs = REFRESH_MS): Loaded<T> {
  const [data, setData] = useState<T | null>(null);
  const [error, setError] = useState("");
  const loaded = useRef("");
  const load = useRef<(refresh: boolean) => void>(() => {});

  useEffect(() => {
    let current: AbortController | null = null;
    const run = async (refresh: boolean) => {
      current?.abort();
      const c = new AbortController();
      current = c;
      try {
        const v = await get<T>(path, c.signal, refresh);
        if (c.signal.aborted) return;
        loaded.current = path;
        setData(v);
        setError("");
      } catch (e) {
        if (c.signal.aborted) return;
        // The answer to another question must not stand under this one.
        if (loaded.current !== path) setData(null);
        if (e instanceof LoggedOut) onLoggedOut();
        else if (e instanceof TypeError) setError("The dashboard does not answer.");
        else setError((e as Error).message);
      }
    };
    load.current = run;
    run(false);
    const t = everyMs > 0 ? setInterval(() => !document.hidden && run(true), everyMs) : undefined;
    const visible = () => !document.hidden && everyMs > 0 && run(true);
    document.addEventListener("visibilitychange", visible);
    return () => {
      current?.abort();
      clearInterval(t);
      document.removeEventListener("visibilitychange", visible);
    };
  }, [path, everyMs]);

  return { data, error, reload: useCallback(() => load.current(false), []) };
}

export interface Windows {
  minutes5: number;
  hour: number;
  day: number;
}
export type SyncState = "current" | "following" | "late" | "failing" | "loading" | "unknown";
export interface SyncTable {
  name: string;
  mode: "append" | "mirror" | "";
  target: string;
  state: SyncState;
  delay: number | null;
  about: boolean;
  unsure: boolean;
  upto: string | null;
  waiting: number;
  copied: Windows;
  lastCommit: string | null;
  commits: number;
  errors: number;
  asNull: number;
  lastGap: string | null;
}
export interface Sync extends Page {
  servers: { name: string; state: State; detail: string; capture: string | null; logBytes: number | null; tables: number }[];
  tables: SyncTable[];
  late: number;
  since: string | null;
  series: Series;
}
export interface TTLTable {
  database: string;
  table: string;
  ttl: number;
  removed: Windows;
  total: number;
  last: string | null;
}
export interface TTL extends Page {
  read: string;
  since: string | null;
  step: number;
  servers: { name: string; state: string; window: string; error?: string }[];
  tables: TTLTable[];
  removed: Windows;
  /** What the series is about, empty for all tables. */
  table: string;
  series: Series;
}
