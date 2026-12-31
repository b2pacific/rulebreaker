CREATE TABLE IF NOT EXISTS projects (
  id      text PRIMARY KEY,
  name    text NOT NULL,
  created timestamptz NOT NULL,
  live    int NOT NULL DEFAULT 0,
  silent  int NOT NULL DEFAULT 0,
  webhook text NOT NULL DEFAULT '',
  secret  text NOT NULL DEFAULT ''
);
CREATE TABLE IF NOT EXISTS versions (
  project  text NOT NULL REFERENCES projects,
  number   int NOT NULL,
  source   text NOT NULL,
  note     text NOT NULL,
  author   text NOT NULL,
  created  timestamptz NOT NULL,
  approver text NOT NULL DEFAULT '',
  approved timestamptz,
  PRIMARY KEY (project, number)
);
CREATE TABLE IF NOT EXISTS events (
  seq      bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  project  text NOT NULL REFERENCES projects,
  id       text,
  at       timestamptz NOT NULL,
  body     jsonb NOT NULL,
  version  int NOT NULL,
  decision jsonb NOT NULL,
  silent   int NOT NULL DEFAULT 0,
  watched  jsonb,
  outcomes text[] NOT NULL DEFAULT '{}',
  UNIQUE (project, id)
);
CREATE INDEX IF NOT EXISTS events_by_time ON events (project, at, seq);
CREATE INDEX IF NOT EXISTS events_by_seq ON events (project, seq);
CREATE TABLE IF NOT EXISTS messages (
  id       bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  project  text NOT NULL REFERENCES projects,
  body     jsonb NOT NULL,
  attempts int NOT NULL DEFAULT 0,
  due      timestamptz NOT NULL DEFAULT '-infinity'
);
DROP INDEX IF EXISTS messages_due;
CREATE INDEX IF NOT EXISTS messages_by_project ON messages (project, due, id);
CREATE TABLE IF NOT EXISTS log (
  seq     bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  project text NOT NULL REFERENCES projects,
  at      timestamptz NOT NULL,
  who     text NOT NULL,
  what    text NOT NULL
);
CREATE INDEX IF NOT EXISTS log_by_project ON log (project, seq);
