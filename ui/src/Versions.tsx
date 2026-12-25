import { useEffect, useState } from "react";
import { api, solve } from "./api";
import { Diff } from "./Helper";
import { Timeline } from "./parts";
import type { Info, LogEntry, Project, Result, Version } from "./types";

/** Shows what a version changes: the text, and events that end differently. */
function Changes({ before, after, solver }: { before: Version; after: Version; solver: boolean }) {
  const [results, setResults] = useState<Result[] | null>(null);
  const [error, setError] = useState("");
  const [open, setOpen] = useState(0);
  const [order, setOrder] = useState<string[]>([]);
  useEffect(() => {
    if (!solver) return;
    const abort = new AbortController();
    solve("compare", { before: before.source, after: after.source }, () => {}, abort.signal).then(setResults, (e: Error) => { if (!abort.signal.aborted) setError(e.message); });
    api<{ file: { outcomes: { name: string }[] } }>("POST", "parse", { source: after.source }, abort.signal).then((r) => setOrder(r.file.outcomes.map((o) => o.name)), () => {});
    return () => abort.abort();
  }, [before.source, after.source, solver]);
  return (
    <div className="changes">
      <h3>Compared with version {before.number}, which is live</h3>
      {before.source === after.source ? <p className="hint">The text is the same.</p> : <Diff a={before.source} b={after.source} />}
      {error && <p className="problem">{error}</p>}
      {solver && !results && !error && <p className="working">Looking for events that end differently…</p>}
      {results?.map((r, i) => <div key={i} className={`finding ${r.level}`}><button className="head" aria-expanded={open === i} onClick={() => setOpen(open === i ? -1 : i)}><b>{r.name}</b>{r.proven && <span className="proven">proved</span>}<p>{r.message}</p></button>{open === i && r.trace && <Timeline steps={r.trace} order={order} />}</div>)}
    </div>
  );
}

export function VersionsPage({ project, versions, info, reload, onOpen }: { project: Project; versions: Version[]; info: Info; reload: () => Promise<void>; onOpen: (v: Version) => void }) {
  const [log, setLog] = useState<LogEntry[]>([]);
  const [error, setError] = useState("");
  const [open, setOpen] = useState<number | null>(versions[0]?.number ?? null);
  const base = `projects/${project.id}`;
  useEffect(() => { api<LogEntry[]>("GET", `${base}/log`).then(setLog, (e: Error) => setError(e.message)); }, [base, project, versions]);
  const act = (method: string, path: string, body?: unknown) => api(method, `${base}/${path}`, body).then(() => { setError(""); return reload(); }).catch((e: Error) => setError(e.message));
  const live = versions.find((v) => v.number === project.live);
  return (
    <div className="page two">
      <section className="card">
        <h2>Versions</h2>
        {error && <p className="problem">{error}</p>}
        {versions.length === 0 && <p className="hint">Save your draft to get the first version.</p>}
        {versions.map((v) => {
          const mine = info.twoPeople && v.author === info.who;
          return (
            <article key={v.number} className="version">
              <header>
                <button className="link" aria-expanded={open === v.number} onClick={() => setOpen(open === v.number ? null : v.number)}><b>Version {v.number}</b></button>
                {v.number === project.live && <span className="chip live">live</span>}{v.number === project.silent && <span className="chip">silent</span>}
                <span className="grow">{v.note}</span><small>{v.author}, {new Date(v.created).toLocaleString()}</small>
              </header>
              <div className="more">
                {v.approved ? <small className="ok">✓ approved by {v.approver}</small> : <button className="small" disabled={mine} title={mine ? "Someone else must approve what you wrote" : ""} onClick={() => void act("POST", `versions/${v.number}/approve`)}>Approve</button>}
                {v.number !== project.live && <button className="small primary" disabled={!v.approved} title={v.approved ? "" : "Approve it first"} onClick={() => void act("PUT", "live", { version: v.number })}>{live && v.number < live.number ? "Go back to this" : "Make live"}</button>}
                {v.number === project.live && <button className="small" onClick={() => void act("PUT", "live", { version: 0 })}>Stop</button>}
                {live && v.number !== project.live && (v.number === project.silent ? <button className="small" onClick={() => void act("PUT", "silent", { version: 0 })}>Stop the silent run</button>
                  : <button className="small" title="It decides next to the live version, but nothing acts on it" onClick={() => void act("PUT", "silent", { version: v.number })}>Run silently</button>)}
                <button className="small" onClick={() => onOpen(v)}>Edit as draft</button>
              </div>
              {open === v.number && (live && live.number !== v.number ? <Changes before={live} after={v} solver={info.solver} /> : <pre className="mono source">{v.source}</pre>)}
            </article>
          );
        })}
      </section>
      <section className="card"><h2>Who did what</h2><ol className="log">{log.map((e, i) => <li key={i}><small>{new Date(e.at).toLocaleString()}</small> <b>{e.who}</b> {e.what}</li>)}</ol></section>
    </div>
  );
}
