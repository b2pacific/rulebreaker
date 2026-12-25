import { useRef, useState } from "react";
import { api } from "./api";
import { newLine } from "./Condition";
import type { Doc, Fresh } from "./document";
import { Editor } from "./Editors";
import { Findings, type Check } from "./Findings";
import { all, field, freeName, num, rename, reorder } from "./lang";
import { MapView } from "./MapView";
import { Dialog, isName } from "./parts";
import { readEvents } from "./Test";
import { TextEditor } from "./TextEditor";
import type { File, Info, Kind, Level, Result } from "./types";

const groups: [Kind, string][] = [["event", "Events"], ["outcome", "Outcomes"], ["rule", "Rules"], ["table", "Tables"], ["promise", "Promises"], ["list", "Lists"]];
const severity: Level[] = ["problem", "warning", "info", "skipped", "ok"];

function SampleDialog({ onAdd, onClose }: { onAdd: (text: string) => void; onClose: () => void }) {
  const [name, setName] = useState("event1");
  const [json, setJson] = useState('{"user": "ann", "amount": 12.5, "member": true}');
  const [error, setError] = useState("");
  const add = async () => {
    try {
      const samples = readEvents(json);
      if (!samples.length || samples.some((s) => typeof s !== "object" || !s || Array.isArray(s))) throw new Error("Each sample must be an object such as {\"user\": \"ann\"}.");
      onAdd((await api<{ text: string }>("POST", "suggest", { name, samples })).text);
      onClose();
    } catch (e) { setError((e as Error).message); }
  };
  return (
    <Dialog title="Describe an event by example" onClose={onClose}>
      <p className="hint">Paste one or more samples of your data as JSON. The names, types and ranges of the fields are taken from them, and you can correct them afterwards.</p>
      <label>Name <input value={name} className={isName(name) ? "" : "bad"} onChange={(e) => setName(e.target.value)} /></label>
      <textarea aria-label="Samples" className="mono" rows={9} value={json} onChange={(e) => setJson(e.target.value)} />
      {error && <p className="problem">{error}</p>}
      <footer><button onClick={onClose}>Cancel</button><button className="primary" onClick={() => void add()}>Add the event</button></footer>
    </Dialog>
  );
}

