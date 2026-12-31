import { useEffect, useRef, useState } from "react";
import { solve } from "./api";
import type { Doc } from "./document";
import { levelName, Timeline } from "./parts";
import type { Info, Result } from "./types";

export interface Check { results: Result[] | null; source: string; progress: [number, number] | null; error: string }

/** Checks the rules again after each change, once they can be read. */
export function useCheck(doc: Doc, on: boolean): Check {
  const [state, set] = useState<Check>({ results: null, source: "", progress: null, error: "" });
  const ready = on && doc.fresh && doc.parsed!.problems.length === 0 && doc.parsed!.file.rules.length + doc.parsed!.file.tables.length + doc.parsed!.file.promises.length > 0;
  useEffect(() => {
    if (!ready) return;
    const abort = new AbortController(), source = doc.source;
    const t = setTimeout(() => {
      set((s) => ({ ...s, progress: [0, 1], error: "" }));
      solve("check", { source }, (done, all) => set((s) => ({ ...s, progress: [done, all] })), abort.signal).then(
        (results) => set({ results, source, progress: null, error: "" }),
        (e: Error) => { if (!abort.signal.aborted) set((s) => ({ ...s, progress: null, error: e.message })); });
    }, 500);
    return () => { clearTimeout(t); abort.abort(); };
  }, [ready, doc.source]);
  return state;
}

export function Findings({ doc, check, info, open, setOpen, onFix, onTry }: {
  doc: Doc; check: Check; info: Info; open: string; setOpen: (key: string) => void; onFix: (r: Result) => void; onTry: (r: Result) => void;
}) {
  const results = check.results ?? [];
  const old = check.source !== doc.source;
  const order = doc.parsed?.file.outcomes.map((o) => o.name) ?? [];
  const bad = results.filter((r) => r.level === "problem").length;
  const unchecked = results.filter((r) => r.check === "promise" && r.level === "skipped").length;
  const list = useRef<HTMLDivElement>(null);
  const problems = doc.parsed?.problems ?? [];
  return (
    <aside className="findings" aria-label="Findings" ref={list}>
      <header>
        <h2>Can it be broken?</h2>
        {check.progress ? <progress max={check.progress[1]} value={check.progress[0]} aria-label="Checking" /> : problems.length || !check.results ? null
          : <b className={bad ? "problem" : unchecked ? "warning" : "ok"}>{bad ? `${bad} ${bad === 1 ? "way" : "ways"} found` : unchecked ? `${unchecked} not checked` : "No way found"}</b>}
      </header>
      {!info.solver && <p className="hint">The solver Z3 is not installed on the server, so nothing is checked. Install it with <code>brew install z3</code> or <code>apt install z3</code> and start again.</p>}
      {check.error && <p className="problem">{check.error}</p>}
      {problems.length > 0 && <div className="notice"><b>The rules have mistakes</b><ul>{problems.map((p, i) => <li key={i}>Line {p.line}: {p.message}</li>)}</ul></div>}
      <div className={old ? "stale" : ""}>
        {results.map((r, i) => {
          const key = `${r.check} ${r.name} ${i}`;
          const isOpen = open === key || (open === "" && i === 0 && r.level === "problem");
          return (
            <section key={key} className={`finding ${r.level}`}>
              <button className="head" aria-expanded={isOpen} onClick={() => setOpen(isOpen ? "none" : key)}>
                <span className={`mark ${r.level}`}>{levelName[r.level]}</span><b>{r.name}</b>{r.proven && <span className="proven" title="This holds for sequences of any length.">proved</span>}
                <p>{r.message}</p>
              </button>
              {isOpen && r.trace && <Timeline steps={r.trace} order={order} end={r.level === "problem" ? <p className="punch">↳ The promise <b>{r.name}</b> is broken here.</p> : undefined} />}
              {isOpen && r.trace && <div className="more"><button className="small" onClick={() => onTry(r)}>Change these events</button>
                {r.level === "problem" && info.model && <button className="small primary" onClick={() => onFix(r)}>Suggest a fix</button>}</div>}
            </section>
          );
        })}
        {check.results && !doc.parsed?.file.promises.length && <p className="hint">Add a promise to say what must never happen. Then the check looks for ways to break it.</p>}
      </div>
    </aside>
  );
}
