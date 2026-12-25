import { useEffect, useMemo, useState } from "react";
import { api } from "./api";
import { duration } from "./lang";
import { Fields, isNumber, Outcomes, Select, Why } from "./parts";
import type { Backtest, EventDef, File, RuleEvent, Scalar, Step, Tally, Version } from "./types";

const first = (e: EventDef): Record<string, Scalar> => Object.fromEntries(e.fields.map((f) => [f.name, f.type === "bool" ? false : f.type === "number" ? Math.max(0, f.min ?? 0) : `${f.name}-1`]));

export function EventForm({ file, start, button, onSend }: { file: File; start?: RuleEvent; button: string; onSend: (type: string, fields: Record<string, Scalar>) => void }) {
  const [type, setType] = useState(start?.type ?? file.events[0]?.name ?? "");
  const def = file.events.find((e) => e.name === type) ?? file.events[0];
  const [values, setValues] = useState<Record<string, Scalar>>(start?.fields ?? (def ? first(def) : {}));
  if (!def) return <p className="hint">Describe an event first.</p>;
  const bad = def.fields.filter((f) => f.type === "number" && values[f.name] !== null && !isNumber(String(values[f.name] ?? "")));
  return (
    <form className="event-form" onSubmit={(e) => {
      e.preventDefault();
      if (!bad.length) onSend(def.name, Object.fromEntries(def.fields.filter((f) => values[f.name] !== null && values[f.name] !== undefined).map((f) => [f.name, f.type === "number" ? Number(values[f.name]) : values[f.name]!])));
    }}>
      {file.events.length > 1 && <label>event <Select label="Event" value={def.name} options={file.events.map((e) => [e.name, e.name] as const)} onChange={(t) => { setType(t); setValues(first(file.events.find((e) => e.name === t)!)); }} /></label>}
      {def.fields.map((f) => {
        const v = values[f.name];
        const set = (x: Scalar) => setValues({ ...values, [f.name]: x });
        return <label key={f.name}>{f.name}{" "}
          {f.type === "bool" ? <Select label={f.name} value={String(v ?? null)} options={[["true", "yes"], ["false", "no"], ...(f.optional ? [["null", "missing"] as const] : [])]} onChange={(x) => set(x === "null" ? null : x === "true")} />
            : <input aria-label={f.name} className={bad.includes(f) ? "bad" : ""} value={v === null || v === undefined ? "" : String(v)} placeholder={f.optional ? "missing" : ""} onChange={(e) => set(e.target.value === "" && f.optional ? null : e.target.value)} />}
        </label>;
      })}
      <button className="primary">{button}</button>
    </form>
  );
}

/** Tries a hand-made sequence of events. Nothing is stored. */
function Sequence({ source, file, start }: { source: string; file: File; start: RuleEvent[] }) {
  const [events, setEvents] = useState<RuleEvent[]>(start);
  const [steps, setSteps] = useState<Step[]>([]);
  const [gap, setGap] = useState(60);
  const [error, setError] = useState("");
  useEffect(() => {
    let current = true;
    api<Step[]>("POST", "try", { source, events }).then((s) => { if (current) { setSteps(s); setError(""); } }, (e: Error) => { if (current) setError(e.message); });
    return () => { current = false; };
  }, [source, events]);
  const order = file.outcomes.map((o) => o.name);
  const last = events.at(-1);
  const shift = (i: number, ms: number) => setEvents(events.map((e, k) => (k < i ? e : { ...e, at: new Date(Date.parse(e.at) + ms).toISOString() })));
  return (
    <section className="card">
      <h2>Try events by hand</h2>
      <p className="hint">Add events and see what your draft decides. Nothing is stored.</p>
      {error && <p className="problem">{error}</p>}
      <ol className="rows">{steps.map((s, i) => {
        const before = i ? Date.parse(s.event.at) - Date.parse(steps[i - 1]!.event.at) : 0;
        return <li key={i}><details><summary>
          <time title={s.event.at}>{i ? `+${duration(before)}` : s.event.at.slice(11, 19)}</time><b>{s.event.type}</b><Fields e={s.event} /><span className="result"><Outcomes d={s.decision} order={order} />{s.decision.broken?.map((b) => <span key={b} className="chip broken">breaks {b}</span>)}</span>
        </summary>
          <Why d={s.decision} />
          <div className="more">{i > 0 && <><button className="link" onClick={() => shift(i, 60_000)}>1 minute later</button><button className="link" onClick={() => shift(i, 3_600_000)}>1 hour later</button></>}
            <button className="link" onClick={() => setEvents([...events, { ...events[i]!, at: new Date(Date.parse(last!.at) + gap * 1000).toISOString() }])}>Send again</button>
            <button className="link" onClick={() => setEvents(events.filter((_, k) => k !== i))}>Remove</button></div></details></li>;
      })}</ol>
      <div className="more"><label>The next event comes after <Select label="Time to the next event" value={String(gap)} options={[["1", "1 second"], ["60", "1 minute"], ["600", "10 minutes"], ["3600", "1 hour"], ["86400", "1 day"]]} onChange={(g) => setGap(Number(g))} /></label>
        {events.length > 0 && <button className="link" onClick={() => setEvents([])}>Start again</button>}</div>
      <EventForm key={start.length} file={file} start={start[0]} button="Add event" onSend={(type, fields) => setEvents([...events, { type, fields, at: last ? new Date(Date.parse(last.at) + gap * 1000).toISOString() : "2026-01-05T09:00:00.000Z" }])} />
    </section>
  );
}

