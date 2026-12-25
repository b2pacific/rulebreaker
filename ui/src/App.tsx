import { useCallback, useEffect, useState, type FormEvent } from "react";
import { api, ApiError, token } from "./api";
import { DesignPage } from "./Design";
import { useDocument } from "./document";
import { useCheck } from "./Findings";
import { HelperDialog } from "./Helper";
import { LivePage } from "./Live";
import { TestPage } from "./Test";
import type { Info, Project, RuleEvent, Version } from "./types";
import { VersionsPage } from "./Versions";

const templates: [string, string, string][] = [
  ["login", "Login security", "Stop people who guess passwords"], ["sensors", "Machines", "Shut down before damage, call someone in time"],
  ["payments", "Card payments", "Limit what a stolen card can cost"], ["", "Your own data", "Begin with an empty page"],
];

function SignIn({ onDone }: { onDone: () => void }) {
  const [t, setT] = useState("");
  return <main className="home"><h1>rulebreaker</h1><form className="card" onSubmit={(e) => { e.preventDefault(); token.set(t.trim()); onDone(); }}><label>Your token <input type="password" autoFocus value={t} onChange={(e) => setT(e.target.value)} /></label> <button className="primary">Sign in</button>{token.get() && <p className="problem">This token is not known.</p>}</form></main>;
}

function Home({ onOpen }: { onOpen: (id: string) => void }) {
  const [projects, setProjects] = useState<Project[] | null>(null);
  const [error, setError] = useState("");
  const [template, setTemplate] = useState("login");
  const [name, setName] = useState("");
  useEffect(() => { api<Project[]>("GET", "projects").then(setProjects, (e: Error) => setError(e.message)); }, []);
  const create = async (e: FormEvent) => {
    e.preventDefault();
    const title = name.trim() || templates.find(([t]) => t === template)![1];
    const base = title.toLowerCase().normalize("NFKD").replace(/[^a-z0-9]+/g, "-").replace(/^-+|-+$/g, "").slice(0, 32) || "project";
    let id = base;
    for (let i = 2; projects?.some((p) => p.id === id); i++) id = `${base}-${i}`;
    try {
      const sources = await api<Record<string, string>>("GET", "examples");
      await api("POST", "projects", { id, name: title });
      localStorage.setItem(`rulebreaker.draft.${id}`, sources[template] ?? "");
      onOpen(id);
    } catch (x) { setError((x as Error).message); }
  };
  return (
    <main className="home">
      <h1>Write rules on any data.<br />See how they can be broken before you go live.</h1>
      {error && <p className="problem">{error}</p>}
      {!!projects?.length && <section><h2>Your projects</h2><div className="cards">{projects.map((p) => <button key={p.id} className="card" onClick={() => onOpen(p.id)}><b>{p.name}</b><small>{p.live ? `version ${p.live} is live` : "nothing live yet"}</small></button>)}</div></section>}
      <form onSubmit={(e) => void create(e)}><h2>New project</h2>
        <div className="cards">{templates.map(([t, title, what]) => <label key={t} className={`card ${t === template ? "on" : ""}`}><input type="radio" name="template" checked={t === template} onChange={() => setTemplate(t)} /><b>{title}</b><small>{what}</small></label>)}</div>
        <div className="more"><input aria-label="Name" placeholder={templates.find(([t]) => t === template)![1]} value={name} onChange={(e) => setName(e.target.value)} /><button className="primary">Create</button></div>
      </form>
    </main>
  );
}

type Tab = "design" | "test" | "live" | "versions";
const tabs: [Tab, string][] = [["design", "Design"], ["test", "Test"], ["live", "Live"], ["versions", "Versions"]];

