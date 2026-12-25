import type { Agg, Cell, Expr, FieldType, File, Declaration, Kind, Scalar, Span } from "./types";

export const comparisons = ["=", "!=", "<", "<=", ">", ">="];

export const num = (n: number): Expr => ({ op: "num", num: n });
export const text = (s: string): Expr => ({ op: "text", text: s });
export const field = (name: string): Expr => ({ op: "field", text: name });
export const not = (e: Expr): Expr => ({ op: "not", args: [e] });

const units: [number, string, string][] = [[86400, "d", "days"], [3600, "h", "hours"], [60, "m", "minutes"], [1, "s", "seconds"]];

export function windowParts(seconds: number): { n: number; unit: number } {
  const u = units.find(([size]) => seconds % size === 0 && seconds > 0) ?? units[3]!;
  return { n: seconds / u[0], unit: u[0] };
}
export const windowUnits = units.map(([size, , name]) => ({ size, name }));

const strength: Record<string, number> = { or: 1, and: 2, not: 3, "=": 4, "!=": 4, "<": 4, "<=": 4, ">": 4, ">=": 4, in: 4, "+": 5, "-": 5, "*": 6, "/": 6, neg: 7 };

const quote = (s: string) => `"${s.replace(/[\n\r]/g, " ").replace(/\\/g, "\\\\").replace(/"/g, '\\"')}"`;

/** Shows an expression as text. The server prints what is saved; this is for display. */
export function show(e: Expr): string {
  const k = strength[e.op] ?? 0;
  const arg = (i: number, least: number) => {
    const a = e.args?.[i];
    if (!a) return "?";
    const s = show(a);
    return a.op in strength && strength[a.op]! < least ? `(${s})` : s;
  };
  switch (e.op) {
    case "num": return String(e.num ?? 0);
    case "text": return quote(e.text ?? "");
    case "bool": return String(e.bool ?? false);
    case "field": case "list": return e.text ?? "?";
    case "items": return `[${(e.args ?? []).map(show).join(", ")}]`;
    case "got": return `got ${e.text}`;
    case "call": return `${e.text}(${(e.args ?? []).map(show).join(", ")})`;
    case "agg": return showAgg(e.agg!);
    case "neg": return `-${arg(0, k + 1)}`;
    case "not": {
      const a = e.args![0]!;
      return a.op === "in" ? `${show(a.args![0]!)} not in ${show(a.args![1]!)}` : `not ${arg(0, k)}`;
    }
    case "and": case "or": return e.args!.map((_, i) => arg(i, k + 1)).join(` ${e.op} `);
    case "+": case "-": case "*": case "/": return `${arg(0, k)} ${e.op} ${arg(1, k + 1)}`;
  }
  return `${arg(0, k + 1)} ${e.op} ${arg(1, k + 1)}`;
}

function showAgg(a: Agg): string {
  const { n, unit } = windowParts(a.window);
  const u = units.find(([size]) => size === unit)![1];
  return `${a.fn}(${a.stream}${a.field ? `.${a.field}` : ""}${a.by?.length ? ` by ${a.by.join(", ")}` : ""}${a.where ? ` where ${show(a.where)}` : ""}, ${n}${u})`;
}

export function showCell(c: Cell): string {
  if (c.op === "any" || !c.args?.length) return "any";
  if (c.op === "=") return show(c.args[0]!);
  if (c.op === "between") return `${show(c.args[0]!)}..${show(c.args[1]!)}`;
  return `${c.op} ${show(c.args[0]!)}`;
}

/** What a line of a condition looks like in the editor. */
export type Line =
  | { kind: "compare"; op: string; left: Expr; right: Expr }
  | { kind: "in"; not: boolean; left: Expr; set: Expr }
  | { kind: "call"; not: boolean; fn: string; left: Expr; part?: string }
  | { kind: "bool"; not: boolean; left: Expr }
  | { kind: "got"; not: boolean; outcome: string }
  | { kind: "group"; op: "and" | "or"; args: Expr[] }
  | { kind: "formula"; text: string };

export function toLine(e: Expr): Line {
  if (e.op === "and" || e.op === "or") return { kind: "group", op: e.op, args: e.args! };
  const negated = e.op === "not";
  const x = negated ? e.args![0]! : e;
  if (x.op === "field") return { kind: "bool", not: negated, left: x };
  if (x.op === "got") return { kind: "got", not: negated, outcome: x.text! };
  if (x.op === "in") return { kind: "in", not: negated, left: x.args![0]!, set: x.args![1]! };
  if (x.op === "call" && ["has", "contains", "starts_with"].includes(x.text!)) {
    return { kind: "call", not: negated, fn: x.text!, left: x.args![0]!, part: x.args![1]?.text };
  }
  if (!negated && comparisons.includes(x.op)) return { kind: "compare", op: x.op, left: x.args![0]!, right: x.args![1]! };
  return { kind: "formula", text: show(e) };
}

