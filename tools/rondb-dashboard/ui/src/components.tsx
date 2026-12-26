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

import { type ReactNode, useEffect, useId, useMemo, useRef, useState } from "react";
import type { Page, Ready, Severity, State, Verdict } from "./api";
import { ago } from "./format";

const icons = {
  ok: "M3.5 8.5l3 3 6-7",
  bad: "M4 4l8 8M12 4l-8 8",
  warn: "M8 3v6M8 12v.6",
  info: "M8 7v6M8 3.4V4",
  wait: "M8 4v4l3 2",
  off: "M4 8h8",
  ask: "M5.6 6a2.4 2.4 0 1 1 3.3 2.2c-.6.3-.9.7-.9 1.3M8 12v.6",
} as const;

const states: Record<string, [keyof typeof icons, string, string]> = {
  up: ["ok", "good", "Up"],
  starting: ["wait", "warn", "Starting"],
  stopping: ["wait", "warn", "Stopping"],
  down: ["bad", "bad", "Down"],
  unused: ["off", "none", "Unused slot"],
  unknown: ["ask", "none", "Unknown"],
  healthy: ["ok", "good", "Healthy"],
  degraded: ["warn", "warn", "Degraded"],
  critical: ["bad", "bad", "Critical"],
  warning: ["warn", "warn", "Warning"],
  info: ["info", "none", "Note"],
};

/** State as icon, word and colour together. */
export function Status({ value, label }: { value: State | Verdict | Severity; label?: string }) {
  const [icon, tone, word] = states[value] ?? states.unknown!;
  return (
    <span className={`status tone-${tone}`}>
      <svg viewBox="0 0 16 16" aria-hidden="true">
        <path d={icons[icon]} />
      </svg>
      {label ?? word}
    </span>
  );
}

export function Card({
  title,
  note,
  actions,
  children,
  className = "",
}: {
  title?: ReactNode;
  note?: ReactNode;
  actions?: ReactNode;
  children: ReactNode;
  className?: string;
}) {
  return (
    <section className={`card ${className}`}>
      {(title || actions) && (
        <header>
          <div>
            {title && <h2>{title}</h2>}
            {note && <p className="note">{note}</p>}
          </div>
          {actions}
        </header>
      )}
      {children}
    </section>
  );
}

/** One square per expected server, filled when it is ready. */
export function Pips({ value }: { value: Ready }) {
  const total = Math.max(value.ready, value.expected);
  if (total > 24) return null;
  return (
    <span className="pips" aria-hidden="true">
      {Array.from({ length: total }, (_, i) => (
        <i key={i} className={value.stale ? "stale" : i < value.ready ? "on" : "off"} />
      ))}
    </span>
  );
}

export function Meter({ used, total, warn = 85, bad = 95, label }: { used: number; total: number; warn?: number; bad?: number; label: string }) {
  const p = total > 0 ? (100 * used) / total : 0;
  const tone = p > bad ? "bad" : p > warn ? "warn" : "plain";
  return (
    <span className={`meter ${tone}`} role="meter" aria-label={label} aria-valuenow={Math.round(p)} aria-valuemin={0} aria-valuemax={100}>
      <i style={{ width: `${Math.min(100, p)}%` }} />
    </span>
  );
}

/** What is missing or old on a page, or that it is still loading. Nothing when all is well. */
export function Notes({ page, error }: { page: Page | null; error: string }) {
  if (!page && !error) return <Empty>Loading…</Empty>;
  const stale = page?.sources.filter((s) => s.stale) ?? [];
  if (!error && !page?.notes.length && !stale.length) return null;
  return (
    <aside className="notes" role="status">
      <strong>{error ? "This page is not up to date." : "Some data is missing."}</strong>
      <ul>
        {error && <li>{error}</li>}
        {stale.map((s) => (
          <li key={s.name}>
            {sourceNames[s.name] ?? s.name}: last answer {ago(s.at)}.
          </li>
        ))}
        {page?.notes.map((n) => <li key={n}>{n}</li>)}
      </ul>
    </aside>
  );
}

const sourceNames: Record<string, string> = {
  ndbinfo: "Data nodes (ndbinfo)",
  management: "Management servers",
  mysql: "MySQL servers",
  rest: "REST servers",
  lakeSync: "lakeSync servers",
};

/** A modal dialog. The browser keeps the focus in it, and Escape closes it. */
export function Dialog({ title, onClose, children }: { title: string; onClose: () => void; children: ReactNode }) {
  const ref = useRef<HTMLDialogElement>(null);
  const id = useId();
  useEffect(() => ref.current?.showModal(), []);
  return (
    <dialog ref={ref} aria-labelledby={id} onClose={onClose}>
      <h2 id={id}>{title}</h2>
      {children}
      <button type="button" className="close" aria-label="Close" onClick={() => ref.current?.close()}>
        ×
      </button>
    </dialog>
  );
}

