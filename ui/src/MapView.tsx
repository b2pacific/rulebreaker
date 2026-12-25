import { Background, Controls, Handle, Position, ReactFlow, useNodesState, type Connection, type Edge, type Node, type NodeProps } from "@xyflow/react";
import "@xyflow/react/dist/style.css";
import { useEffect, useMemo } from "react";
import type { Doc } from "./document";
import { freeName, num, text } from "./lang";
import type { Expr, File, Kind, Level } from "./types";

type Data = { name: string; note?: string; kind: Kind; level?: Level; tone?: number };
type Item = Node<Data, "item">;

function ItemNode({ data, selected }: NodeProps<Item>) {
  return (
    <div className={`node ${data.kind} ${data.level ?? ""} ${selected ? "selected" : ""} ${data.tone === undefined ? "" : `tone${data.tone}`}`}>
      {data.kind !== "event" && <Handle type="target" position={Position.Left} />}
      <small>{data.kind}</small><b>{data.name}</b>{data.note && <p>{data.note}</p>}
      {data.kind !== "outcome" && <Handle type="source" position={Position.Right} />}
    </div>
  );
}
const nodeTypes = { item: ItemNode };

/** Names of events and outcomes that an expression looks at in the past. */
function streams(e: Expr | undefined, out = new Set<string>()): Set<string> {
  if (!e) return out;
  if (e.agg) { out.add(e.agg.stream); streams(e.agg.where, out); }
  if (e.op === "got") out.add(e.text!);
  e.args?.forEach((a) => streams(a, out));
  return out;
}

/** Shows which event leads through which rule to which outcome. */
export function MapView({ file, doc, levels, selected, onSelect }: { file: File; doc: Doc; levels: Map<string, Level>; selected?: string; onSelect: (kind: Kind, name: string) => void }) {
  const steps = useMemo(() => [...file.rules.map((r) => ({ kind: "rule" as const, d: r, to: r.then.outcome, looks: streams(r.when) })),
    ...file.tables.map((t) => ({ kind: "table" as const, d: t, to: t.outcome, looks: streams({ op: "and", args: t.inputs }) }))].sort((a, b) => a.d.span.start - b.d.span.start), [file]);
  const target = useMemo<Item[]>(() => {
    const gap = 104, height = Math.max(steps.length, file.events.length, file.outcomes.length) * gap;
    const place = (n: number, i: number) => (height - n * gap) / 2 + i * gap;
    const node = (kind: Kind, name: string, x: number, y: number, more: Partial<Data>): Item => ({ id: name, type: "item", position: { x, y }, data: { kind, name, ...more }, selected: name === selected });
    return [
      ...file.events.map((e, i) => node("event", e.name, 0, place(file.events.length, i), { note: `${e.fields.length} fields` })),
      ...steps.map((s, i) => node(s.kind, s.d.name, 300, place(steps.length, i), { note: s.d.note, level: levels.get(s.d.name) })),
      ...file.outcomes.map((o, i) => node("outcome", o.name, 640, place(file.outcomes.length, i), { note: o.note, tone: Math.min(i, 5) })),
    ];
  }, [file, steps, levels, selected]);
  const [nodes, setNodes, onNodesChange] = useNodesState<Item>(target);
  useEffect(() => setNodes((old) => target.map((n) => ({ ...n, position: old.find((o) => o.id === n.id)?.position ?? n.position }))), [target, setNodes]);

  const edges = useMemo<Edge[]>(() => steps.flatMap((s) => {
    const on = s.d.name === selected;
    return [
      { id: `${s.d.on}>${s.d.name}`, source: s.d.on, target: s.d.name, animated: on },
      { id: `${s.d.name}>${s.to}`, source: s.d.name, target: s.to, animated: on },
    ];
  }), [steps, selected]);

  const connect = ({ source, target: to }: Connection) => {
    const event = file.events.find((e) => e.name === source);
    const outcome = file.outcomes.find((o) => o.name === to);
    const args = (outcome?.fields ?? []).map((f) => (f.type === "text" ? text("") : f.type === "bool" ? { op: "bool", bool: true } : num(Math.max(0, f.min ?? 0))));
    const from = steps.find((s) => s.d.name === source), rule = steps.find((s) => s.d.name === to);
    if (event && outcome) {
      const name = freeName(file, `${event.name}_${outcome.name}`);
      doc.add("rule", { name, on: event.name, when: { op: "bool", bool: true }, then: { outcome: outcome.name, args } });
      onSelect("rule", name);
    } else if (event && rule) doc.put(rule.kind, { ...rule.d, on: event.name });
    else if (from?.kind === "rule" && outcome) doc.put("rule", { ...from.d, then: { outcome: outcome.name, args } });
    else if (from?.kind === "table" && outcome) doc.put("table", { ...from.d, outcome: outcome.name, rows: from.d.rows.map((r) => ({ ...r, args })) });
  };
  return (
    <div className="map">
      <ReactFlow nodes={nodes} edges={edges} nodeTypes={nodeTypes} onNodesChange={onNodesChange} onConnect={connect} onNodeClick={(_, n) => onSelect(n.data.kind, n.id)}
        isValidConnection={(c) => { const kind = (id: string | null) => nodes.find((n) => n.id === id)?.data.kind; const a = kind(c.source), b = kind(c.target); return a === "event" ? b !== "event" : b === "outcome"; }}
        deleteKeyCode={null} fitView fitViewOptions={{ padding: 0.15, maxZoom: 1 }} minZoom={0.2}>
        <Background gap={22} /><Controls showInteractive={false} />
      </ReactFlow>
      <p className="hint tip">Drag from the dot of an event to a rule or an outcome, or from a rule to another outcome.</p>
    </div>
  );
}
