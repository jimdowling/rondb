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

import { useMemo, useState } from "react";
import { type Rest, type SlowScans, useApi } from "../api";
import { Frame, Range, ranges } from "../app";
import { Chart } from "../chart";
import { Card, Empty, Status, Table } from "../components";
import { dateTime, millis, num } from "../format";

const names: Record<string, string> = {
  "pk-read": "Primary key read",
  batch: "Batch read",
  scan: "Scan",
  ronsql: "RonSQL",
  feature_store: "Feature vector",
  batch_feature_store: "Batch of feature vectors",
  feature_store_scan: "Feature store scan",
  Rondis: "Rondis (Redis protocol)",
};
const title = (e: string) => names[e] ?? e;

export function RestPage() {
  const [minutes, setMinutes] = useState(15);
  const { data, error } = useApi<Rest>(`rest?minutes=${minutes}`);
  const last = (key: string) => data?.series.values[key]?.at(-1) ?? null;
  const busiest = useMemo(() => {
    const mean = (e: string) => {
      const v = (data?.series.values[`endpoint.${e}.requests`] ?? []).filter((x) => x !== null);
      return v.reduce((a, b) => a + b, 0) / (v.length || 1);
    };
    return (data?.endpoints ?? [])
      .map((e) => ({ name: e.name, mean: mean(e.name) }))
      .filter((e) => e.mean > 0)
      .sort((a, b) => b.mean - a.mean || a.name.localeCompare(b.name))
      .slice(0, 4)
      .map((e) => e.name)
      .sort()
      .join();
  }, [data]);
  const lines = useMemo(
    () => ({
      requests: (busiest || "none").split(",").map((e) => ({ key: `endpoint.${e}.requests`, label: title(e) })),
      errors: [{ key: "rest.errors", label: "Errors" }],
    }),
    [busiest],
  );
  const range = ranges.find((r) => r.value === minutes)?.label;
  return (
    <Frame title="REST servers" text="Requests, latency and slow scans of the REST servers." data={data} error={error} side={<Range value={minutes} onChange={setMinutes} />}>
      {(d) => (
        <>
          <Card title="Servers">
            <Table
              rows={d.servers}
              id={(s) => s.name}
              empty="None was found."
              columns={[
                { key: "name", title: "Server", sort: (s) => s.name, cell: (s) => <b>{s.name}</b> },
                { key: "state", title: "State", sort: (s) => s.state, cell: (s) => <Status value={s.state} /> },
                { key: "version", title: "Version", cell: (s) => s.version || "–" },
                { key: "connections", title: "Connections", number: true, sort: (s) => s.connections ?? -1, cell: (s) => num(s.connections) },
                { key: "request", title: "Request buffers used", number: true, cell: (s) => <Buffers pool={s.buffers?.request} /> },
                { key: "response", title: "Response buffers used", number: true, cell: (s) => <Buffers pool={s.buffers?.response} /> },
                {
                  key: "rejected",
                  title: "Rejected for lack of buffers",
                  hint: "Since the start of the server",
                  number: true,
                  cell: (s) => (s.bufferEvents ? num((s.bufferEvents.request?.rejected ?? 0) + (s.bufferEvents.response?.rejected ?? 0)) : "–"),
                },
              ]}
            />
          </Card>
          <div className="grid">
            <Chart title="Requests per second" note="The four busiest endpoints." series={d.series} lines={lines.requests} />
            <Chart title="Errors per second" note="Every answer other than 200." series={d.series} lines={lines.errors} />
          </div>
          <Card title="Endpoints" note={`Latency of the successful requests of the last ${range}, inside the REST server. Batch write and batch delete are not exported by this version of the REST server.`}>
            <Table
              rows={d.endpoints}
              id={(e) => e.name}
              initial="rate"
              empty="No metrics yet."
              columns={[
                {
                  key: "name",
                  title: "Endpoint",
                  sort: (e) => e.name,
                  cell: (e) => (
                    <>
                      {title(e.name)} {names[e.name] && e.name !== "Rondis" && <code>{e.name}</code>}
                    </>
                  ),
                },
                { key: "rate", title: "Requests/s", number: true, sort: (e) => last(`endpoint.${e.name}.requests`) ?? -1, cell: (e) => num(last(`endpoint.${e.name}.requests`)) },
                { key: "errors", title: "Errors/s", number: true, sort: (e) => last(`endpoint.${e.name}.errors`) ?? -1, cell: (e) => num(last(`endpoint.${e.name}.errors`)) },
                { key: "mean", title: "Mean", number: true, sort: (e) => e.latency?.mean ?? -1, cell: (e) => millis(e.latency?.mean) },
                { key: "p50", title: "p50", number: true, sort: (e) => e.latency?.p50 ?? -1, cell: (e) => millis(e.latency?.p50) },
                { key: "p95", title: "p95", number: true, sort: (e) => e.latency?.p95 ?? -1, cell: (e) => millis(e.latency?.p95) },
                { key: "p99", title: "p99", number: true, sort: (e) => e.latency?.p99 ?? -1, cell: (e) => millis(e.latency?.p99) },
              ]}
            />
          </Card>
          <Scans />
        </>
      )}
    </Frame>
  );
}

