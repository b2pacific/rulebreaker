import { useState } from "react";
import { Condition, dragType, Items, newHistory, Value, type Place } from "./Condition";
import type { Doc } from "./document";
import { field, freeName, num, show, showCell, text, typeOf } from "./lang";
import { Formula, SetEditor } from "./Condition";
import { Input, isName, isNumber, Select } from "./parts";
import type { Cell, Declaration, EventDef, Expr, Field, FieldType, File, Kind, List, Outcome, PromiseDef, Rule, Table } from "./types";

interface Props<T> { d: T; file: File; put: (d: T) => void }

/** Values to drag into a condition. A click on "+ condition" does the same. */
function Palette({ place }: { place: Place }) {
  const items: [string, Expr][] = [
    ...(place.file.events.find((e) => e.name === place.event)?.fields ?? []).map((f) => [f.name, field(f.name)] as [string, Expr]),
    ["the past", newHistory(place)], ["hour", { op: "call", text: "hour" }], ["weekday", { op: "call", text: "weekday" }],
  ];
  return (
    <div className="palette">
      <small>Drag into a condition:</small>
      {items.map(([name, e]) => <span key={name} className="tag" draggable onDragStart={(ev) => { ev.dataTransfer.setData(dragType, JSON.stringify(e)); ev.dataTransfer.effectAllowed = "copy"; }}>⠿ {name}</span>)}
    </div>
  );
}

const start = (type: FieldType, f?: Field): Expr => (type === "text" ? text("") : type === "bool" ? { op: "bool", bool: true } : num(Math.max(0, f?.min ?? 0)));

function Then({ outcome, args, file, event, onChange }: { outcome: string; args: Expr[]; file: File; event: string; onChange: (outcome: string, args: Expr[]) => void }) {
  const o = file.outcomes.find((x) => x.name === outcome);
  return (
    <div className="sentence">
      <Select label="Outcome" className="strong" value={outcome} options={file.outcomes.map((x) => [x.name, x.note ? `${x.name} — ${x.note}` : x.name] as const)}
        onChange={(name) => onChange(name, (file.outcomes.find((x) => x.name === name)?.fields ?? []).map((f) => start(f.type, f)))} />
      {o?.fields?.map((f, i) => (
        <span key={f.name} className="value"><span>with {f.name}</span>
          <Value e={args[i] ?? start(f.type)} type={f.type} place={{ file, event }} onChange={(e) => onChange(outcome, o.fields!.map((g, k) => (k === i ? e : args[k] ?? start(g.type))))} /></span>
      ))}
    </div>
  );
}

const eventOptions = (file: File) => file.events.map((e) => [e.name, e.name] as const);

function RuleEditor({ d, file, put }: Props<Rule>) {
  const place = { file, event: d.on };
  return (
    <>
      <section><h3>When</h3>
        <div className="sentence"><span>a</span><Select label="Event" className="strong" value={d.on} options={eventOptions(file)} onChange={(on) => put({ ...d, on })} /><span>event arrives, and</span></div>
        <Condition e={d.when} place={place} onChange={(when) => put({ ...d, when })} />
        <Palette place={place} />
      </section>
      <section><h3>Then</h3>
        <Then outcome={d.then.outcome} args={d.then.args ?? []} file={file} event={d.on} onChange={(outcome, args) => put({ ...d, then: { outcome, args } })} />
      </section>
    </>
  );
}

function PromiseEditor({ d, file, put }: Props<PromiseDef>) {
  const place = { file, event: d.on };
  return (
    <section>
      <h3>{d.kind === "never" ? "This must never happen" : "How large can this get?"}</h3>
      <div className="sentence"><span>After any</span><Select label="Event" className="strong" value={d.on} options={eventOptions(file)} onChange={(on) => put({ ...d, on })} /><span>{d.kind === "never" ? "event, it is never true that" : "event, find the most of"}</span></div>
      {d.kind === "never" ? <><Condition e={d.expr} place={place} onChange={(expr) => put({ ...d, expr })} /><Palette place={place} /></>
        : <div className="sentence"><Value e={d.expr} place={place} onChange={(expr) => put({ ...d, expr })} /></div>}
      <p className="hint">Promises decide nothing. The check tries to break them. Leave out what the rules stopped: “the outcome … was not given”.</p>
    </section>
  );
}

