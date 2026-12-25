import { HighlightStyle, StreamLanguage, syntaxHighlighting } from "@codemirror/language";
import { setDiagnostics } from "@codemirror/lint";
import { EditorState } from "@codemirror/state";
import { EditorView } from "@codemirror/view";
import { tags } from "@lezer/highlight";
import { basicSetup } from "codemirror";
import { useEffect, useRef } from "react";
import type { Problem } from "./types";

const declare = /^(event|outcome|list|rule|table|never|most)$/;
const word = /^(on|when|then|of|by|where|and|or|not|in|any|got|excludes|optional|whole)$/;
const type = /^(text|number|bool|true|false)$/;
const fn = /^(count|sum|avg|min|max|distinct|hour|weekday|contains|starts_with|has)$/;

const language = StreamLanguage.define({
  token(s) {
    if (s.eatSpace()) return null;
    if (s.match(/#.*/)) return "comment";
    if (s.match(/"(?:\\.|[^"\\])*"?/)) return "string";
    if (s.match(/\d+(?:\.\d+)?[smhd]?\b/)) return "number";
    const m = s.match(/[A-Za-z_][A-Za-z0-9_]*/) as RegExpMatchArray | null;
    if (!m) { s.next(); return "operator"; }
    return declare.test(m[0]) ? "keyword" : word.test(m[0]) ? "modifier" : type.test(m[0]) ? "typeName" : fn.test(m[0]) ? "function" : "variableName";
  },
  tokenTable: { modifier: tags.modifier, function: tags.function(tags.variableName) },
  languageData: { commentTokens: { line: "#" } },
});

const colors = syntaxHighlighting(HighlightStyle.define([
  { tag: tags.keyword, color: "var(--accent)", fontWeight: "600" }, { tag: tags.modifier, color: "var(--accent)" }, { tag: tags.comment, color: "var(--soft)", fontStyle: "italic" },
  { tag: tags.string, color: "var(--info)" }, { tag: tags.number, color: "var(--warning)" }, { tag: tags.typeName, color: "var(--info)" }, { tag: tags.function(tags.variableName), color: "var(--tone1)" },
]));

const look = EditorView.theme({
  "&": { height: "100%", fontSize: "13.5px", backgroundColor: "var(--card)", color: "var(--ink)" }, ".cm-scroller": { fontFamily: "var(--mono)", lineHeight: "1.65" },
  ".cm-gutters": { backgroundColor: "var(--card)", color: "var(--soft)", border: "none" }, ".cm-activeLine, .cm-activeLineGutter": { backgroundColor: "var(--hover)" },
  ".cm-cursor": { borderLeftColor: "var(--ink)" }, "&.cm-focused": { outline: "none" }, ".cm-tooltip": { backgroundColor: "var(--card)", color: "var(--ink)", border: "1px solid var(--line)" },
  "&.cm-focused > .cm-scroller > .cm-selectionLayer .cm-selectionBackground, .cm-selectionBackground": { backgroundColor: "var(--pick)" },
});

export function TextEditor({ value, onChange, problems }: { value: string; onChange: (s: string) => void; problems: Problem[] }) {
  const box = useRef<HTMLDivElement>(null);
  const view = useRef<EditorView>(null);
  const report = useRef(onChange);
  report.current = onChange;
  useEffect(() => {
    const v = new EditorView({
      parent: box.current!,
      state: EditorState.create({ doc: value, extensions: [basicSetup, language, colors, look, EditorView.contentAttributes.of({ "aria-label": "Rules as text" }),
        EditorView.updateListener.of((u) => { if (u.docChanged) report.current(u.state.doc.toString()); })] }),
    });
    view.current = v;
    return () => v.destroy();
    // The editor is made once. The next effect brings in changes from outside.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);
  useEffect(() => {
    const v = view.current!;
    if (v.state.doc.toString() !== value) v.dispatch({ changes: { from: 0, to: v.state.doc.length, insert: value } });
  }, [value]);
  useEffect(() => {
    const v = view.current!, doc = v.state.doc;
    v.dispatch(setDiagnostics(v.state, problems.map((p) => {
      const line = doc.line(Math.min(Math.max(p.line, 1), doc.lines));
      const from = Math.min(line.from + Math.max(p.col - 1, 0), line.to);
      return { from, to: Math.min(from + 1, doc.length), severity: "error" as const, message: p.message };
    })));
  }, [problems]);
  return <div className="text" ref={box} />;
}