function Buffers({ pool }: { pool?: Record<string, number> }) {
  if (!pool) return <>–</>;
  return (
    <>
      {num(pool.in_use)} of {num(pool.allocated)}
    </>
  );
}

const stepNames: Record<string, string> = { execute: "Execute in the data nodes", next_result: "Fetch rows", json_serialize: "Write JSON", json_parse: "Read JSON" };

function Scans() {
  const { data, error } = useApi<SlowScans>("slow-scans", 30_000);
  if (error) return <Card title="Slow scans">{error}</Card>;
  if (!data) return null;
  const off = data.servers.filter((s) => !s.error && !s.enabled);
  const failed = data.servers.filter((s) => s.error);
  const on = data.servers.filter((s) => s.enabled);
  return (
    <Card title="Slow scans" note={on[0] ? `Scans that took longer than ${millis(on[0].thresholdUs / 1000)}, kept by each server since its start.` : undefined}>
      {failed.map((s) => (
        <p key={s.name} className="note">
          {s.name} did not answer: {s.error}
        </p>
      ))}
      {off.length > 0 && (
        <p className="off">
          {off.map((s) => s.name).join(", ")} {off.length === 1 ? "does" : "do"} not record slow scans. Set <code>Internal.ScanTimingEnabled</code> to true in the REST server
          configuration (<code>rdrs.internal.scanTimingEnabled</code> in the Helm chart) to turn it on.
        </p>
      )}
      {on.length > 0 &&
        (data.scans.length === 0 ? (
          <Empty>No scan was slower than the threshold.</Empty>
        ) : (
          <Table
            rows={data.scans}
            id={(s) => s.server + s.time + s.totalUs}
            limit={20}
            search={(s) => `${s.database}.${s.table} ${s.index} ${s.server}`}
            searchLabel="Filter by table, index or server"
            columns={[
              { key: "table", title: "Table", sort: (s) => `${s.database}.${s.table}`, cell: (s) => `${s.database}.${s.table}` },
              { key: "index", title: "Index", cell: (s) => s.index || "none, full table scan" },
              { key: "total", title: "Total", number: true, sort: (s) => s.totalUs, cell: (s) => millis(s.totalUs / 1000) },
              { key: "rows", title: "Rows", number: true, sort: (s) => s.rows, cell: (s) => num(s.rows) },
              { key: "server", title: "Server", sort: (s) => s.server, cell: (s) => s.server },
              { key: "time", title: "When", number: true, sort: (s) => Date.parse(s.time), cell: (s) => dateTime(s.time) },
            ]}
            detail={(s) => (
              <dl className="facts">
                {Object.entries(s.timings)
                  .filter(([, v]) => v > 0)
                  .sort((a, b) => b[1] - a[1])
                  .map(([k, v]) => (
                    <div key={k}>
                      <dt>{stepNames[k] ?? k.replaceAll("_", " ")}</dt>
                      <dd>{millis(v / 1000)}</dd>
                    </div>
                  ))}
                <div>
                  <dt>Limit</dt>
                  <dd>{s.limit || "none"}</dd>
                </div>
                <div>
                  <dt>Pushed-down filter</dt>
                  <dd>{s.hasFilter ? "yes" : "no"}</dd>
                </div>
              </dl>
            )}
          />
        ))}
    </Card>
  );
}
