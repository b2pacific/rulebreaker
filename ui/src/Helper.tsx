import { useEffect, useState } from "react";
import { api } from "./api";
import { diff } from "./lang";
import { Dialog, Timeline } from "./parts";
import type { Proposal } from "./types";

export function Diff({ a, b }: { a: string; b: string }) {
  const lines = diff(a, b);
  const near = lines.map((_, i) => lines.slice(Math.max(0, i - 2), i + 3).some((l) => l.sign !== " "));
  return <pre className="diff">{lines.map((l, i) => (near[i] ? <div key={i} className={l.sign === "+" ? "plus" : l.sign === "-" ? "minus" : ""}>{l.sign} {l.text}</div> : near[i - 1] ? <div key={i} className="hint">  …</div> : null))}</pre>;
}

/** Shows what a model suggests. Nothing changes before the person accepts. */
export function HelperDialog({ source, request, lock, model, order, onAccept, onClose }: { source: string; request: string; lock: boolean; model: string; order: string[]; onAccept: (s: string) => void; onClose: () => void }) {
  const [p, setP] = useState<Proposal | null>(null);
  const [error, setError] = useState("");
  useEffect(() => {
    const abort = new AbortController();
    api<Proposal>("POST", "assist", { source, request, lock }, abort.signal).then(setP, (e: Error) => { if (!abort.signal.aborted) setError(e.message); });
    return () => abort.abort();
  }, [source, request, lock]);
  return (
    <Dialog title="A suggestion" onClose={onClose}>
      {!p && !error && <p className="working">Asking {model}. The answer is checked before you see it…</p>}
      {error && <p className="problem">{error}</p>}
      {p && <>
        <p>{p.says}</p>
        <Diff a={source} b={p.source} />
        {p.promises.length > 0 && <div className="notice"><b>This changes what you promised: {p.promises.join(", ")}.</b> Accept it only if you wanted that.</div>}
        {!p.checked ? <p className="hint">It can be read, but was not checked, as there is no solver.</p> : p.broken.length + p.unchecked.length === 0 ? <p className="ok">✓ The check found no way to break a promise with these rules.</p>
          : p.broken.map((r) => <div key={r.name} className="notice"><b>It still breaks {r.name}.</b> {r.message}<Timeline steps={r.trace ?? []} order={order} /></div>)}
        {p.unchecked.map((r) => <p key={r.name} className="warning"><b>{r.name}</b> {r.message}</p>)}
        <footer><button onClick={onClose}>No, thanks</button><button className="primary" disabled={!p.changed.length} onClick={() => { onAccept(p.source); onClose(); }}>{p.changed.length ? "Use it in my draft" : "Nothing to change"}</button></footer>
      </>}
    </Dialog>
  );
}