export function fromLine(l: Exclude<Line, { kind: "formula" }>): Expr {
  const maybe = (n: boolean, e: Expr) => (n ? not(e) : e);
  switch (l.kind) {
    case "compare": return { op: l.op, args: [l.left, l.right] };
    case "in": return maybe(l.not, { op: "in", args: [l.left, l.set] });
    case "call": return maybe(l.not, { op: "call", text: l.fn, args: l.part === undefined ? [l.left] : [l.left, text(l.part)] });
    case "bool": return maybe(l.not, l.left);
    case "got": return maybe(l.not, { op: "got", text: l.outcome });
    case "group": return l.args.length === 0 ? { op: "bool", bool: true } : l.args.length === 1 ? l.args[0]! : { op: l.op, args: l.args };
  }
}

export function typeOf(e: Expr, file: File, event: string): FieldType {
  switch (e.op) {
    case "text": return "text";
    case "field": return file.events.find((x) => x.name === event)?.fields.find((f) => f.name === e.text)?.type ?? "number";
    case "num": case "neg": case "+": case "-": case "*": case "/": case "agg": return "number";
    case "call": return e.text === "hour" || e.text === "weekday" ? "number" : "bool";
  }
  return "bool";
}

/** Replaces a part of the text. The server counts bytes, not characters. */
export function splice(source: string, span: Span, next: string): string {
  const bytes = new TextEncoder().encode(source);
  const d = new TextDecoder();
  return d.decode(bytes.slice(0, span.start)) + next + d.decode(bytes.slice(span.end));
}

/** Removes a declaration and the empty line that it leaves. */
export function remove(source: string, span: Span): string {
  const mark = "\u0000";
  return splice(source, span, mark).replace(new RegExp(`${mark}[ \t]*\n?\n?`), "");
}

/** Renames a word everywhere outside of texts and comments. */
export function rename(source: string, from: string, to: string): string {
  return source.replace(/"(?:\\.|[^"\\\n])*"|#[^\n]*|[A-Za-z_][A-Za-z0-9_]*/g, (w) => (w === from ? to : w));
}

export function all(file: File): { kind: Kind; d: Declaration }[] {
  return [
    ...file.events.map((d) => ({ kind: "event" as const, d })), ...file.outcomes.map((d) => ({ kind: "outcome" as const, d })),
    ...file.lists.map((d) => ({ kind: "list" as const, d })), ...file.rules.map((d) => ({ kind: "rule" as const, d })),
    ...file.tables.map((d) => ({ kind: "table" as const, d })), ...file.promises.map((d) => ({ kind: "promise" as const, d })),
  ];
}

export function find(file: File, kind: Kind, name: string): Declaration {
  const x = all(file).find((y) => y.kind === kind && y.d.name === name);
  if (!x) throw new Error(`There is no ${kind} ${name} any more.`);
  return x.d;
}

/** Returns the file with one declaration changed. */
export function swap(file: File, kind: Kind, name: string, d: Declaration): File {
  const key = `${kind}s` as keyof File;
  return { ...file, [key]: (file[key] as Declaration[]).map((x) => (x.name === name ? d : x)) };
}

export function freeName(file: File, base: string): string {
  const names = new Set(all(file).map((x) => x.d.name));
  for (let i = 1; ; i++) {
    const name = i === 1 ? base : `${base}_${i}`;
    if (!names.has(name)) return name;
  }
}

export function duration(ms: number): string {
  if (ms < 1000) return ms === 0 ? "at the same time" : `${ms} ms`;
  const parts: string[] = [];
  let s = Math.round(ms / 1000);
  for (const [size, short] of [[86400, "d"], [3600, "h"], [60, "min"], [1, "s"]] as const) {
    const n = Math.floor(s / size);
    if (n) parts.push(`${n} ${short}`);
    s -= n * size;
  }
  return parts.slice(0, 2).join(" ");
}

export const showValue = (v: Scalar | undefined): string => (v === true ? "yes" : v === false ? "no" : v === null || v === undefined ? "missing" : typeof v === "number" ? v.toLocaleString("en-US", { maximumFractionDigits: 4 }) : v);

/** Puts declarations in another order: the texts change places, the rest stays. */
export function reorder(source: string, spans: Span[], order: number[]): string {
  const bytes = new TextEncoder().encode(source), d = new TextDecoder();
  const texts = spans.map((s) => d.decode(bytes.slice(s.start, s.end)));
  let out = source;
  for (let i = spans.length - 1; i >= 0; i--) out = splice(out, spans[i]!, texts[order[i]!]!);
  return out;
}

export type DiffLine = { sign: " " | "+" | "-"; text: string };

/** Compares two texts line by line. */
export function diff(a: string, b: string): DiffLine[] {
  const x = a.split("\n"), y = b.split("\n");
  const len = Array.from({ length: x.length + 1 }, () => new Array<number>(y.length + 1).fill(0));
  for (let i = x.length - 1; i >= 0; i--) for (let j = y.length - 1; j >= 0; j--) len[i]![j] = x[i] === y[j] ? len[i + 1]![j + 1]! + 1 : Math.max(len[i + 1]![j]!, len[i]![j + 1]!);
  const out: DiffLine[] = [];
  let i = 0, j = 0;
  while (i < x.length || j < y.length) {
    if (i < x.length && j < y.length && x[i] === y[j]) { out.push({ sign: " ", text: x[i]! }); i++; j++; }
    else if (i < x.length && (j === y.length || len[i + 1]![j]! >= len[i]![j + 1]!)) out.push({ sign: "-", text: x[i++]! });
    else out.push({ sign: "+", text: y[j++]! });
  }
  return out;
}
