export type FieldType = "text" | "number" | "bool";
export type Scalar = string | number | boolean | null;

export interface Span { start: number; end: number }
export interface Field { name: string; type: FieldType; min?: number; max?: number; whole?: boolean; optional?: boolean }
export interface EventDef { name: string; fields: Field[]; span: Span }
export interface Outcome { name: string; fields?: Field[]; excludes?: string[]; note?: string; span: Span }
export interface Agg { fn: string; stream: string; field?: string; by?: string[]; where?: Expr; window: number }
export interface Expr { op: string; num?: number; text?: string; bool?: boolean; args?: Expr[]; agg?: Agg }
export interface List { name: string; items: Expr[]; span: Span }
export interface Action { outcome: string; args?: Expr[] }
export interface Rule { name: string; on: string; note?: string; when: Expr; then: Action; span: Span }
export interface Cell { op: string; args?: Expr[] }
export interface Row { cells: Cell[]; args?: Expr[] }
export interface Table { name: string; on: string; note?: string; inputs: Expr[]; outcome: string; rows: Row[]; span: Span }
export interface PromiseDef { kind: "never" | "most"; name: string; on: string; note?: string; expr: Expr; span: Span }
export interface File { events: EventDef[]; outcomes: Outcome[]; lists: List[]; rules: Rule[]; tables: Table[]; promises: PromiseDef[] }
export interface Problem { line: number; col: number; message: string }

export type Kind = "event" | "outcome" | "list" | "rule" | "table" | "promise";
export type Declaration = EventDef | Outcome | List | Rule | Table | PromiseDef;

export interface RuleEvent { id?: string; type: string; at: string; fields: Record<string, Scalar> }
export interface Given { outcome: string; values?: Scalar[]; rule: string; note?: string; why?: { condition: string; value?: Scalar }[]; also?: string[] }
export interface Decision { at: string; late?: boolean; given: Given[]; dropped?: string[]; broken?: string[]; problems?: string[]; values?: Record<string, number> }
export interface Step { event: RuleEvent; decision: Decision; before?: Decision }
export type Level = "problem" | "warning" | "info" | "ok" | "skipped";
export interface Result { check: string; name: string; level: Level; proven: boolean; upTo?: number; message: string; most?: number; trace?: Step[]; took: string }

export interface Project { id: string; name: string; created: string; live: number; silent: number; webhook: string }
export interface Version { number: number; source: string; note: string; author: string; created: string; approver?: string; approved?: string }
export interface StoredEvent { seq: number; id?: string; at: string; event: RuleEvent; version: number; decision: Decision; silent?: number; watched?: Decision }
export interface Info { who: string; model: string; solver: boolean; twoPeople: boolean }
export interface LogEntry { at: string; who: string; what: string }
export interface Tally { given: Record<string, number>; broken: Record<string, number>; right?: Record<string, number> }
export interface Backtest { events: number; unfit: number; bad: number; after: Tally; before?: Tally; changed: number; samples: { event: RuleEvent; before: Decision; after: Decision }[] }
export interface Proposal { source: string; changed: string[]; says: string; broken: Result[]; unchecked: Result[]; promises: string[]; checked: boolean; rounds: number }
