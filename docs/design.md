# How it works

```
text ──parse──> program ──> engine ──> decisions ──> store, webhook, Kafka
                   │           ▲
                   └─> probe ──┘ every example is replayed here
                         │
                         Z3
```

| Package | |
|---|---|
| `internal/lang` | parser, type checker, printer |
| `internal/engine` | decides events, keeps counts and sums over time |
| `internal/probe` | turns rules into questions for Z3 |
| `internal/service` | versions, approval, silent runs, tests on past events, webhooks |
| `internal/store` | in memory, or Postgres |
| `internal/assist` | proposals by a language model |
| `internal/server`, `internal/kafka`, `ui` | the ways in |

## The engine

Each `count(... by user, 10m)` keeps the events of each user in a window, with
its count and sum up to date, so reading it does not go through the events.
Aggregates that are written the same way share one window. Numbers are whole
multiples of 0.0001, never floating point, because the solver has to get exactly
the same results.

The current event counts in its own rules, but has no outcome yet. Promises are
looked at after the decision. Time never goes back: a late event counts as if it
came now, and its decision says that it was late.

The event and its decision are stored before the answer is sent. If storing
fails, the counts are built again from what is stored. After a restart they are
built from the stored events **with the outcomes they got at the time**, not by
deciding them again.

## The search

For a search, the solver gets a sequence of up to *n* events whose times and
fields are unknown, all rules written out for each of them, and the question:
can the last one break the promise? It starts with one event and tries longer
sequences, among them lengths that are numbers in the rules, as a limit of five
often needs five or six events. An answer is replayed in the engine, events that
are not needed are left out, and the pauses are made simple.

If the engine did not agree with an answer, the check would say so instead of
showing it.

## The proof

A search ends at some length. So before it, the check tries to prove that there
is nothing to find. It looks at **one** event after an unknown past. About the
past it assumes only what is always true, for example:

- a longer window has at least as many events as a shorter one,
- a condition more, or a group more, cannot make a count larger,
- a sum lies between the count times the smallest and the largest value.

If even this loose description does not allow a broken promise, no sequence does.
For a limit such as `count(...) > 10` it also uses induction: if this is the
first event that breaks the promise, then the one before it in the group did not,
and since then events can only have left the window. That is not true of a sum
with negative numbers, so it is not used there.

If two versions have the same past and decide any next event in the same way,
they always do. This is how "decides the same" is proved.

## How it is tested

Two programs that must agree, the engine and the formulas for the solver, are the
main risk. So:

- the engine is compared with a second, slow one that works everything out from
  the full history, on random sequences with late events and restarts;
- the formulas get random sequences without unknowns, and the solver must find no
  difference from the engine;
- what is proved for random rules is attacked with random sequences;
- both stores pass the same tests, and the editor is tested in a browser.

## Safety

Without tokens the server listens on this computer only, checks the host name,
and refuses requests from other sites. Webhooks cannot reach addresses inside the
network unless `--private-webhooks` is set. The helper has no tools: it returns
text, which is read as rules and shown as a change.
