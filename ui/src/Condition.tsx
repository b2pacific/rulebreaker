import { useState, type DragEvent } from "react";
import { api } from "./api";
import { comparisons, field, fromLine, num, show, text, toLine, typeOf, windowParts, windowUnits, type Line } from "./lang";
import { Input, isNumber, Select } from "./parts";
import type { Agg, Expr, Field, FieldType, File } from "./types";

/** Where an expression stands, which decides what can be used in it. */
export interface Place { file: File; event: string; inside?: boolean }

export const dragType = "application/x-rulebreaker-expr";

const fieldsOf = (p: Place): Field[] => p.file.events.find((e) => e.name === p.event)?.fields ?? [];
const names = <T extends { name: string }>(xs: T[]) => xs.map((x) => [x.name, x.name] as const);

export function newHistory(p: Place): Expr {
  const by = fieldsOf(p).find((f) => f.type === "text")?.name;
  return { op: "agg", agg: { fn: "count", stream: p.event, by: by ? [by] : [], window: 600 } };
}

/** A new line that starts with a value, and already makes sense. */
export function newLine(left: Expr, p: Place): Expr {
  const type = typeOf(left, p.file, p.event);
  if (type === "bool") return left;
  if (type === "text") return { op: "=", args: [left, text("")] };
  return { op: left.op === "agg" ? ">=" : ">", args: [left, num(left.op === "agg" ? 3 : 0)] };
}

/** Formulas are typed. The server reads them as part of a small rule. */
export function Formula({ e, onChange, label }: { e: Expr; onChange: (e: Expr) => void; label: string }) {
  const [bad, setBad] = useState("");
  const read = async (s: string) => {
    const r = await api<{ file: File; problems: { message: string }[] }>("POST", "parse", { source: `most x on e of ${s}\n` });
    const p = r.file.promises[0];
    // The names are unknown in this small text, so only the form is checked.
    if (p && r.file.promises.length === 1) { setBad(""); onChange(p.expr); } else setBad(r.problems[0]?.message ?? "This cannot be read.");
  };
  return <><Input label={label} className="mono wide" value={show(e)} onDone={(v) => void read(v)} />{bad && <span className="hint problem">{bad}</span>}</>;
}

function HistoryEditor({ a, place, onChange }: { a: Agg; place: Place; onChange: (a: Agg) => void }) {
  const { file } = place;
  const stream = file.events.find((e) => e.name === a.stream);
  const fields = stream?.fields ?? file.outcomes.find((o) => o.name === a.stream)?.fields ?? [];
  const usable = a.fn === "distinct" ? fields : fields.filter((f) => f.type === "number");
  const { n, unit } = windowParts(a.window);
  const left = fieldsOf(place).filter((f) => !a.by?.includes(f.name) && (!stream || stream.fields.some((x) => x.name === f.name && x.type === f.type)));
  const setFn = (fn: string) => {
    const ok = fn === "distinct" ? fields : fields.filter((f) => f.type === "number");
    onChange({ ...a, fn, field: fn === "count" ? undefined : ok.some((f) => f.name === a.field) ? a.field : ok[0]?.name });
  };
  return (
    <span className="history">
      <Select label="What to work out" value={a.fn} onChange={setFn} options={[["count", "number of"], ["sum", "total of"], ["avg", "average of"], ["min", "smallest of"], ["max", "largest of"], ["distinct", "number of different"]]} />
      {a.fn !== "count" && <><Select label="Field" value={a.field ?? ""} options={names(usable)} onChange={(f) => onChange({ ...a, field: f })} /><span>in</span></>}
      <Select label="Events to look at" value={a.stream}
        options={[...file.events.map((e) => [e.name, `${e.name} events`] as const), ...file.outcomes.map((o) => [o.name, `events that got ${o.name}`] as const)]}
        onChange={(s) => onChange({ fn: "count", stream: s, by: a.by, window: a.window })} />
      <span>{a.by?.length ? "with the same" : "of everyone"}</span>
      {a.by?.map((b) => <button key={b} className="tag" title={`Do not group by ${b}`} onClick={() => onChange({ ...a, by: a.by!.filter((x) => x !== b) })}>{b} ✕</button>)}
      {left.length > 0 && <Select label="Group by" className="add" value="" options={[["", "+ same…"] as const, ...names(left)]} onChange={(b) => b && onChange({ ...a, by: [...(a.by ?? []), b] })} />}
      <span>in the last</span>
      <Input label="How long" className="fit" value={String(n)} valid={(v) => /^[1-9]\d{0,5}$/.test(v)} onDone={(v) => onChange({ ...a, window: Number(v) * unit })} />
      <Select label="Unit of time" value={String(unit)} options={windowUnits.map((u) => [String(u.size), u.name] as const)} onChange={(u) => onChange({ ...a, window: n * Number(u) })} />
      {stream && (a.where
        ? <span className="where"><span>counting only those where</span><Condition e={a.where} place={{ file, event: a.stream, inside: true }} onChange={(w) => onChange({ ...a, where: w })} onEmpty={() => onChange({ ...a, where: undefined })} /></span>
        : <button className="link" onClick={() => onChange({ ...a, where: newLine(field(stream.fields[0]?.name ?? ""), { file, event: a.stream, inside: true }) })}>+ only those where…</button>)}
    </span>
  );
}

