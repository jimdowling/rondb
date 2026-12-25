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

import { type ReactNode, useState } from "react";
import { type Backup, type BackupJob, type Backups, type Me, post, useApi } from "../api";
import { Header } from "../app";
import { Card, type Column, Dialog, Status, Table } from "../components";
import { bytes, dateTime, duration, NONE } from "../format";

const steps: Record<string, string> = {
  "cluster-dependency-check": "Waiting for the cluster",
  "backup-metadata": "Users and schema",
  "run-native-backup": "Data nodes write the backup",
  "upload-native-backups": "Upload",
  "cleanup-old-backups": "Removing old backups",
};

function BackupState({ state }: { state: Backup["state"] }) {
  switch (state) {
    case "complete":
      return <Status value="up" label="Complete" />;
    case "running":
      return <Status value="starting" label="Running" />;
    case "failed":
      return <Status value="down" label="Failed" />;
    default:
      return <Status value="degraded" label="Incomplete" />;
  }
}

const backupColumns: Column<Backup>[] = [
  { key: "id", title: "Backup id", hint: "The number that a restore needs", sort: (b) => b.id, cell: (b) => <b className="mono">{b.id}</b> },
  { key: "state", title: "State", sort: (b) => b.state, cell: (b) => <BackupState state={b.state} /> },
  { key: "time", title: "Started", number: true, sort: (b) => b.time, cell: (b) => dateTime(b.time) },
  { key: "bytes", title: "Size", number: true, sort: (b) => b.bytes, cell: (b) => bytes(b.bytes) },
  {
    key: "content",
    title: "Content",
    cell: (b) => (
      <>
        {b.schema ? "Users and schema" : "No users and schema"}, data of node{b.nodes.length === 1 ? "" : "s"} {b.nodes.join(", ") || "none"}
        {b.missing.length > 0 && `, not of ${b.missing.join(", ")}`}
      </>
    ),
  },
];

const jobColumns: Column<BackupJob>[] = [
  { key: "started", title: "Started", sort: (j) => j.started, cell: (j) => dateTime(j.started) },
  { key: "state", title: "State", cell: (j) => <BackupState state={j.state} /> },
  { key: "by", title: "By", cell: (j) => (j.manual ? "Hand" : "Schedule") },
  {
    key: "took",
    title: "Time taken",
    number: true,
    cell: (j) => (j.finished ? duration((Date.parse(j.finished) - Date.parse(j.started)) / 1000) : NONE),
  },
  {
    key: "step",
    title: "Step",
    cell: (j) => (
      <>
        {steps[j.step] ?? j.step}
        {j.message && <small className="note"> {j.message}</small>}
      </>
    ),
  },
  { key: "name", title: "Job", cell: (j) => <code>{j.name}</code> },
];

function Start({ location, retention, onDone, onClose }: { location: string; retention: string; onDone: () => void; onClose: () => void }) {
  const [busy, setBusy] = useState(false);
  const [problem, setProblem] = useState("");
  const start = async () => {
    setBusy(true);
    setProblem("");
    try {
      await post("backups");
      onDone();
    } catch (e) {
      setProblem((e as Error).message);
      setBusy(false);
    }
  };
  return (
    <Dialog title="Back up now" onClose={onClose}>
      <p>
        This makes a backup of all RonDB tables, the MySQL users and the schema, and writes it to <code>{location}</code>. Tables of other engines, such as InnoDB, are not in it. The cluster goes on working. The data nodes need free disk space for the backup until it is uploaded.
      </p>
      {retention && <p>Like a scheduled backup, it ends by deleting the backups that are older than {retention}.</p>}
      {problem && <p className="problem" role="alert">{problem}</p>}
      <footer>
        <button type="button" className="quiet" onClick={onClose} disabled={busy}>
          Cancel
        </button>
        <button type="button" className="primary" onClick={start} disabled={busy}>
          {busy ? "Starting" : "Start the backup"}
        </button>
      </footer>
    </Dialog>
  );
}

const Fact = ({ name, children }: { name: string; children: ReactNode }) => (
  <div>
    <dt>{name}</dt>
    <dd>{children}</dd>
  </div>
);

export function BackupsPage({ me }: { me: Me }) {
  const { data, error, reload } = useApi<Backups>("backups");
  const [asking, setAsking] = useState(false);
  const running = data?.jobs?.some((j) => j.state === "running") ?? false;
  return (
    <>
      <Header title="Backups" text="Backups of the cluster in object storage." at={data?.at}>
        {me.admin && data?.configured && (
          <button type="button" className="primary" onClick={() => setAsking(true)} disabled={running}>
            {running ? "A backup is running" : "Back up now"}
          </button>
        )}
      </Header>
      <main tabIndex={-1} id="content">
        {error && (
          <aside className="notes" role="status">
            <strong>This page is not up to date.</strong>
            <p>{error}</p>
          </aside>
        )}
        {data && !data.configured && (
          <Card title="Backups are not set up">
            <p>
              With the Helm chart, set <code>backups.enabled: true</code> and the bucket in <code>backups.s3</code>. See <code>docs/backups.md</code> of the chart.
            </p>
          </Card>
        )}
        {data?.configured && (
          <>
            {(data.storageError || data.jobsError) && (
              <aside className="notes" role="status">
                <strong>Some data is missing.</strong>
                <ul>
                  {data.storageError && <li>The object storage cannot be read, the list may be old. {data.storageError}</li>}
                  {data.jobsError && <li>The backup jobs cannot be read: {data.jobsError}</li>}
                </ul>
              </aside>
            )}
            <Card>
              <dl className="facts">
                <Fact name="Location">
                  <code>{data.location}</code>
                </Fact>
                <Fact name="Schedule (cron)">
                  <code>{data.schedule || NONE}</code>
                  {data.suspended && " suspended"}
                </Fact>
                <Fact name="Last scheduled run">{data.last ? dateTime(data.last) : "never"}</Fact>
                <Fact name="Kept for">{data.retention || "ever"}</Fact>
              </dl>
            </Card>
            <Card
              title="In object storage"
              note="Complete means that the files of the schema and of every data node are there. It does not say that a restore was tried. A backup from before a data node was added counts as incomplete. Quotas and limits are not part of a backup."
            >
              <Table
                rows={data.backups ?? []}
                columns={backupColumns}
                id={(b) => b.id}
                initial="time"
                limit={50}
                empty={data.storageError ? "The backups cannot be read." : "There is no backup yet."}
              />
            </Card>
            <Card title="Latest runs" note="Kubernetes keeps only the last few.">
              <Table rows={data.jobs ?? []} columns={jobColumns} id={(j) => j.name} empty={data.jobsError ? "The runs cannot be read." : "There was no run yet."} />
            </Card>
          </>
        )}
        {asking && data?.configured && (
          <Start
            location={data.location}
            retention={data.retention}
            onClose={() => setAsking(false)}
            onDone={() => {
              setAsking(false);
              reload();
            }}
          />
        )}
      </main>
    </>
  );
}