function FieldRow({ f, onChange, onRemove, plain }: { f: Field; onChange: (f: Field) => void; onRemove: () => void; plain?: boolean }) {
  const range = (lo: string, hi: string) => {
    if (!lo && !hi) onChange({ ...f, min: undefined, max: undefined });
    else {
      const a = lo ? Number(lo) : Math.min(0, Number(hi)), b = hi ? Number(hi) : Math.max(1e9, Number(lo));
      onChange({ ...f, min: Math.min(a, b), max: Math.max(a, b) });
    }
  };
  const ok = (v: string) => !v || (isNumber(v) && Math.abs(Number(v)) <= 1e12);
  return (
    <tr>
      <td><Input label="Name of the field" value={f.name} valid={isName} onDone={(name) => onChange({ ...f, name })} /></td>
      <td><Select label="Type" value={f.type} options={[["text", "text"], ["number", "number"], ["bool", "yes / no"]]} onChange={(type) => onChange({ name: f.name, type, optional: f.optional })} /></td>
      <td>{f.type === "number" && <span className="value">
        <Input label="Smallest value" className="fit" placeholder="min" value={f.min === undefined ? "" : String(f.min)} valid={ok} onDone={(v) => range(v, f.max === undefined ? "" : String(f.max))} />
        <span>to</span><Input label="Largest value" className="fit" placeholder="max" value={f.max === undefined ? "" : String(f.max)} valid={ok} onDone={(v) => range(f.min === undefined ? "" : String(f.min), v)} />
        <label><input type="checkbox" checked={!!f.whole} onChange={(e) => onChange({ ...f, whole: e.target.checked })} /> whole</label></span>}</td>
      <td>{!plain && <label><input type="checkbox" checked={!!f.optional} onChange={(e) => onChange({ ...f, optional: e.target.checked })} /> can be missing</label>}</td>
      <td><button className="quiet" aria-label={`Remove ${f.name}`} onClick={onRemove}>✕</button></td>
    </tr>
  );
}

function FieldsEditor({ fields, onChange, plain }: { fields: Field[]; onChange: (f: Field[]) => void; plain?: boolean }) {
  const fresh = () => { for (let i = 1; ; i++) if (!fields.some((f) => f.name === `field${i}`)) return `field${i}`; };
  return (
    <>
      {fields.length > 0 && <table className="grid"><tbody>{fields.map((f, i) => (
        <FieldRow key={f.name} f={f} plain={plain} onChange={(x) => onChange(fields.map((y, k) => (k === i ? x : y)))} onRemove={() => onChange(fields.filter((_, k) => k !== i))} />
      ))}</tbody></table>}
      <button className="link" onClick={() => onChange([...fields, { name: fresh(), type: plain ? "number" : "text" }])}>+ field</button>
    </>
  );
}

function EventEditor({ d, put }: Props<EventDef>) {
  return <section><h3>Fields</h3><FieldsEditor fields={d.fields} onChange={(fields) => put({ ...d, fields })} />
    <p className="hint">Give numbers their real range. Other events are refused, and the check tries everything in the range.</p></section>;
}

function OutcomeEditor({ d, file, put }: Props<Outcome>) {
  const others = file.outcomes.filter((o) => o.name !== d.name);
  return (
    <>
      <section><h3>Values</h3><p className="hint">An outcome can carry values, such as the percent of a discount.</p><FieldsEditor plain fields={d.fields ?? []} onChange={(fields) => put({ ...d, fields })} /></section>
      {others.length > 0 && <section><h3>Cannot stand together with</h3>
        <div className="sentence">{others.map((o) => (
          <label key={o.name}><input type="checkbox" checked={!!d.excludes?.includes(o.name)} onChange={(e) => put({ ...d, excludes: e.target.checked ? [...(d.excludes ?? []), o.name] : d.excludes!.filter((x) => x !== o.name) })} /> {o.name}</label>
        ))}</div>
        <p className="hint">If rules want both, the stronger one wins: the one that is higher in the list on the left. Drag outcomes there to change the order.</p></section>}
    </>
  );
}