/** Chooses a value: a field, a constant, something from the past, or a formula. */
export function Value({ e, place, type, onChange }: { e: Expr; place: Place; type?: FieldType; onChange: (e: Expr) => void }) {
  const constant = e.op === "num" || e.op === "text" || (e.op === "bool" && type === "bool");
  const kind = constant ? "constant" : e.op === "field" ? `field:${e.text}` : e.op === "agg" ? "history" : e.op === "call" && (e.text === "hour" || e.text === "weekday") ? e.text : "formula";
  const options: [string, string][] = [];
  if (type) options.push(["constant", "the value"]);
  for (const f of fieldsOf(place)) if (!type || f.type === type) options.push([`field:${f.name}`, f.name]);
  if ((!type || type === "number") && !place.inside) options.push(["history", "the past: number or total of…"], ["hour", "the hour (0–23, UTC)"], ["weekday", "the weekday (1 = Monday)"]);
  if (!type || type === "number") options.push(["formula", "a formula"]);
  const choose = (k: string) => {
    if (k === kind) return;
    if (k === "constant") onChange(type === "text" ? text("") : type === "bool" ? { op: "bool", bool: true } : num(0));
    else if (k.startsWith("field:")) onChange(field(k.slice(6)));
    else if (k === "history") onChange(newHistory(place));
    else if (k === "formula") onChange({ op: "*", args: [["num", "text", "bool"].includes(e.op) ? num(1) : e, num(1)] });
    else onChange({ op: "call", text: k });
  };
  return (
    <span className="value">
      <Select label="Kind of value" className={constant ? "kind" : ""} value={kind} options={options} onChange={choose} />
      {e.op === "num" && <Input label="Number" className="fit" value={String(e.num ?? 0)} valid={isNumber} onDone={(v) => onChange(num(Number(v)))} />}
      {e.op === "text" && <Input label="Text" className="fit" value={e.text ?? ""} placeholder="text" onDone={(v) => onChange(text(v))} />}
      {e.op === "bool" && <Select label="Yes or no" value={String(e.bool ?? false)} options={[["true", "yes"], ["false", "no"]]} onChange={(v) => onChange({ op: "bool", bool: v === "true" })} />}
      {kind === "history" && <HistoryEditor a={e.agg!} place={place} onChange={(agg) => onChange({ op: "agg", agg })} />}
      {kind === "formula" && <Formula label="Formula" e={e} onChange={onChange} />}
    </span>
  );
}

const words: Record<string, string> = { "=": "is", "!=": "is not", "<": "is less than", "<=": "is at most", ">": "is more than", ">=": "is at least" };

