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


import { useState } from "react";
import { type Series, type Severity, type State, type Sync, type SyncState, type SyncTable, useApi } from "../api";
import { Frame, Range } from "../app";
import { Chart, type Line, palette } from "../chart";
import { Card, type Column, Empty, Status, Table } from "../components";
import { ago, bytes, counted, dateTime, duration, NONE, num } from "../format";

const states: Record<SyncState, { tone: State | Severity; label: string; order: number; text: string }> = {
  failing: { tone: "critical", label: "Fails", order: 5, text: "Commits fail. The changes wait on the volumes of the lakeSync servers. Their logs have the reason." },
  late: { tone: "warning", label: "Late", order: 4, text: "Changes wait for longer than the limit." },
  loading: { tone: "starting", label: "First load", order: 3, text: "Nothing is committed yet. lakeSync reads the whole table first." },
  unknown: { tone: "unknown", label: "Not known", order: 2, text: "The dashboard has not seen all writes since the last copied change, for example because it started later, or lakeSync does not answer. So it is not known whether changes wait." },
  following: { tone: "up", label: "Following", order: 1, text: "The table is being written, and the copy follows." },
  current: { tone: "up", label: "Up to date", order: 0, text: "Nothing was written since the last commit." },
};

const behind = (t: SyncTable) => (t.delay === null ? NONE : t.delay === 0 ? "0 s" : `${t.state === "unknown" || (t.state === "failing" && !t.waiting) ? "up to " : t.about ? "about " : ""}${duration(Math.round(t.delay))}`);

/** All tables, those that were most behind first: the chart draws the first ones. */
export function delayLines(values: Record<string, (number | null)[]>): Line[] {
  const peak = (k: string) => Math.max(0, ...(values[k] ?? []).map((v) => v ?? 0));
  const names = Object.keys(values).sort((a, b) => peak(b) - peak(a) || a.localeCompare(b));
  const drawn = names.slice(0, palette.length).sort();
  return [...drawn, ...names.slice(palette.length)].map((key) => ({ key, label: key }));
}

const inMinutes = (s: Series): Series => ({ ...s, values: Object.fromEntries(Object.entries(s.values).map(([k, l]) => [k, l.map((v) => (v === null ? null : v / 60))])) });

const columns = (d: Sync): Column<SyncTable>[] => [
  { key: "name", title: "Table", sort: (t) => t.name, cell: (t) => t.name },
  {
    key: "mode",
    title: "Copy",
    hint: "History: every change is a row. Mirror: the same rows as in RonDB.",
    sort: (t) => t.mode,
    cell: (t) => (t.mode === "append" ? "History" : t.mode === "mirror" ? "Mirror" : NONE),
  },
  { key: "state", title: "State", sort: (t) => states[t.state].order, cell: (t) => <Status value={states[t.state].tone} label={states[t.state].label} /> },
  { key: "delay", title: "Behind", hint: "For how long the oldest change waits that may not be in the Iceberg table", number: true, sort: (t) => t.delay ?? -1, cell: behind },
  {
    key: "waiting",
    title: "Writes since",
    hint: "About the number of changed rows in RonDB since the last change that was copied, counted once a minute",
    number: true,
    sort: (t) => t.waiting,
    cell: (t) => (t.waiting ? `≈ ${num(t.waiting)}` : t.state === "current" ? "0" : NONE),
  },
  { key: "m5", title: "Rows copied, 5 min", number: true, sort: (t) => t.copied.minutes5, cell: (t) => counted(t.copied.minutes5, d.since, 5) },
  { key: "hour", title: "1 hour", number: true, sort: (t) => t.copied.hour, cell: (t) => counted(t.copied.hour, d.since, 60) },
  { key: "day", title: "24 hours", number: true, sort: (t) => t.copied.day, cell: (t) => counted(t.copied.day, d.since, 1440) },
  { key: "commit", title: "Last commit", number: true, sort: (t) => t.lastCommit ?? "", cell: (t) => (t.lastCommit ? ago(t.lastCommit) : NONE) },
];