export function DesignPage({ doc, check, info, onTry, onAsk }: { doc: Doc; check: Check; info: Info; onTry: (r: Result) => void; onAsk: (request: string, lock: boolean) => void }) {
  const [view, setView] = useState<"blocks" | "map" | "text">("blocks");
  const [picked, setPicked] = useState<{ kind: Kind; name: string } | null>(null);
  const [open, setOpen] = useState("");
  const [sample, setSample] = useState(false);
  const [wish, setWish] = useState("");
  const dragged = useRef<string | null>(null);
  const file = doc.parsed?.file;
  if (!file) return <p className="working">{doc.error || "Reading the rules…"}</p>;

  const list = all(file);
  const at = list.find((x) => x.kind === picked?.kind && x.d.name === picked.name) ?? list.find((x) => x.kind === "rule") ?? list[0];
  const levels = new Map<string, Level>();
  for (const r of check.results ?? []) {
    const name = r.check === "conflict" ? "" : r.name.split("#")[0]!;
    const old = levels.get(name);
    if (!old || severity.indexOf(r.level) < severity.indexOf(old)) levels.set(name, r.level);
  }
  const pick = (kind: Kind, name: string) => { setPicked({ kind, name }); };
  const add = (kind: Kind) => {
    const event = file.events[0], outcome = file.outcomes[0];
    const name = (base: string) => freeName(file, base);
    const f = event?.fields[0];
    const args = (outcome?.fields ?? []).map((x) => num(Math.max(0, x.min ?? 0)));
    const line = f ? newLine(field(f.name), { file, event: event!.name }) : { op: "bool", bool: true };
    let d: Fresh;
    if (kind === "event") { setSample(true); return; }
    if (kind === "outcome") d = { name: name("outcome1") };
    else if (kind === "list") d = { name: name("list1"), items: [{ op: "text", text: "value" }] };
    else if (!event || (!outcome && kind !== "promise")) return;
    else if (kind === "rule") d = { name: name("rule1"), on: event.name, when: line, then: { outcome: outcome!.name, args } };
    else if (kind === "table") d = { name: name("table1"), on: event.name, inputs: [field(f?.name ?? "")], outcome: outcome!.name, rows: [{ cells: [{ op: "any" }], args }] };
    else d = { kind: "never", name: name("promise1"), on: event.name, expr: line };
    doc.add(kind, d);
    pick(kind, d.name);
  };
  const need = (kind: Kind) => (kind === "rule" || kind === "table" ? !file.events.length || !file.outcomes.length : kind === "promise" && !file.events.length);
  const renameTo = (to: string) => {
    if (!at || list.some((x) => x.d.name === to)) return;
    // The name may stand in many places. If a field has it as well, only the
    // declaration changes, and the mistakes show where it was used.
    const from = at.d.name;
    const shared = file.events.some((e) => e.fields.some((f) => f.name === from));
    if (shared) doc.put(at.kind, { ...at.d, name: to }, from);
    else doc.rewrite((p) => rename(p.source, from, to));
    pick(at.kind, to);
  };
  const drop = (to: string) => {
    const from = dragged.current;
    dragged.current = null;
    if (!from || from === to) return;
    doc.rewrite((p) => {
      const outcomes = p.file.outcomes, order = outcomes.map((_, i) => i);
      const a = outcomes.findIndex((o) => o.name === from), b = outcomes.findIndex((o) => o.name === to);
      if (a < 0 || b < 0) return p.source;
      order.splice(b, 0, order.splice(a, 1)[0]!);
      return reorder(p.source, outcomes.map((o) => o.span), order);
    });
  };
  const nameOfRow = (r: Result) => list.find((x) => x.d.name === r.name.split("#")[0]);

  return (
    <div className="design">
      <nav className="parts" aria-label="Parts of the rules">
        {groups.map(([kind, title]) => (
          <section key={kind}>
            <header><h3>{title}</h3><button className="quiet" aria-label={`Add to ${title}`} disabled={need(kind)} title={need(kind) ? "Add an event and an outcome first" : `Add to ${title}`} onClick={() => add(kind)}>+</button></header>
            {list.filter((x) => x.kind === kind).map(({ d }, i) => {
              const level = levels.get(d.name);
              return (
                <button key={d.name} className={`part ${at?.d === d ? "on" : ""}`} onClick={() => { pick(kind, d.name); if (view === "text") setView("blocks"); }}
                  draggable={kind === "outcome"} onDragStart={() => { dragged.current = d.name; }} onDragOver={(e) => { if (kind === "outcome" && dragged.current) e.preventDefault(); }} onDrop={() => drop(d.name)}>
                  {kind === "outcome" && <span className={`dot tone${Math.min(i, 5)}`} title={i === 0 ? "the strongest" : "drag to change the order"} />}
                  <span className="grow">{d.name}</span>{level && level !== "ok" && level !== "info" && <span className={`dot ${level}`} title={level} />}
                </button>
              );
            })}
            {kind === "outcome" && file.outcomes.length > 1 && <small className="hint">strongest first, drag to change</small>}
          </section>
        ))}
      </nav>
      <main>
        <div className="toolbar">
          <div className="tabs small" role="tablist">{([["blocks", "Blocks"], ["map", "Map"], ["text", "Text"]] as const).map(([v, name]) => <button key={v} role="tab" aria-selected={view === v} onClick={() => setView(v)}>{name}</button>)}</div>
          <button className="quiet" disabled={!doc.undo} onClick={doc.undo}>↶ Undo</button>
          {info.model && <form onSubmit={(e) => { e.preventDefault(); if (wish.trim()) onAsk(wish, false); }}><input aria-label="Describe a change" placeholder="Describe a change in plain words…" value={wish} onChange={(e) => setWish(e.target.value)} /><button disabled={!wish.trim() || !doc.fresh}>Suggest</button></form>}
        </div>
        {doc.error && <p className="problem notice">{doc.error}</p>}
        {view === "text" && <TextEditor value={doc.source} onChange={doc.setSource} problems={doc.fresh ? doc.parsed!.problems : []} />}
        {view === "map" && <><MapView file={file as File} doc={doc} levels={levels} selected={at?.d.name} onSelect={pick} />{at && picked && <Editor key={at.d.name} kind={at.kind} d={at.d} file={file} doc={doc} onRename={renameTo} onGone={() => setPicked(null)} />}</>}
        {view === "blocks" && (at ? <Editor key={at.d.name} kind={at.kind} d={at.d} file={file} doc={doc} onRename={renameTo} onGone={() => setPicked(null)} />
          : <section className="card empty"><h2>Begin with your data</h2><p>Describe the events that arrive. You can paste a sample.</p><button className="primary" onClick={() => setSample(true)}>Describe an event</button></section>)}
      </main>
      <Findings doc={doc} check={check} info={info} open={open} setOpen={(k) => { setOpen(k); const r = check.results?.find((x, i) => `${x.check} ${x.name} ${i}` === k); const x = r && nameOfRow(r); if (x) pick(x.kind, x.d.name); }} onTry={onTry}
        onFix={(r) => onAsk(`The check found a way to break the promise ${r.name}. Change the rules, not the promise, so that this can no longer happen, and disturb normal events as little as possible.\n\n${(r.trace ?? []).map((s) => `${s.event.at} ${s.event.type} ${JSON.stringify(s.event.fields)} -> ${s.decision.given.map((g) => g.outcome).join(", ") || "nothing"}`).join("\n")}`, true)} />
      {sample && <SampleDialog onClose={() => setSample(false)} onAdd={(t) => doc.rewrite((p) => `${p.source.trimEnd()}\n\n${t}\n`.trimStart())} />}
    </div>
  );
}
