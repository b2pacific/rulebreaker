import { useCallback, useEffect, useRef, useState } from "react";
import { api } from "./api";
import { find, remove, splice, swap } from "./lang";
import type { Declaration, File, Kind, Problem } from "./types";

export interface Parsed { source: string; file: File; problems: Problem[] }

const parse = async (source: string): Promise<Parsed> => ({ source, ...(await api<{ file: File; problems: Problem[] }>("POST", "parse", { source })) });

type Without<T> = T extends unknown ? Omit<T, "span"> : never;
/** A declaration that is not in the text yet. */
export type Fresh = Without<Declaration>;

export interface Doc {
  source: string;
  parsed: Parsed | null;
  /** The blocks show the present text, so they can change it. */
  fresh: boolean;
  error: string;
  setSource(s: string): void;
  /** Changes the declaration with this name and leaves the rest alone. */
  put(kind: Kind, d: Declaration, name?: string): void;
  add(kind: Kind, d: Fresh): void;
  drop(kind: Kind, name: string): void;
  /** Changes the whole text, after the edits that are still on their way. */
  rewrite(f: (p: Parsed) => string): void;
  undo?: () => void;
}

/** The rule text is the truth. Every editor changes it and reads it again. */
export function useDocument(key: string, initial: string): Doc {
  const [source, set] = useState(() => localStorage.getItem(key) ?? initial);
  const [parsed, setParsed] = useState<Parsed | null>(null);
  const [error, setError] = useState("");
  const [past, setPast] = useState<string[]>([]);
  const now = useRef(source);
  const queue = useRef(Promise.resolve());

  const change = useCallback((next: string, remember = true) => {
    if (next === now.current) return;
    const old = now.current;
    if (remember) setPast((p) => [...p.slice(-99), old]);
    now.current = next;
    set(next);
    if (next === initial) localStorage.removeItem(key);
    else localStorage.setItem(key, next);
  }, [key, initial]);

  useEffect(() => {
    let current = true;
    const t = setTimeout(() => {
      parse(source).then((p) => { if (current) { setParsed(p); setError(""); } }, (e: Error) => { if (current) setError(e.message); });
    }, parsed ? 120 : 0);
    return () => { current = false; clearTimeout(t); };
    // The first text is read at once, later ones after a pause in typing.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [source]);

  // Changes run one after the other, each on the result of the one before.
  const edit = useCallback((f: (p: Parsed) => Promise<string>) => {
    queue.current = queue.current.then(async () => {
      try {
        const next = await f(await parse(now.current));
        const p = await parse(next);
        change(next);
        setParsed(p);
        setError("");
      } catch (e) {
        setError((e as Error).message);
        await parse(now.current).then(setParsed, () => {}); // forget what was shown early
      }
    });
  }, [change]);

  const print = async (kind: Kind, d: unknown) => (await api<{ text: string }>("POST", "print", { [kind]: d })).text;

  return {
    source, parsed, error, fresh: parsed?.source === source,
    setSource: change,
    put: (kind, d, name = d.name) => {
      // Show the change at once, so that a quick second edit builds on it.
      // Places in the text are looked up later, as edits before this one can
      // still move them.
      setParsed((p) => p && { ...p, file: swap(p.file, kind, name, d) });
      edit(async (p) => splice(p.source, find(p.file, kind, name).span, await print(kind, d)));
    },
    add: (kind, d) => edit(async (p) => `${p.source.trimEnd()}\n\n${await print(kind, { ...d, span: { start: 0, end: 0 } })}\n`.trimStart()),
    drop: (kind, name) => edit(async (p) => remove(p.source, find(p.file, kind, name).span)),
    rewrite: (f) => edit(async (p) => f(p)),
    undo: past.length ? () => { const last = past.at(-1)!; setPast(past.slice(0, -1)); change(last, false); } : undefined,
  };
}