export function Empty({ children }: { children: ReactNode }) {
  return <p className="empty">{children}</p>;
}

export function Choice<T extends string | number>({
  label,
  value,
  options,
  onChange,
}: {
  label: string;
  value: T;
  options: { value: T; label: string }[];
  onChange: (v: T) => void;
}) {
  return (
    <div className="choice" role="group" aria-label={label}>
      {options.map((o) => (
        <button key={String(o.value)} type="button" aria-pressed={o.value === value} onClick={() => onChange(o.value)}>
          {o.label}
        </button>
      ))}
    </div>
  );
}

export interface Column<T> {
  key: string;
  title: string;
  hint?: string;
  /** What the column is sorted by. Without it the column cannot be sorted. */
  sort?: (row: T) => number | string;
  cell: (row: T) => ReactNode;
  number?: boolean;
}

export function Table<T>({
  rows,
  columns,
  id,
  initial,
  search,
  searchLabel = "Filter",
  detail,
  limit = 100,
  empty = "Nothing to show.",
  tools,
}: {
  rows: T[];
  columns: Column<T>[];
  id: (row: T) => string;
  /** Key of the column that is sorted at first, descending. */
  initial?: string;
  search?: (row: T) => string;
  searchLabel?: string;
  detail?: (row: T) => ReactNode;
  limit?: number;
  empty?: ReactNode;
  tools?: ReactNode;
}) {
  const [by, setBy] = useState<{ key: string; down: boolean }>({ key: initial ?? "", down: true });
  const [text, setText] = useState("");
  const [open, setOpen] = useState<string | null>(null);
  const [shown, setShown] = useState(limit);
  useEffect(() => setShown(limit), [text, limit]);

  const sorted = useMemo(() => {
    const words = text.toLowerCase().split(/\s+/).filter(Boolean);
    const list = search ? rows.filter((r) => words.every((w) => search(r).toLowerCase().includes(w))) : [...rows];
    const f = columns.find((c) => c.key === by.key)?.sort;
    if (f) {
      list.sort((a, b) => {
        const [x, y] = [f(a), f(b)];
        const d = typeof x === "string" ? x.localeCompare(String(y)) : x - Number(y);
        return by.down ? -d : d;
      });
    }
    return list;
    // columns are created anew with every render and only change with the page
  }, [rows, text, by, search]);

  return (
    <>
      {(search || tools) && (
        <div className="tools">
          {search && (
            <input type="search" value={text} placeholder={searchLabel} aria-label={searchLabel} onChange={(e) => setText(e.target.value)} />
          )}
          {tools}
        </div>
      )}
      {sorted.length === 0 ? (
        <Empty>{rows.length && text ? `Nothing matches “${text}”.` : empty}</Empty>
      ) : (
        <div className="scroll" tabIndex={0} role="region" aria-label="Table">
          <table>
            <thead>
              <tr>
                {columns.map((c) => (
                  <th
                    key={c.key}
                    className={c.number ? "n" : ""}
                    title={c.hint}
                    aria-sort={by.key === c.key ? (by.down ? "descending" : "ascending") : undefined}
                  >
                    {c.sort ? (
                      <button type="button" onClick={() => setBy({ key: c.key, down: by.key === c.key ? !by.down : !!c.number })}>
                        {c.title}
                        <span aria-hidden="true">{by.key === c.key ? (by.down ? " ↓" : " ↑") : ""}</span>
                      </button>
                    ) : (
                      c.title
                    )}
                  </th>
                ))}
              </tr>
            </thead>
            <tbody>
              {sorted.slice(0, shown).map((r) => {
                const k = id(r);
                return [
                  <tr key={k} className={open === k ? "open" : ""}>
                    {columns.map((c, i) => (
                      <td key={c.key} className={c.number ? "n" : ""}>
                        {i === 0 && detail ? (
                          <button type="button" className="expand" aria-expanded={open === k} onClick={() => setOpen(open === k ? null : k)}>
                            {c.cell(r)}
                          </button>
                        ) : (
                          c.cell(r)
                        )}
                      </td>
                    ))}
                  </tr>,
                  open === k && detail && (
                    <tr key={`${k}-detail`} className="detail">
                      <td colSpan={columns.length}>{detail(r)}</td>
                    </tr>
                  ),
                ];
              })}
            </tbody>
          </table>
        </div>
      )}
      {sorted.length > shown && (
        <button type="button" className="more" onClick={() => setShown(shown + limit)}>
          Show more ({sorted.length - shown} hidden)
        </button>
      )}
    </>
  );
}