function ListEditor({ d, put }: Props<List>) {
  const [type, setType] = useState<FieldType>(d.items[0]?.op === "num" ? "number" : "text");
  return <section><h3>Values</h3><div className="sentence">
    <Select label="Type" value={type} options={[["text", "texts"], ["number", "numbers"]]} onChange={setType} />
    <Items items={d.items} type={type} onChange={(items) => put({ ...d, items })} /></div></section>;
}

const cellOps = [["any", "any"], ["=", "="], ["!=", "≠"], ["<", "<"], ["<=", "≤"], [">", ">"], [">=", "≥"], ["between", "from–to"], ["in", "one of"]] as const;

function CellEditor({ c, type, place, onChange }: { c: Cell; type: FieldType; place: Place; onChange: (c: Cell) => void }) {
  const ops = cellOps.filter(([op]) => type === "number" || ["any", "=", "!=", ...(type === "text" ? ["in"] : [])].includes(op));
  const one = c.args?.[0];
  const simple = (e?: Expr) => !e || ["num", "text", "bool"].includes(e.op);
  if (c.args && !c.args.every((a) => simple(a) || c.op === "in")) return <code>{showCell(c)}</code>;
  const setOp = (op: string) => onChange(op === "any" ? { op } : op === "in" ? { op, args: [{ op: "items", args: [simple(one) && one ? one : start(type)] }] }
    : { op, args: op === "between" ? [simple(one) && one ? one : start(type), c.args?.[1] ?? one ?? start(type)] : [one && simple(one) ? one : start(type)] });
  const input = (i: number) => {
    const e = c.args![i]!;
    const set = (x: Expr) => onChange({ ...c, args: c.args!.map((y, k) => (k === i ? x : y)) });
    if (e.op === "bool") return <Select label="Yes or no" value={String(e.bool ?? false)} options={[["true", "yes"], ["false", "no"]]} onChange={(v) => set({ op: "bool", bool: v === "true" })} />;
    return e.op === "num" ? <Input label="Number" className="fit" value={String(e.num ?? 0)} valid={isNumber} onDone={(v) => set(num(Number(v)))} />
      : <Input label="Text" className="fit" value={e.text ?? ""} onDone={(v) => set(text(v))} />;
  };
  return (
    <span className="value">
      <Select label="Comparison" value={c.op} options={ops} onChange={setOp} />
      {c.op === "in" ? <SetEditor e={one!} type={type} place={place} onChange={(e) => onChange({ op: "in", args: [e] })} /> : c.op !== "any" && input(0)}
      {c.op === "between" && <>–{input(1)}</>}
    </span>
  );
}