/** The list of a condition such as "country is in …". */
export function SetEditor({ e, place, type, onChange }: { e: Expr; place: Place; type: FieldType; onChange: (e: Expr) => void }) {
  const lists = place.file.lists.filter((l) => (l.items[0]?.op === "num" ? "number" : "text") === type);
  return (
    <span className="value">
      <Select label="List" value={e.op === "list" ? `list:${e.text}` : "own"} options={[["own", "these values"], ...lists.map((l) => [`list:${l.name}`, `the list ${l.name}`] as [string, string])]}
        onChange={(v) => onChange(v === "own" ? { op: "items", args: place.file.lists.find((l) => l.name === e.text)?.items ?? [] } : { op: "list", text: v.slice(5) })} />
      {e.op === "items" && <Items items={e.args ?? []} type={type} onChange={(args) => onChange({ op: "items", args })} />}
    </span>
  );
}

export function Items({ items, type, onChange }: { items: Expr[]; type: FieldType; onChange: (items: Expr[]) => void }) {
  return (
    <Input label="Values, separated by commas" className="wide" value={items.map((i) => (i.op === "num" ? String(i.num ?? 0) : i.text)).join(", ")} placeholder="values, separated by commas"
      valid={(v) => v.split(",").some((x) => x.trim()) && (type !== "number" || v.split(",").every((x) => !x.trim() || isNumber(x)))}
      onDone={(v) => onChange(v.split(",").map((x) => x.trim()).filter(Boolean).map((x) => (type === "number" ? num(Number(x)) : text(x))))} />
  );
}

function LineEditor({ e, place, onChange }: { e: Expr; place: Place; onChange: (e: Expr) => void }) {
  const l = toLine(e);
  if (l.kind === "group") return null;
  if (l.kind === "formula") return <Formula label="Condition" e={e} onChange={onChange} />;
  const set = (x: Exclude<Line, { kind: "formula" }>) => onChange(fromLine(x));

  const got = place.inside ? place.file.outcomes.map((o) => [`got:${o.name}`, `the outcome ${o.name}`] as const) : [];
  if (l.kind === "got") {
    return (
      <>
        <Select label="What to look at" value={`got:${l.outcome}`} options={[...got, ...fieldsOf(place).map((f) => [`field:${f.name}`, f.name] as const)]}
          onChange={(v) => (v.startsWith("got:") ? set({ ...l, outcome: v.slice(4) }) : onChange(newLine(field(v.slice(6)), place)))} />
        <Select label="Given or not" value={String(l.not)} options={[["false", "was given"], ["true", "was not given"]]} onChange={(v) => set({ ...l, not: v === "true" })} />
      </>
    );
  }
  const left = l.left;
  const type = typeOf(left, place.file, place.event);
  const def = left.op === "field" ? fieldsOf(place).find((f) => f.name === left.text) : undefined;
  const ops: [string, string][] = type === "bool" ? [["yes", "is yes"], ["no", def?.optional ? "is not yes" : "is no"]]
    : type === "text" ? [["=", "is"], ["!=", "is not"], ["in", "is one of"], ["not in", "is none of"], ["contains", "contains"], ["not contains", "does not contain"], ["starts_with", "starts with"], ["not starts_with", "does not start with"]]
      : [...comparisons.map((c) => [c, words[c]!] as [string, string]), ["in", "is one of"], ["not in", "is none of"]];
  if (def?.optional) ops.push(["has", "is there"], ["not has", "is missing"]);
  const op = l.kind === "compare" ? l.op : l.kind === "bool" ? (l.not ? "no" : "yes") : (l.not ? "not " : "") + (l.kind === "in" ? "in" : l.fn);
  const setOp = (next: string) => {
    const no = next.startsWith("not ");
    const base = no ? next.slice(4) : next;
    if (next === "yes" || next === "no") set({ kind: "bool", not: next === "no", left });
    else if (comparisons.includes(next)) set({ kind: "compare", op: next, left, right: l.kind === "compare" ? l.right : type === "text" ? text("") : num(0) });
    else if (base === "in") set({ kind: "in", not: no, left, set: l.kind === "in" ? l.set : { op: "items", args: [l.kind === "compare" && ["num", "text"].includes(l.right.op) ? l.right : type === "text" ? text("") : num(0)] } });
    else if (base === "has") set({ kind: "call", not: no, fn: "has", left });
    else set({ kind: "call", not: no, fn: base, left, part: l.kind === "call" ? l.part ?? "" : "" });
  };
  const setLeft = (x: Expr) => {
    if (typeOf(x, place.file, place.event) !== type || (l.kind === "call" && l.fn === "has")) onChange(newLine(x, place));
    else set({ ...l, left: x });
  };
  return (
    <>
      <Value e={left} place={place} onChange={setLeft} />
      <Select label="Comparison" value={op} options={ops} onChange={setOp} />
      {l.kind === "compare" && <Value e={l.right} place={place} type={type} onChange={(right) => set({ ...l, right })} />}
      {l.kind === "in" && <SetEditor e={l.set} place={place} type={type} onChange={(s) => set({ ...l, set: s })} />}
      {l.kind === "call" && l.part !== undefined && <Input label="Text" className="fit" value={l.part} placeholder="text" onDone={(part) => set({ ...l, part })} />}
      {got.length > 0 && left.op === "field" && <Select label="Look at an outcome instead" className="add" value="" options={[["", "or an outcome…"] as const, ...got]} onChange={(v) => v && onChange({ op: "got", text: v.slice(4) })} />}
    </>
  );
}