function Workspace({ project, versions, info, reload, onHome }: { project: Project; versions: Version[]; info: Info; reload: () => Promise<void>; onHome: () => void }) {
  const [tab, setTab] = useState<Tab>("design");
  const newest = versions[0];
  const doc = useDocument(`rulebreaker.draft.${project.id}`, newest?.source ?? "");
  const check = useCheck(doc, info.solver);
  const [events, setEvents] = useState<RuleEvent[]>([]);
  const [request, setRequest] = useState<{ source: string; text: string; lock: boolean } | null>(null);
  const [note, setNote] = useState("");
  const [error, setError] = useState("");
  const live = versions.find((v) => v.number === project.live);
  const saved = newest?.source === doc.source;
  const save = async (e: FormEvent) => {
    e.preventDefault();
    try {
      await api("POST", `projects/${project.id}/versions`, { source: doc.source, note });
      localStorage.removeItem(`rulebreaker.draft.${project.id}`);
      setNote(""); setError("");
      await reload();
      setTab("versions");
    } catch (x) { setError((x as Error).message); }
  };
  const file = doc.parsed?.file;
  return (
    <>
      <header className="top">
        <button className="brand" onClick={onHome}><img src="/icon.svg" alt="" width="22" height="22" /> rulebreaker</button><span className="project">{project.name}</span>
        <div className="tabs" role="tablist">{tabs.map(([t, name]) => <button key={t} role="tab" aria-selected={tab === t} onClick={() => setTab(t)}>{name}</button>)}</div>
        <form className="save" onSubmit={(e) => void save(e)}>
          {error && <span className="problem">{error}</span>}
          {saved ? <small className="hint">Saved as version {newest.number}</small> : <><input aria-label="What did you change?" placeholder="What did you change?" value={note} onChange={(e) => setNote(e.target.value)} /><button className="primary" disabled={!doc.fresh || !!doc.parsed!.problems.length || !doc.source.trim()}>Save version</button></>}
        </form>
      </header>
      {tab === "design" && <DesignPage doc={doc} check={check} info={info} onTry={(r) => { setEvents((r.trace ?? []).map((s) => s.event)); setTab("test"); }} onAsk={(text, lock) => setRequest({ source: doc.source, text, lock })} />}
      {tab === "test" && (file && !doc.parsed!.problems.length ? <TestPage project={project.id} source={doc.source} file={file} live={live} start={events} /> : <p className="page problem">The draft has mistakes. Correct them under “Design” first.</p>)}
      {tab === "live" && <LivePage project={project} live={live} reload={() => void reload()} />}
      {tab === "versions" && <VersionsPage project={project} versions={versions} info={info} reload={reload} onOpen={(v) => { doc.setSource(v.source); setTab("design"); }} />}
      {request && <HelperDialog source={request.source} request={request.text} lock={request.lock} model={info.model} order={file?.outcomes.map((o) => o.name) ?? []} onAccept={doc.setSource} onClose={() => setRequest(null)} />}
    </>
  );
}

const path = () => /^\/p\/([a-z0-9-]+)$/.exec(location.pathname)?.[1] ?? "";

export function App() {
  const [info, setInfo] = useState<Info | null>(null);
  const [id, setId] = useState(path);
  const [data, setData] = useState<{ project: Project; versions: Version[] } | null>(null);
  const [error, setError] = useState("");
  const [locked, setLocked] = useState(false);
  const fail = useCallback((e: Error) => { if (e instanceof ApiError && e.status === 401) setLocked(true); else setError(e.message); }, []);
  const hello = useCallback(() => { setLocked(false); api<Info>("GET", "info").then(setInfo, fail); }, [fail]);
  useEffect(hello, [hello]);
  useEffect(() => { const f = () => setId(path()); addEventListener("popstate", f); return () => removeEventListener("popstate", f); }, []);
  const open = (next: string) => { history.pushState(null, "", next ? `/p/${next}` : "/"); setId(next); };
  const reload = useCallback(async () => {
    const [project, versions] = await Promise.all([api<Project>("GET", `projects/${id}`), api<Version[]>("GET", `projects/${id}/versions`)]);
    setData({ project, versions });
  }, [id]);
  useEffect(() => { setData(null); setError(""); if (id && info) reload().catch(fail); }, [id, info, reload, fail]);

  if (locked) return <SignIn onDone={hello} />;
  if (error) return <main className="home"><p className="problem">{error}</p><button onClick={() => { setError(""); open(""); hello(); }}>Back to the start</button></main>;
  if (!info) return <p className="working">Loading…</p>;
  if (!id) return <Home onOpen={open} />;
  if (!data || data.project.id !== id) return <p className="working">Loading…</p>;
  return <Workspace key={id} project={data.project} versions={data.versions} info={info} reload={reload} onHome={() => open("")} />;
}
