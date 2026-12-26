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

import { type ReactNode, useCallback, useEffect, useState } from "react";
import { get, LoggedOut, type Me, type Page, post, setLoggedOut } from "./api";
import { Choice, Notes } from "./components";
import { ago } from "./format";
import { Login } from "./login";
import { BackupsPage } from "./pages/backups";
import { EventsPage } from "./pages/events";
import { HeatmapPage } from "./pages/heatmap";
import { MySQLPage } from "./pages/mysql";
import { NodesPage } from "./pages/nodes";
import { OverviewPage } from "./pages/overview";
import { QuotasPage } from "./pages/quotas";
import { RestPage } from "./pages/rest";
import { SyncPage } from "./pages/sync";
import { TablesPage } from "./pages/tables";
import { TopologyPage } from "./pages/topology";
import { TransactionsPage } from "./pages/transactions";
import { TTLPage } from "./pages/ttl";

interface Route {
  path: string;
  title: string;
  page: (props: { me: Me }) => ReactNode;
  shown?: (me: Me) => boolean;
}

const routes: { heading?: string; items: Route[] }[] = [
  {
    items: [
      { path: "overview", title: "Overview", page: OverviewPage },
      { path: "topology", title: "Topology", page: TopologyPage },
    ],
  },
  {
    heading: "Services",
    items: [
      { path: "nodes", title: "Data nodes", page: NodesPage },
      { path: "mysql", title: "MySQL servers", page: MySQLPage },
      { path: "rest", title: "REST servers", page: RestPage, shown: (m) => m.rest },
      { path: "sync", title: "Iceberg sync", page: SyncPage, shown: (m) => m.lakeSync },
    ],
  },
  {
    heading: "Find the cause",
    items: [
      { path: "tables", title: "Tables", page: TablesPage },
      { path: "heatmap", title: "Fragment heatmap", page: HeatmapPage },
      { path: "ttl", title: "TTL clean-up", page: TTLPage, shown: (m) => m.rest },
      { path: "transactions", title: "Transactions", page: TransactionsPage },
      { path: "events", title: "Events", page: EventsPage, shown: (m) => m.management },
    ],
  },
  {
    heading: "Manage",
    items: [
      { path: "quotas", title: "Quotas and limits", page: QuotasPage, shown: (m) => m.management },
      { path: "backups", title: "Backups", page: BackupsPage },
    ],
  },
];

const current = () => location.hash.replace(/^#\/?/, "").split("?")[0] || "overview";

export function Logo() {
  return (
    <svg viewBox="0 0 32 32" aria-hidden="true">
      <rect width="32" height="32" rx="6" fill="#161616" stroke="#ffdf00" strokeWidth="1" />
      <g fill="#ffdf00">
        <rect x="7" y="7" width="8" height="8" rx="1.5" />
        <rect x="17" y="7" width="8" height="8" rx="1.5" />
        <rect x="7" y="17" width="8" height="8" rx="1.5" />
      </g>
      <rect x="17" y="17" width="8" height="8" rx="1.5" fill="#fe8c00" />
    </svg>
  );
}

export function App() {
  const [me, setMe] = useState<Me | null | undefined>();
  const [error, setError] = useState("");
  const [path, setPath] = useState(current);
  const [menu, setMenu] = useState(false);

  const load = useCallback(() => {
    get<Me>("me").then(
      (m) => {
        setMe(m);
        setError("");
      },
      (e) => (e instanceof LoggedOut ? setMe(null) : setError(e.message)),
    );
  }, []);
  useEffect(() => {
    setLoggedOut(() => setMe(null));
    load();
    const changed = () => {
      setPath(current());
      setMenu(false);
      scrollTo(0, 0);
    };
    addEventListener("hashchange", changed);
    return () => removeEventListener("hashchange", changed);
  }, [load]);

  const route = routes.flatMap((g) => g.items).find((r) => r.path === path && (!me || !r.shown || r.shown(me)));
  useEffect(() => {
    document.title = me && route ? `${route.title} · RonDB Dashboard` : "RonDB Dashboard";
  }, [route, me]);

  if (error) {
    return (
      <main>
        <p className="problem">
          The dashboard does not answer: {error}{" "}
          <button type="button" className="quiet" onClick={load}>
            Try again
          </button>
        </p>
      </main>
    );
  }
  if (me === undefined) return null;
  if (me === null) return <Login onDone={load} />;
  const logout = () => post("logout").finally(() => setMe(null));
  const Shown = route?.page;
  return (
    <div className="app">
      <a className="skip" href="#content" onClick={(e) => { e.preventDefault(); document.querySelector<HTMLElement>("main")?.focus(); }}>
        Skip to the content
      </a>
      <div className={menu ? "nav open" : "nav"}>
        <div className="top">
          <a className="brand" href="#/overview">
            <Logo />
            <span>
              RonDB<small>Dashboard</small>
            </span>
          </a>
          <button type="button" className="burger" aria-expanded={menu} onClick={() => setMenu(!menu)}>
            Menu
          </button>
        </div>
        <nav aria-label="Pages">
          {routes.map((g) => (
            <div key={g.heading ?? ""}>
              {g.heading && <p>{g.heading}</p>}
              {g.items
                .filter((r) => !r.shown || r.shown(me))
                .map((r) => (
                  <a key={r.path} href={`#/${r.path}`} aria-current={r.path === path ? "page" : undefined}>
                    {r.title}
                  </a>
                ))}
            </div>
          ))}
        </nav>
        <footer>
          {me.cluster && (
            <span>
              Cluster <b>{me.cluster}</b>
            </span>
          )}
          <span>
            Logged in as <b>{me.user}</b>
          </span>
          <button type="button" onClick={logout}>
            Log out
          </button>
        </footer>
      </div>
      <div>
        {me.demo && <div className="demo">Demo: this cluster does not exist, all values are simulated.</div>}
        {Shown ? <Shown key={path} me={me} /> : <Header title="Page not found" text="Pick a page from the menu." />}
      </div>
    </div>
  );
}

export function Header({ title, text, at, children }: { title: string; text: string; at?: string; children?: ReactNode }) {
  return (
    <div className="band">
      <div>
        <h1>{title}</h1>
        <p>{text}</p>
      </div>
      <div className="side">
        {at && <Age at={at} />}
        {children}
      </div>
    </div>
  );
}

function Age({ at }: { at: string }) {
  const [, tick] = useState(0);
  useEffect(() => {
    const t = setInterval(() => tick((n) => n + 1), 5000);
    return () => clearInterval(t);
  }, []);
  return <span className="live">Updated {ago(at)}</span>;
}

export const ranges = [
  { value: 5, label: "5 min" },
  { value: 15, label: "15 min" },
  { value: 60, label: "1 h" },
];

export function Range({ value, onChange, options = ranges }: { value: number; onChange: (v: number) => void; options?: typeof ranges }) {
  return <Choice label="Time range" value={value} options={options} onChange={onChange} />;
}

/** The frame of a page: header, what is missing, and the content once there is some. */
export function Frame<T extends Page>({
  title,
  text,
  data,
  error,
  side,
  children,
}: {
  title: string;
  text: string;
  data: T | null;
  error: string;
  side?: ReactNode;
  children: (data: T) => ReactNode;
}) {
  return (
    <>
      <Header title={title} text={text} at={data?.at}>
        {side}
      </Header>
      <main tabIndex={-1} id="content">
        <Notes page={data} error={error} />
        {data && children(data)}
      </main>
    </>
  );
}