function TableEditor({ d, file, put }: Props<Table>) {
  const place = { file, event: d.on };
  const o = file.outcomes.find((x) => x.name === d.outcome);
  const move = (i: number, by: number) => { const rows = [...d.rows]; const [r] = rows.splice(i, 1); rows.splice(i + by, 0, r!); put({ ...d, rows }); };
  const free = file.events.find((e) => e.name === d.on)?.fields.filter((f) => !d.inputs.some((i) => i.op === "field" && i.text === f.name)) ?? [];
  return (
    <section>
      <div className="sentence"><span>For each</span><Select label="Event" className="strong" value={d.on} options={eventOptions(file)} onChange={(on) => put({ ...d, on })} />
        <span>event, the first row that matches gives</span>
        <Select label="Outcome" className="strong" value={d.outcome} options={file.outcomes.map((x) => [x.name, x.name] as const)}
          onChange={(outcome) => { const fs = file.outcomes.find((x) => x.name === outcome)?.fields ?? []; put({ ...d, outcome, rows: d.rows.map((r) => ({ ...r, args: fs.map((f) => start(f.type, f)) })) }); }} /></div>
      <div className="scroll"><table className="decision">
        <thead><tr><th />{d.inputs.map((e, i) => <th key={i}><code>{show(e)}</code>{d.inputs.length > 1 && <button className="quiet" aria-label="Remove this column" onClick={() => put({ ...d, inputs: d.inputs.filter((_, k) => k !== i), rows: d.rows.map((r) => ({ ...r, cells: r.cells.filter((_, k) => k !== i) })) })}>✕</button>}</th>)}
          {o?.fields?.map((f) => <th key={f.name} className="out">{f.name}</th>)}<th /></tr></thead>
        <tbody>{d.rows.map((r, i) => (
          <tr key={i}><td className="hint">{i + 1}</td>
            {r.cells.map((c, k) => <td key={k}><CellEditor c={c} place={place} type={d.inputs[k] ? typeOf(d.inputs[k], file, d.on) : "number"} onChange={(x) => put({ ...d, rows: d.rows.map((y, n) => (n === i ? { ...y, cells: y.cells.map((z, m) => (m === k ? x : z)) } : y)) })} /></td>)}
            {o?.fields?.map((f, k) => <td key={f.name} className="out"><Value e={r.args?.[k] ?? start(f.type)} type={f.type} place={place} onChange={(e) => put({ ...d, rows: d.rows.map((y, n) => (n === i ? { ...y, args: o.fields!.map((g, m) => (m === k ? e : y.args?.[m] ?? start(g.type))) } : y)) })} /></td>)}
            <td><span className="value"><button className="quiet" disabled={i === 0} aria-label="Move up" onClick={() => move(i, -1)}>↑</button><button className="quiet" disabled={i === d.rows.length - 1} aria-label="Move down" onClick={() => move(i, 1)}>↓</button>
              <button className="quiet" disabled={d.rows.length === 1} aria-label="Remove this row" onClick={() => put({ ...d, rows: d.rows.filter((_, k) => k !== i) })}>✕</button></span></td></tr>
        ))}</tbody></table></div>
      <div className="more">
        <button className="link" onClick={() => put({ ...d, rows: [...d.rows, { cells: d.inputs.map(() => ({ op: "any" })), args: (o?.fields ?? []).map((f) => start(f.type, f)) }] })}>+ row</button>
        <Select label="Add a column" className="add" value="" options={[["", "+ column…"], ...free.map((f) => [f.name, f.name] as [string, string]), ["past", "number of events in the past"]]}
          onChange={(v) => v && put({ ...d, inputs: [...d.inputs, v === "past" ? newHistory(place) : field(v)], rows: d.rows.map((r) => ({ ...r, cells: [...r.cells, { op: "any" }] })) })} />
      </div>
      <details><summary>Change what the columns look at</summary>{d.inputs.map((e, i) => <div key={i} className="sentence"><span>Column {i + 1}</span>
        {e.op === "agg" ? <Value e={e} place={place} onChange={(x) => put({ ...d, inputs: d.inputs.map((y, k) => (k === i ? x : y)) })} /> : <Formula label="Column" e={e} onChange={(x) => put({ ...d, inputs: d.inputs.map((y, k) => (k === i ? x : y)) })} />}</div>)}</details>
    </section>
  );
}

const titles: Record<Kind, string> = { event: "Event", outcome: "Outcome", list: "List", rule: "Rule", table: "Table", promise: "Promise" };

export function Editor({ kind, d, file, doc, onRename, onGone }: { kind: Kind; d: Declaration; file: File; doc: Doc; onRename: (to: string) => void; onGone: () => void }) {
  const put = (next: Declaration) => doc.put(kind, next);
  const noted = kind !== "event" && kind !== "list";
  return (
    <article className="editor" key={`${kind} ${d.name}`}>
      <header>
        <small>{titles[kind]}</small>
        <Input label="Name" className="title" value={d.name} valid={isName} onDone={onRename} />
        <button className="quiet" onClick={() => { const { span: _, ...rest } = d; doc.add(kind, { ...rest, name: freeName(file, d.name) }); }}>Copy</button>
        <button className="quiet" onClick={() => { doc.drop(kind, d.name); onGone(); }}>Delete</button>
      </header>
      {noted && <Input label="What it is for" className="note" placeholder="What is it for? People see this with each decision." value={(d as Rule).note ?? ""} onDone={(note) => put({ ...(d as Rule), note })} />}
      {kind === "rule" && <RuleEditor d={d as Rule} file={file} put={put} />}
      {kind === "table" && <TableEditor d={d as Table} file={file} put={put} />}
      {kind === "promise" && <PromiseEditor d={d as PromiseDef} file={file} put={put} />}
      {kind === "event" && <EventEditor d={d as EventDef} file={file} put={put} />}
      {kind === "outcome" && <OutcomeEditor d={d as Outcome} file={file} put={put} />}
      {kind === "list" && <ListEditor d={d as List} file={file} put={put} />}
    </article>
  );
}
