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

import { type FormEvent, type ReactNode, useState } from "react";
import { type Limits, type Me, post, type QuotaRow, type Quotas, useApi } from "../api";
import { Frame } from "../app";
import { Card, type Column, Dialog, Meter, Table } from "../components";
import { bytes, NONE, percent } from "../format";

type Kind = "database" | "user";

export const NO_LIMITS: Limits = { memoryMb: 0, diskGb: 0, ratePerSec: 0, transactionRows: 0, transactions: 0, complexQueries: 0 };

const fields: { key: keyof Limits; title: string; unit?: string; hint: string; onlyDatabase?: boolean }[] = [
  { key: "memoryMb", title: "Memory", unit: "MiB", onlyDatabase: true, hint: "For each data node, 2 or more. RonDB refuses writes from 115% of it on, until the use is down to 105%. Whole pages count, so deleting some rows may not lower it." },
  { key: "diskGb", title: "Disk", unit: "GiB", onlyDatabase: true, hint: "For columns on disk, for each data node. The tablespaces need room for it." },
  { key: "ratePerSec", title: "CPU time per second", unit: "µs", hint: "For each data node. RonDB estimates it from the work: about 0.5 µs for a lookup of a small row, more for writes and large rows." },
  { key: "transactionRows", title: "Rows per transaction", hint: "Rows that one transaction changes or locks." },
  { key: "transactions", title: "Parallel transactions", onlyDatabase: true, hint: "Transactions at the same time." },
];

/** The limits of a form, or a message about the first field that is wrong. Empty means no limit. */
export function readLimits(text: Record<string, string>, max: number, before = NO_LIMITS): Limits | string {
  const out = { ...before };
  for (const f of fields) {
    const t = text[f.key]?.trim();
    if (t === undefined) continue;
    if (!/^\d*$/.test(t)) return `${f.title}: enter a whole number, or nothing for no limit.`;
    const n = Number(t);
    if (n > max) return `${f.title}: the largest value is ${max.toLocaleString("en-US")}.`;
    out[f.key] = n;
  }
  return out;
}

const limit = (n: number) => (n === 0 ? NONE : n.toLocaleString("en-US"));

function Quota({ used, quota, label }: { used: number | null; quota: number; label: string }) {
  if (!quota) return <>{bytes(used)}</>;
  return (
    <span className="quota">
      <span>
        {bytes(used)} of {bytes(quota)}
        {used !== null && <b> {percent((100 * used) / quota)}</b>}
      </span>
      {used !== null && <Meter used={used} total={quota} warn={90} bad={99.9} label={label} />}
    </span>
  );
}

const columns = (kind: Kind, edit: ((r: QuotaRow) => void) | null): Column<QuotaRow>[] => {
  const share = (used: number | null, quota: number) => (quota ? (used ?? 0) / quota : -1);
  const all: (Column<QuotaRow> | false)[] = [
    { key: "name", title: kind === "database" ? "Database" : "User", sort: (r) => r.name, cell: (r) => <b>{r.name}</b> },
    kind === "database" && {
      key: "memory",
      title: "Memory",
      number: true,
      hint: "Sorted by the used share of the quota",
      sort: (r) => share(r.memory, r.limits.memoryMb * 2 ** 20),
      cell: (r) => <Quota used={r.memory} quota={r.limits.memoryMb * 2 ** 20} label={`Memory quota of ${r.name}`} />,
    },
    kind === "database" && {
      key: "disk",
      title: "Disk",
      number: true,
      hint: "Sorted by the used share of the quota",
      sort: (r) => share(r.disk, r.limits.diskGb * 2 ** 30),
      cell: (r) => <Quota used={r.disk} quota={r.limits.diskGb * 2 ** 30} label={`Disk quota of ${r.name}`} />,
    },
    ...fields
      .filter((f) => f.key !== "memoryMb" && f.key !== "diskGb" && (kind === "database" || !f.onlyDatabase))
      .map((f) => ({ key: f.key, title: f.unit ? `${f.title} (${f.unit})` : f.title, number: true, hint: f.hint, sort: (r: QuotaRow) => r.limits[f.key], cell: (r: QuotaRow) => limit(r.limits[f.key]) })),
    edit !== null && {
      key: "edit",
      title: "",
      number: true,
      cell: (r) =>
        r.locked ? null : (
          <button type="button" className="quiet" onClick={() => edit(r)} aria-label={`${r.set ? "Change" : "Set"} the limits of ${r.name}`}>
            {r.set ? "Change" : "Set limits"}
          </button>
        ),
    },
  ];
  return all.filter((c) => c !== false);
};

interface Editing {
  kind: Kind;
  /** null: the name is typed too. */
  row: QuotaRow | null;
}