function Detail({ t }: { t: SyncTable }) {
  return (
    <>
      <p>
        {states[t.state].text}
        {t.unsure && " A write in the same minute as the last copied change cannot be told apart from one after it."}
      </p>
      <dl className="facts">
        {t.target && (
          <div>
            <dt>Iceberg table</dt>
            <dd>{t.target}</dd>
          </div>
        )}
        <div>
          <dt>Holds all changes up to</dt>
          <dd>
            {t.upto ? dateTime(t.upto) : NONE}
            {t.about && " (estimate)"}
          </dd>
        </div>
        <div>
          <dt>Commits</dt>
          <dd>{num(t.commits)}</dd>
        </div>
        <div>
          <dt>Errors</dt>
          <dd>{num(t.errors)}</dd>
        </div>
        <div>
          <dt title="Iceberg has no such value, for example the date 0000-00-00">Values written as NULL</dt>
          <dd>{num(t.asNull)}</dd>
        </div>
        <div>
          <dt title="No lakeSync server received them. The rows of that time were read again, but deletes and overwritten versions are missing.">Changes missing</dt>
          <dd>{t.lastGap ? `yes, since ${dateTime(t.lastGap)}` : "none seen"}</dd>
        </div>
      </dl>
      <p className="note">Commits, errors and NULL values count since the start of the lakeSync servers.</p>
    </>
  );
}

export function SyncPage() {
  const [minutes, setMinutes] = useState(60);
  const { data, error } = useApi<Sync>(`sync?minutes=${minutes}`);
  return (
    <Frame
      title="Iceberg sync"
      text="How far are the copies of tables in Apache Iceberg behind RonDB?"
      data={data}
      error={error}
      side={<Range value={minutes} onChange={setMinutes} />}
    >
      {(d) => (
        <>
          <Card title="Tables" note={d.since ? `Rows are counted since ${dateTime(d.since)}. * marks a time that is not covered in full.` : undefined}>
            <Table
              rows={d.tables}
              columns={columns(d)}
              id={(t) => t.name}
              initial="state"
              search={(t) => `${t.name} ${t.target}`}
              searchLabel="Find a table"
              detail={(t) => <Detail t={t} />}
              limit={50}
              empty="lakeSync copies no tables."
            />
          </Card>
          <div className="grid">
            <Chart
              title="Behind RonDB"
              note="A commit is made about once a minute, so the line of a table with writes goes up and down."
              series={inMinutes(d.series)}
              lines={delayLines(d.series.values)}
              format={(v) => (v == null ? NONE : duration(Math.round(v * 60)))}
              axis={(v) => `${num(v)} min`}
              limit={{ value: d.late / 60, label: "late" }}
              empty="No table has been copied yet."
            />
            <Card title="lakeSync servers" note="One server commits. The others capture the changes too, and take over when it stops.">
              {d.servers.length === 0 ? (
                <Empty>None was found.</Empty>
              ) : (
                <Table
                  rows={d.servers}
                  id={(s) => s.name}
                  columns={[
                    { key: "name", title: "Server", sort: (s) => s.name, cell: (s) => <b>{s.name}</b> },
                    { key: "state", title: "State", sort: (s) => s.state, cell: (s) => <Status value={s.state} /> },
                    { key: "detail", title: "Role", cell: (s) => s.detail || NONE },
                    { key: "capture", title: "Last change set", hint: "RonDB sends one every 2 seconds, also without changes", number: true, cell: (s) => (s.capture ? ago(s.capture) : NONE) },
                    { key: "log", title: "Log", hint: "Changes on the volume of the server", number: true, cell: (s) => bytes(s.logBytes) },
                  ]}
                />
              )}
            </Card>
          </div>
        </>
      )}
    </Frame>
  );
}
