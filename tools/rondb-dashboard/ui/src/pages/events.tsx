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

import { useEffect, useMemo, useState } from "react";
import { type Event, type Events, get, LoggedOut } from "../api";
import { Header } from "../app";
import { Card, Empty } from "../components";
import { dateTime } from "../format";

const KEEP = 5000;
const EVERY_MS = 5000;

export function EventsPage() {
  const [list, setList] = useState<Event[]>([]);
  const [info, setInfo] = useState<Omit<Events, "events"> | null>(null);
  const [error, setError] = useState("");
  const [text, setText] = useState("");
  const [node, setNode] = useState("");
  const [shown, setShown] = useState(200);

  useEffect(() => {
    let after = 0;
    let stop = false;
    let timer: ReturnType<typeof setTimeout>;
    const load = async (refresh: boolean) => {
      try {
        const r = await get<Events>(`events?after=${after}`, undefined, refresh);
        if (stop) return;
        const first = after === 0;
        after = r.events.at(-1)?.seq ?? after;
        setInfo(r);
        setError("");
        setList((old) => (first ? r.events : r.events.length ? [...old, ...r.events].slice(-KEEP) : old));
      } catch (e) {
        if (stop) return;
        setError(e instanceof LoggedOut ? "Your session ended. Reload the page to log in again." : (e as Error).message);
        if (e instanceof LoggedOut) return;
      }
      timer = setTimeout(() => load(true), EVERY_MS);
    };
    load(false);
    return () => {
      stop = true;
      clearTimeout(timer);
    };
  }, []);

  const nodes = useMemo(() => [...new Set(list.map((e) => e.node).filter(Boolean))].sort((a, b) => a - b), [list]);
  const found = useMemo(() => {
    const t = text.toLowerCase();
    return list.filter((e) => (e.gap || !node || e.node === Number(node)) && (!t || e.text.toLowerCase().includes(t))).reverse();
  }, [list, text, node]);

  return (
    <>
      <Header title="Events" text="The cluster log: restarts, checkpoints, connections, backups and errors." />
      <main tabIndex={-1} id="content">
        {(error || (info && !info.server)) && (
          <aside className="notes" role="status">
            <strong>New events are not received.</strong> {error || info?.error || "No management server is connected yet."}
          </aside>
        )}
        <Card
          title="Cluster log"
          note="The time is when the dashboard received the event: the management server does not send one. It also does not say how severe an event is. Periodic statistics are left out."
        >
          <div className="tools">
            <input type="search" value={text} placeholder="Filter by text" aria-label="Filter by text" onChange={(e) => setText(e.target.value)} />
            <select aria-label="Node" value={node} onChange={(e) => setNode(e.target.value)}>
              <option value="">All nodes</option>
              {nodes.map((n) => (
                <option key={n} value={n}>
                  Node {n}
                </option>
              ))}
            </select>
          </div>
          {found.length === 0 ? (
            <Empty>{list.length ? "Nothing matches the filter." : "No events since the dashboard started."}</Empty>
          ) : (
            <div className="scroll" tabIndex={0} role="region" aria-label="Events">
              <table className="events">
                <thead>
                  <tr>
                    <th>Received</th>
                    <th>Node</th>
                    <th>Event</th>
                  </tr>
                </thead>
                <tbody>
                  {found.slice(0, shown).map((e) => (
                    <tr key={e.seq} className={e.gap ? "gap" : ""}>
                      <td>{dateTime(e.time)}</td>
                      <td>{e.node || "–"}</td>
                      <td>{e.text}</td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          )}
          {found.length > shown && (
            <button type="button" className="more" onClick={() => setShown(shown + 200)}>
              Show more ({found.length - shown} hidden)
            </button>
          )}
        </Card>
      </main>
    </>
  );
}
