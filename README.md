# rulebreaker

Write rules on any data, and see how they can be broken before you go live.

You describe the events that your system has: logins, sensor readings, payments,
orders. You build rules on them in the browser, without code. And you write down
what must never happen. rulebreaker then **searches for a sequence of events that
gets past your rules**, and shows it to you step by step.

![The editor, with a loophole on the right](docs/images/design.png)

Here a rule sends the first payment of a card to a person if it is large. The
search found the way around it: pay 99 first, and the large payment is no longer
the first one.

## Try it

You need Go 1.27, Node 26 and [Z3](https://github.com/Z3Prover/z3) 4.13 or newer
(`brew install z3`).

```
make run        # then open http://127.0.0.1:8088
```

Or with Docker, which brings Postgres and Z3 along: `docker compose up --build`.

Without a database everything is lost when the program ends. Set `DATABASE_URL`
to a Postgres to keep it.

## What it does

**Build rules by hand.** Sentences to click together, decision tables, a map on
which you draw lines from events to outcomes, or plain text. All of them edit the
same rules, and comments in the text survive.

```
rule guessing on login "Many wrong passwords for one account"
  when count(login by user where not success, 10m) >= 5
  then lock

never patient_guessing on login "Nobody gets more than 10 wrong tries a day"
  when count(login by user where not success and not got lock, 1d) > 10
```

[The whole language](docs/language.md) fits on one page. To begin with your own
data, paste a sample of it as JSON.

**Find out how they break.** After each change the check looks for

- ways to break a promise (`never`), with the events that do it,
- the most that can get through (`most`), such as what a stolen card can cost in a day,
- rules that never apply, or that never change a decision,
- rules that contradict each other, and cases that a table leaves out,
- events that a new version decides differently from the live one.

If it can, it proves the answer for any number of events. If not, it says how far
it searched. Every example is replayed in the real engine before you see it.

**Go live with care.** Versions, approval by a second person, a test on past
events, a silent run next to the live version, and one click back. Each decision
says which rule made it and with which values.

**Ask for a change in plain words.** Start with `--model` and a language model
writes or repairs rules. Its answer has to pass the same check, it cannot weaken a
promise to make a problem go away, and you decide whether to take it. Models never
decide events. It works with a local model through Ollama
(`ollama:qwen3:14b`), with the Claude API (`anthropic:claude-opus-5-6`) or with
Claude Code (`claude-code`).

## How well does it work?

On 270 generated rule sets, whose right answers follow from arithmetic:

| | rulebreaker | random tests, 2 s each |
|---|---|---|
| Planted flaws found | 135 of 135 | 97 of 105 (30 are of a kind they cannot show) |
| False alarms | 0 of 135 | 0 |
| Sound cases proved for any number of events | 123 of 135 | none |

Half of the cases took less than 80 ms. These rule sets are small and I made
them, so do not expect the same of yours. [The details, and what gets
slow](docs/results.md).

## Use it from your system

```
curl http://127.0.0.1:8088/api/projects/PROJECT/events \
  -d '{"id":"a1","type":"login","fields":{"user":"ann","ip":"1.2.3.4","country":"DE","success":false}}'
```

The answer has the outcomes and the reasons. Sending the same `id` again returns
the first answer and counts once. Outcomes can also go to a webhook, which is
signed and tried again when it fails, and events can come from Kafka.

In CI, `rulebreaker check FILE` fails if a promise can be broken or
could not be checked, and `rulebreaker compare OLD NEW` shows what a change does.

| Setting | |
|---|---|
| `DATABASE_URL` | Postgres |
| `RULEBREAKER_TOKENS` | who may connect: `ann:long-secret,bob:other-secret`. With two or more people, nobody can approve their own version. Without it, only this computer can connect. |
| `KAFKA_BROKERS` | read events from `rulebreaker.events`, write decisions to `rulebreaker.decisions` |

`rulebreaker serve -h` lists the rest.

## Limits

- "No way found" is not a proof unless it says **proved**. The search tries
  sequences of up to 25 events, for 20 seconds per check. Both can be changed.
- Promises are only as good as what you write. The check does not guess what you
  want, and it knows nothing about events that you do not describe.
- Multiplying two fields and other rare forms work in rules but are not checked.
  The result says so.
- One process decides for all projects, as the counts are in its memory. It
  survives restarts, but a second one on the same database is refused.
- Anyone with a token can see and change all projects.

[How it works](docs/design.md) · [Apache 2.0](LICENSE)
