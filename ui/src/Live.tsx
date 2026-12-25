import { useCallback, useEffect, useState } from "react";
import { api, token } from "./api";
import { Fields, Outcomes, Select, Why } from "./parts";
import { EventForm } from "./Test";
import type { File, Project, StoredEvent, Version } from "./types";

export function LivePage({ project, live, reload }: { project: Project; live?: Version; reload: () => void }) {
  const [events, setEvents] = useState<StoredEvent[]>([]);
  const [outcome, setOutcome] = useState("");
  const [file, setFile] = useState<File | null>(null);
  const [error, setError] = useState("");
  const [more, setMore] = useState(false);
  const [url, setUrl] = useState(project.webhook);
  const [secret, setSecret] = useState("");
  const base = `projects/${project.id}`;

  const load = useCallback(async () => {
    try {
      const page = await api<StoredEvent[]>("GET", `${base}/events?limit=50&outcome=${encodeURIComponent(outcome)}`);
      setEvents((old) => { const oldest = page.at(-1)?.seq ?? 0; return [...page, ...(page.length === 50 ? old.filter((e) => e.seq < oldest) : [])]; });
      if (page.length < 50) setMore(false); else setMore((m) => m || page.length === 50);
      setError("");
    } catch (e) { setError((e as Error).message); }
  }, [base, outcome]);
  useEffect(() => { setEvents([]); void load(); const t = setInterval(() => { if (!document.hidden) void load(); }, 2000); return () => clearInterval(t); }, [load]);
  useEffect(() => { if (live) api<{ file: File }>("POST", "parse", { source: live.source }).then((r) => setFile(r.file), (e: Error) => setError(e.message)); else setFile(null); }, [live]);

  if (!live || !file) return <div className="page"><section className="card empty"><h2>Nothing is live yet</h2><p>Save your draft as a version, approve it, and make it live under “Versions”. Then events that arrive here are decided.</p></section></div>;
  const order = file.outcomes.map((o) => o.name);
  const act = (f: () => Promise<unknown>) => f().then(() => { setError(""); void load(); }, (e: Error) => setError(e.message));
  const older = async () => {
    const page = await api<StoredEvent[]>("GET", `${base}/events?limit=50&outcome=${encodeURIComponent(outcome)}&before=${events.at(-1)!.seq}`);
    setEvents([...events, ...page]);
    setMore(page.length === 50);
  };
  const sample = Object.fromEntries((file.events[0]?.fields ?? []).map((f) => [f.name, f.type === "bool" ? true : f.type === "number" ? Math.max(1, f.min ?? 0) : "…"]));
  const differ = (e: StoredEvent) => !!e.watched && e.watched.given.map((g) => g.outcome).join() !== e.decision.given.map((g) => g.outcome).join();
  return (
    <div className="page two">
      <section className="card">
        <header><h2>Decisions of version {live.number}</h2><Select label="Show" value={outcome} options={[["", "all events"], ...order.map((o) => [o, `only ${o}`] as [string, string])]} onChange={setOutcome} /></header>
        {error && <p className="problem">{error}</p>}
        {project.silent > 0 && <p className="hint">Version {project.silent} runs silently next to it. Where it decides differently, you see both.</p>}
        {events.length === 0 && <p className="hint">No events yet. Send one on the right, or from your system.</p>}
        <ol className="rows">{events.map((e) => (
          <li key={e.seq}><details><summary><time title={e.at}>{new Date(e.at).toLocaleTimeString()}</time><b>{e.event.type}</b><Fields e={e.event} />
            <span className="result"><Outcomes d={e.decision} order={order} />{differ(e) && <><small>silent v{e.silent}</small><Outcomes d={e.watched!} order={order} /></>}{e.decision.broken?.map((b) => <span key={b} className="chip broken">breaks {b}</span>)}</span></summary>
            <Why d={e.decision} /><p className="hint">Version {e.version}, {new Date(e.at).toLocaleString()}{e.id && `, id ${e.id}`}</p></details></li>
        ))}</ol>
        {more && <button onClick={() => void older().catch((e: Error) => setError(e.message))}>Older events</button>}
      </section>
      <div>
        <section className="card"><h2>Send an event</h2><EventForm key={live.number} file={file} button="Send" onSend={(type, fields) => void act(() => api("POST", `${base}/events`, { type, fields }))} />
          <p className="hint">From your system:</p>
          <pre className="mono">{`curl ${location.origin}/api/${base}/events \\\n  -H 'Content-Type: application/json' \\\n${token.get() ? "  -H 'Authorization: Bearer YOUR_TOKEN' \\\n" : ""}  -d '${JSON.stringify({ id: "a-unique-id", type: file.events[0]?.name, fields: sample })}'`}</pre></section>
        <section className="card"><h2>Send decisions on</h2><p className="hint">Each event that gets an outcome is posted to this address, and tried again if that fails.</p>
          <form className="more" onSubmit={(e) => { e.preventDefault(); void act(() => api("PUT", `${base}/webhook`, { url }).then(reload)); }}>
            <input aria-label="Address" className="wide" type="url" placeholder="https://…" value={url} onChange={(e) => setUrl(e.target.value)} /><button disabled={url === project.webhook}>Save</button></form>
          {secret ? <p className="hint">Check the signature with <code>{secret}</code></p> : <button className="link" onClick={() => void act(() => api<{ secret: string }>("GET", `${base}/secret`).then((s) => setSecret(s.secret)))}>Show the key for the signature</button>}</section>
      </div>
    </div>
  );
}