/** A condition: lines that are joined by "and" or "or", and groups of them. */
export function Condition({ e, place, onChange, onEmpty, deep = 0 }: { e: Expr; place: Place; onChange: (e: Expr) => void; onEmpty?: () => void; deep?: number }) {
  const [over, setOver] = useState(false);
  const l = toLine(e);
  const always = e.op === "bool" && e.bool === true;
  const args = l.kind === "group" ? l.args : always ? [] : [e];
  const op = l.kind === "group" ? l.op : "and";
  const set = (next: Expr[], o = op) => {
    if (next.length === 0 && onEmpty) onEmpty();
    else onChange(fromLine({ kind: "group", op: o, args: next }));
  };
  const drop = (ev: DragEvent) => {
    const data = ev.dataTransfer.getData(dragType);
    setOver(false);
    if (!data) return;
    ev.preventDefault();
    ev.stopPropagation();
    const left = JSON.parse(data) as Expr;
    if (place.inside && (left.op !== "field" || !fieldsOf(place).some((f) => f.name === left.text))) return;
    set([...args, newLine(left, place)]);
  };
  const first = fieldsOf(place)[0];
  return (
    <div className={`condition ${over ? "over" : ""} ${deep ? "nested" : ""}`} onDrop={drop} onDragLeave={() => setOver(false)}
      onDragOver={(ev) => { if (ev.dataTransfer.types.includes(dragType)) { ev.preventDefault(); ev.stopPropagation(); setOver(true); } }}>
      {always && <p className="hint">Always. Add a line, or drag a field here.</p>}
      {args.map((a, i) => (
        <div className="line" key={i}>
          {i === 0 ? <span className="join" />
            : <button className="join" title="Switch between and / or for this group" onClick={() => set(args, op === "and" ? "or" : "and")}>{op}</button>}
          {a.op === "and" || a.op === "or"
            ? <Condition e={a} place={place} deep={deep + 1} onChange={(x) => set(args.map((y, k) => (k === i ? x : y)))} onEmpty={() => set(args.filter((_, k) => k !== i))} />
            : <div className="sentence"><LineEditor e={a} place={place} onChange={(x) => set(args.map((y, k) => (k === i ? x : y)))} /></div>}
          <button className="quiet" aria-label="Remove this line" title="Remove this line" onClick={() => set(args.filter((_, k) => k !== i))}>✕</button>
        </div>
      ))}
      <div className="more">
        {first && <button className="link" onClick={() => set([...args, newLine(field(first.name), place)])}>+ condition</button>}
        {!place.inside && <button className="link" onClick={() => set([...args, newLine(newHistory(place), place)])}>+ look at the past</button>}
        {first && args.length > 0 && deep < 2 && <button className="link" onClick={() => set([...args, { op: op === "and" ? "or" : "and", args: [newLine(field(first.name), place), newLine(field(first.name), place)] }])}>+ group with “{op === "and" ? "or" : "and"}”</button>}
      </div>
    </div>
  );
}
