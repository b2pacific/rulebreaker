# Results

Measured on 26 December 2026 on an Apple laptop with 12 cores, with Z3 5.5.0.
Run it yourself with `make bench`.

## Planted flaws

Each case is a small rule set from one of nine families, with random numbers, in
one of three domains. Whether it has a flaw follows from the numbers, by
arithmetic that is written next to each family in [`bench/main.go`](../bench/main.go).
The solver has no part in that. Half of the cases are sound.

For comparison, a random tester gets two seconds for each case. It is not a weak
one: it takes its amounts and pauses from the numbers in the rules.

| Kind of flaw | Flaws found | By random tests | False alarms | Sound cases proved |
|---|---|---|---|---|
| count over time | 15 of 15 | 12 of 15 | 0 of 15 | 10 of 15 |
| sum over time | 15 of 15 | 14 of 15 | 0 of 15 | 14 of 15 |
| layers of limits | 15 of 15 | 11 of 15 | 0 of 15 | 9 of 15 |
| wrong group | 15 of 15 | 15 of 15 | 0 of 15 | 15 of 15 |
| split into small parts | 15 of 15 | 15 of 15 | 0 of 15 | 15 of 15 |
| first event only | 15 of 15 | 15 of 15 | 0 of 15 | 15 of 15 |
| rule that never applies | 15 of 15 | – | 0 of 15 | 15 of 15 |
| rule without effect | 15 of 15 | – | 0 of 15 | 15 of 15 |
| change of a version | 15 of 15 | 15 of 15 | 0 of 15 | 15 of 15 |
| **All** | 135 of 135 | 97 of 105 | 0 of 135 | 123 of 135 |

Time for all checks of one case: median 77ms, 95% within 1.006s, slowest 10.221s.

What this says, and what it does not:

- Random tests do well on small rule sets. They miss flaws that need many events
  at the right times, and they can never say that there is no flaw.
- 12 sound cases were not proved. For them the check says that it found nothing,
  and how far it searched. That is right, but weaker.
- I wrote both the families and the check, so the cases are of kinds that I
  thought of. Finding all of them does not mean that all flaws in real rules are
  found.

## Size

Rules of four kinds on one event, with two promises:

| Rules | Time to check | Results | Decisions per second (one core) |
|---|---|---|---|
| 5 | 20 s | 7, of which 1 without an answer | 267,600 |
| 20 | 20 s | 22, of which 2 without an answer | 88,000 |
| 50 | 21 s | 52, of which 4 without an answer | 32,600 |
| 100 | 41 s | 102, of which 7 without an answer | 21,100 |
| 200 | 39 s | 202, of which 6 without an answer | 8,000 |

"Without an answer" means neither a proof nor an example within the 20 seconds
that each check has. These few set the total time. The others are much faster.

Over HTTP with Postgres on the same computer, one project took 1,860 events per
second from 16 connections, with 99% of them answered within 21 ms. Events of a
project are stored one after the other, so the database sets this limit.

## The helper

I asked qwen3:14b on the same laptop to close the loophole in the login example.
At first it deleted the promise, and the check was content. Since then a repair
that changes a promise is refused by the program. With that it added a daily
limit, which is proved, in two rounds and 48 seconds.

Asked for a new rule in the payments example, the same model gave no answer
within the 100 seconds I waited.

Claude Opus 5.6, through Claude Code, got one request for each example:

| Request | Rounds | Time | Promises that can be broken afterwards |
|---|---|---|---|
| login: close the loophole | 1 | 8 s | none found |
| sensors: a new rule for vibration | 2 | 29 s | none found |
| payments: a new rule for many merchants | 2 | 16 s | none found |

In the last two it also closed the loophole that the example already had, which
the request did not mention, and said so. These are single tries, not a
measurement. The direct connection to the Claude API has not been tried.

## Solver versions

The tests pass with Z3 4.13.3, 4.15.4 and 5.5.0. With 4.8.12, which Ubuntu 24.04
has, some checks run out of time.