/** Reads lines of JSON, or one array. */
export function readEvents(s: string): unknown[] {
  const t = s.trim();
  if (t.startsWith("[")) return JSON.parse(t) as unknown[];
  return t.split("\n").filter((l) => l.trim()).map((l, i) => { try { return JSON.parse(l) as unknown; } catch { throw new Error(`Line ${i + 1} is not JSON.`); } });
}

function Bars({ b, order, label }: { b: Backtest; order: string[]; label: boolean }) {
  const names = [...new Set([...order, ...Object.keys(b.before?.given ?? {})])].filter((n) => b.after.given[n] || b.before?.given[n]);
  const most = Math.max(1, ...names.flatMap((n) => [b.after.given[n] ?? 0, b.before?.given[n] ?? 0]));
  const share = (t: Tally, n: string) => {
    const hit = t.right?.[n] ?? 0, all = t.given[n] ?? 0;
    return label && all ? ` · ${Math.round((100 * hit) / all)}% were really bad, ${b.bad ? Math.round((100 * hit) / b.bad) : 0}% of the bad ones found` : "";
  };
  const row = (what: string, t: Tally, n: string) => <div className={`bar ${what}`}><small>{what}</small><span className="track"><span style={{ width: `${(100 * (t.given[n] ?? 0)) / most}%` }} /></span><span>{(t.given[n] ?? 0).toLocaleString("en-US")}{share(t, n)}</span></div>;
  if (!names.length) return <p className="hint">No event got an outcome.</p>;
  return <div className="bars">{names.map((n) => <div key={n}><b>{n}</b>{b.before && row("live", b.before, n)}{row("draft", b.after, n)}</div>)}</div>;
}

function Past({ project, source, file, live }: { project: string; source: string; file: File; live?: Version }) {
  const [days, setDays] = useState("7");
  const [upload, setUpload] = useState<{ name: string; events: unknown[] } | null>(null);
  const [label, setLabel] = useState("");
  const [result, setResult] = useState<Backtest | null>(null);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const flags = useMemo(() => [...new Set(file.events.flatMap((e) => e.fields.filter((f) => f.type === "bool").map((f) => f.name)))], [file]);
  const order = file.outcomes.map((o) => o.name);
  const run = async () => {
    setBusy(true); setError("");
    try {
      const from = days === "all" ? undefined : new Date(Date.now() - Number(days) * 86_400_000).toISOString();
      setResult(await api<Backtest>("POST", `projects/${project}/backtest`, { source, before: live?.source ?? "", label, ...(upload ? { events: upload.events } : { from }) }));
    } catch (e) { setError((e as Error).message); }
    setBusy(false);
  };
  return (
    <section className="card">
      <h2>Test with past events</h2>
      <p className="hint">Runs your draft{live ? ` and version ${live.number}, which is live,` : ""} over the same events and compares what they decide.</p>
      <div className="more">
        <Select label="Which events" value={upload ? "file" : days} options={[["1", "the last day"], ["7", "the last 7 days"], ["30", "the last 30 days"], ["all", "all stored events"], ...(upload ? [["file", upload.name] as const] : [])]} onChange={(d) => { setUpload(null); setDays(d); }} />
        <label className="button">Use a file<input type="file" accept=".json,.jsonl,.ndjson" onChange={(e) => {
          const f = e.target.files?.[0];
          e.target.value = "";
          if (f) f.text().then((t) => { setUpload({ name: f.name, events: readEvents(t) }); setError(""); }).catch((x: Error) => setError(x.message));
        }} /></label>
        {flags.length > 0 && <label>really bad if <Select label="Field that marks bad events" value={label} options={[["", "not known"], ...flags.map((f) => [f, f] as [string, string])]} onChange={setLabel} /></label>}
        <button className="primary" disabled={busy} onClick={() => void run()}>{busy ? "Running…" : "Run"}</button>
      </div>
      {error && <p className="problem">{error}</p>}
      {result && <>
        <p><b>{result.events.toLocaleString("en-US")}</b> events{result.before && <>, <b>{result.changed.toLocaleString("en-US")}</b> decided differently</>}{result.unfit > 0 && <>, {result.unfit.toLocaleString("en-US")} left out because they do not fit the description</>}.</p>
        {result.events > 0 && <Bars b={result} order={order} label={!!label} />}
        {Object.entries(result.after.broken).map(([k, n]) => <p key={k} className="problem">The promise <b>{k}</b> was broken {n.toLocaleString("en-US")} times.</p>)}
        {result.samples.length > 0 && <details><summary>Events that are decided differently{result.changed > result.samples.length && ` (the first ${result.samples.length})`}</summary><ol className="rows">{result.samples.map((s, i) => (
          <li key={i}><time title={s.event.at}>{s.event.at.slice(0, 19).replace("T", " ")}</time><Fields e={s.event} /><span className="result"><small>live</small><Outcomes d={s.before} order={order} /><small>draft</small><Outcomes d={s.after} order={order} /></span></li>
        ))}</ol></details>}
      </>}
    </section>
  );
}

export function TestPage({ project, source, file, live, start }: { project: string; source: string; file: File; live?: Version; start: RuleEvent[] }) {
  return <div className="page two"><Sequence key={JSON.stringify(start)} source={source} file={file} start={start} /><Past project={project} source={source} file={file} live={live} /></div>;
}