function Edit({ kind, row, max, off, onDone, onClose }: Editing & { max: number; off: boolean; onDone: () => void; onClose: () => void }) {
  const before = row?.limits ?? NO_LIMITS;
  const shown = fields.filter((f) => kind === "database" || !f.onlyDatabase);
  const [name, setName] = useState(row?.name ?? "");
  const [text, setText] = useState(() => Object.fromEntries(shown.map((f) => [f.key, before[f.key] ? String(before[f.key]) : ""])));
  const [problem, setProblem] = useState("");
  const [busy, setBusy] = useState(false);
  const [removing, setRemoving] = useState(false);

  /** null removes the entry */
  const save = async (after: Limits | null) => {
    setBusy(true);
    setProblem("");
    try {
      await post("quotas", { kind, name, before: row?.set ? before : null, after, remove: after === null });
      onDone();
    } catch (e) {
      setProblem((e as Error).message);
      setBusy(false);
    }
  };
  const submit = (e: FormEvent) => {
    e.preventDefault();
    const after = readLimits(text, max, before);
    if (typeof after === "string") return setProblem(after);
    const none = Object.values(after).every((v) => v === 0);
    if (none && !row?.set) return setProblem("Enter at least one limit.");
    if (none) return setRemoving(true);
    save(after);
  };
  const what = kind === "database" ? "database" : "user";
  return (
    <Dialog title={row ? `Limits of ${what} ${row.name}` : `Limits for a ${what}`} onClose={onClose}>
      {removing ? (
        <>
          <p>
            Remove all limits of {what} <b>{name}</b>? Its data stays as it is.
          </p>
          {problem && <p className="problem" role="alert">{problem}</p>}
          <footer>
            <button type="button" className="quiet" onClick={() => setRemoving(false)} disabled={busy}>
              Back
            </button>
            <button type="button" className="primary" onClick={() => save(null)} disabled={busy}>
              Remove the limits
            </button>
          </footer>
        </>
      ) : (
        <form onSubmit={submit}>
          <p className="note">An empty field means no limit.</p>
          {!row && (
            <label>
              <span>{kind === "database" ? "Database" : "User"}</span>
              <input required value={name} onChange={(e) => setName(e.target.value)} maxLength={64} autoComplete="off" spellCheck={false} />
              <small>
                {kind === "database"
                  ? "The database does not have to exist yet."
                  : "The name of the MySQL account. For REST clients it is the part of the API key before the dot, unless the servers use the whole key."}
              </small>
            </label>
          )}
          {shown.map((f) => (
            <label key={f.key}>
              <span>
                {f.title}
                {f.unit && ` (${f.unit})`}
              </span>
              <input inputMode="numeric" value={text[f.key]} onChange={(e) => setText({ ...text, [f.key]: e.target.value })} autoComplete="off" placeholder="No limit" />
              <small>{f.hint}</small>
            </label>
          ))}
          {off && <p className="note">Limits on the rate have no effect now: ActivateRateLimits is off.</p>}
          {problem && <p className="problem" role="alert">{problem}</p>}
          <footer>
            {row?.set && (
              <button type="button" className="quiet" onClick={() => setRemoving(true)} disabled={busy}>
                Remove the limits
              </button>
            )}
            <button type="submit" className="primary" disabled={busy}>
              {busy ? "Saving" : "Save"}
            </button>
          </footer>
        </form>
      )}
    </Dialog>
  );
}

export function QuotasPage({ me }: { me: Me }) {
  const { data, error, reload } = useApi<Quotas>("quotas", 30_000);
  const [editing, setEditing] = useState<Editing | null>(null);
  const edit = (kind: Kind) => (me.admin ? (row: QuotaRow) => setEditing({ kind, row }) : null);
  const add = (kind: Kind, label: string): ReactNode =>
    me.admin && (
      <button type="button" className="quiet" onClick={() => setEditing({ kind, row: null })}>
        {label}
      </button>
    );
  return (
    <Frame title="Quotas and limits" text="How much a database or a user may use." data={data} error={error}>
      {(d) => (
        <>
          {(d.rateLimits === "off" || d.rateLimits === "partly") && (
            <aside className="notes">
              <strong>{d.rateLimits === "off" ? "Rates per second are not limited now." : "Rates per second are limited on some data nodes only."}</strong>
              <p>
                RonDB counts them only with <code>ActivateRateLimits=1</code> in the configuration of the data nodes, which takes a rolling restart. In the Helm chart that is{" "}
                <code>rondbConfig.ActivateRateLimits: 1</code>. Quotas for memory and disk do not depend on it.
              </p>
            </aside>
          )}
          <Card title="Databases" note="Limits are for each data node. Memory and disk are what the database uses of the node that has most of it." actions={add("database", "Add a database")}>
            <Table
              rows={d.databases}
              columns={columns("database", edit("database"))}
              id={(r) => r.name}
              initial="memory"
              limit={50}
              search={(r) => r.name}
              searchLabel="Filter by name"
              empty="No database has tables in RonDB or limits."
            />
          </Card>
          <Card
            title="Users"
            note="A MySQL account, or an API key of the REST servers by its part before the dot. REST servers with RateLimit.FullAPIKey need the whole key, which cannot be set here. RonDB does not limit the memory or the parallel transactions of a user."
            actions={add("user", "Add a user")}
          >
            {d.mysqlUsersOff && (
              <p className="notes off">
                Limits of MySQL accounts have no effect now: the MySQL servers run without <code>ndb-user-rate-limits</code>. Limits of API keys need <code>RateLimit.Enable</code> in the REST servers,{" "}
                <code>rdrs.rateLimit.enable</code> in the Helm chart.
              </p>
            )}
            <Table rows={d.users} columns={columns("user", edit("user"))} id={(r) => r.name} initial="ratePerSec" limit={50} empty="No user has limits." />
          </Card>
          {!me.admin && <p className="note">Only the accounts in dashboard.adminUsers can change limits.</p>}
          {editing && (
            <Edit
              {...editing}
              max={d.maxLimit}
              off={d.rateLimits === "off"}
              onClose={() => {
                setEditing(null);
                reload();
              }}
              onDone={() => {
                setEditing(null);
                reload();
              }}
            />
          )}
        </>
      )}
    </Frame>
  );
}
