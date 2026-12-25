import { useEffect, useRef, useState, type ReactNode } from "react";
import { duration, showValue } from "./lang";
import type { Decision, Given, Level, RuleEvent, Step } from "./types";

/** A text field that reports its value when the person is done. */
export function Input({ value, onDone, valid, label, className, type = "text", placeholder }: {
  value: string; onDone: (v: string) => void; valid?: (v: string) => boolean; label: string; className?: string; type?: string; placeholder?: string;
}) {
  const [v, setV] = useState(value);
  useEffect(() => setV(value), [value]);
  const ok = !valid || valid(v);
  const done = () => { if (v !== value) { if (ok) onDone(v); else setV(value); } };
  return (
    <input aria-label={label} title={label} className={`${className ?? ""} ${ok ? "" : "bad"}`} type={type} value={v} placeholder={placeholder} spellCheck={false}
      style={type === "text" && className?.includes("fit") ? { width: `${Math.max(3, v.length + 2)}ch` } : undefined}
      onChange={(e) => setV(e.target.value)} onBlur={done}
      onKeyDown={(e) => { if (e.key === "Enter") e.currentTarget.blur(); if (e.key === "Escape") setV(value); }} />
  );
}

export const isName = (s: string) => /^[A-Za-z_][A-Za-z0-9_]*$/.test(s);
export const isNumber = (s: string) => /^-?\d{1,12}(\.\d{1,4})?$/.test(s.trim());

export function Select<T extends string>({ value, options, onChange, label, className }: {
  value: T; options: (readonly [T, string])[]; onChange: (v: T) => void; label: string; className?: string;
}) {
  const known = options.some(([v]) => v === value);
  return (
    <select aria-label={label} title={label} className={className} value={value} onChange={(e) => onChange(e.target.value as T)}>
      {!known && <option value={value}>{value || "choose…"}</option>}
      {options.map(([v, name]) => <option key={v} value={v}>{name}</option>)}
    </select>
  );
}

export function Dialog({ title, onClose, children }: { title: string; onClose: () => void; children: ReactNode }) {
  const ref = useRef<HTMLDialogElement>(null);
  useEffect(() => { ref.current?.showModal(); }, []);
  return (
    <dialog ref={ref} onClose={onClose} aria-label={title}>
      <header><h2>{title}</h2><button className="quiet" onClick={() => ref.current?.close()} aria-label="Close">✕</button></header>
      {children}
    </dialog>
  );
}

export const levelName: Record<Level, string> = { problem: "Can be broken", warning: "Look at this", info: "Good to know", ok: "Fine", skipped: "Not checked" };

export function Chip({ g, order }: { g: Given; order: string[] }) {
  const i = order.indexOf(g.outcome);
  return <span className={`chip tone${Math.min(i < 0 ? 5 : i, 5)}`}>{g.outcome}{g.values?.length ? ` ${g.values.map(showValue).join(", ")}` : ""}</span>;
}

export function Outcomes({ d, order }: { d: Decision; order: string[] }) {
  if (!d.given.length) return <span className="chip none">nothing</span>;
  return <>{d.given.map((g) => <Chip key={g.outcome} g={g} order={order} />)}</>;
}

export function Why({ d }: { d: Decision }) {
  return (
    <ul className="why">
      {d.given.map((g) => (
        <li key={g.outcome}>
          <b>{g.outcome}</b> because of <b>{g.rule}</b>{g.also?.length ? ` (also ${g.also.join(", ")})` : ""}{g.note && `: ${g.note}`}
          {g.why?.map((w) => <div key={w.condition}><code>{w.condition}</code>{w.value !== undefined && <> — was <b>{showValue(w.value)}</b></>}</div>)}
        </li>
      ))}
      {d.dropped?.map((x) => <li key={x}>{x} was dropped, because a stronger outcome excludes it.</li>)}
      {d.problems?.map((x) => <li key={x} className="problem">{x}</li>)}
      {d.broken?.map((x) => <li key={x} className="problem">This breaks the promise <b>{x}</b>.</li>)}
      {d.late && <li>The event came late and counted from {new Date(d.at).toISOString().slice(11, 19)}.</li>}
    </ul>
  );
}

/** Shows only the fields that say something: those that no rule reads are "any". */
export function Fields({ e }: { e: RuleEvent }) {
  return <span className="fields">{Object.entries(e.fields).filter(([, v]) => v !== "any").map(([k, v]) => <span key={k}><i>{k}</i> {showValue(v)}</span>)}</span>;
}

interface Run { steps: Step[]; from: number }

/** Puts equal events that follow each other quickly into one. */
export function runs(steps: Step[]): Run[] {
  const out: Run[] = [];
  const look = (s: Step) => JSON.stringify([s.event.type, s.event.fields, s.decision.given.map((g) => [g.outcome, g.values]), s.before?.given.map((g) => [g.outcome, g.values])]);
  steps.forEach((s, i) => {
    const run = out.at(-1), old = steps[i - 1];
    if (run && old && i < steps.length - 1 && look(s) === look(old) && Date.parse(s.event.at) - Date.parse(old.event.at) < 60_000) run.steps.push(s);
    else out.push({ steps: [s], from: i });
  });
  return out;
}

/** Plays a sequence of events as a story. */
export function Timeline({ steps, order, end }: { steps: Step[]; order: string[]; end?: ReactNode }) {
  const [shown, setShown] = useState(steps.length);
  const [playing, setPlaying] = useState(false);
  useEffect(() => { setShown(steps.length); setPlaying(false); }, [steps]);
  useEffect(() => {
    if (!playing) return;
    if (shown >= steps.length) { setPlaying(false); return; }
    const t = setTimeout(() => setShown(shown + 1), steps.length > 12 ? 250 : 500);
    return () => clearTimeout(t);
  }, [playing, shown, steps.length]);
  const compared = steps.some((s) => s.before);
  return (
    <div className="timeline">
      <button className="small" onClick={() => { setShown(0); setPlaying(true); }} disabled={playing}>▶ Play {steps.length === 1 ? "the event" : `the ${steps.length} events`}</button>
      <ol>
        {runs(steps).map(({ steps: run, from }) => {
          const s = run[0]!;
          const gap = from ? Date.parse(s.event.at) - Date.parse(steps[from - 1]!.event.at) : 0;
          const long = Date.parse(run.at(-1)!.event.at) - Date.parse(s.event.at);
          return (
            <li key={from} className={`${from < shown ? "" : "hidden"} ${from === steps.length - 1 ? "last" : ""}`}>
              {from > 0 && <span className={`gap ${gap >= 60000 ? "long" : ""}`}>{gap ? `${duration(gap)} later` : "at the same time"}</span>}
              <div className="step">
                <time>{s.event.at.slice(11, 19)}</time>
                <div><b>{s.event.type}</b> <Fields e={s.event} /></div>
                <div className="result">
                  {compared && s.before && <><small>before</small> <Outcomes d={s.before} order={order} /> <small>now</small></>}
                  <Outcomes d={s.decision} order={order} />
                  {run.length > 1 && <b className="times">{Math.min(run.length, Math.max(1, shown - from))} times{long > 0 && ` in ${duration(long)}`}</b>}
                </div>
              </div>
            </li>
          );
        })}
      </ol>
      {shown >= steps.length && end}
    </div>
  );
}
