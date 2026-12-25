# The rule language

A set of rules is one text. It says which events arrive, which outcomes exist,
and which rules connect them. Comments start with `#`.

```
event login {
  user    text
  country text optional
  success bool
  risk    number 0..100
}

outcome lock "Lock the account"
outcome review
outcome allow excludes lock, review

list risky = ["XX", "YY"]

rule lockout on login "Too many failed logins"
  when count(login by user where not success, 10m) >= 5
  then lock

never guessing on login "Nobody gets more than 20 wrong tries an hour"
  when count(login by user where not success and not got lock, 1h) > 20
```

## Events

`event name { field type ... }`. The types are `text`, `bool` and `number`.
A number can have a range (`0..100`) and be `whole`. Without a range it lies
between -1000000000 and 1000000000. Numbers have up to four decimal places and
are exact. A field that can be missing is `optional`.

Say what the ranges really are. An event outside them is refused, and the
search for loopholes tries everything that the ranges allow.

## Outcomes

`outcome name(field type, ...) excludes other, ... "note"`. The fields and all
that follows are optional, as in `outcome discount(percent number 0..50)`.

**Order matters: the outcome that is declared first is the strongest.** If
rules give two outcomes that exclude each other, the stronger one wins.
Outcomes that do not exclude each other are all given.

## Rules

`rule name on event "note" when condition then outcome(values)`.

All rules on the event are tried, not only the first. If several give the same
outcome, the first one in the text sets its values.

Conditions use `and`, `or`, `not`, `=`, `!=`, `<`, `<=`, `>`, `>=`,
`x in ["a", "b"]`, `x in risky`, `x not in risky`, `+`, `-`, `*`, `/`, and:

| | |
|---|---|
| `hour()` | hour of the day, 0 to 23, in UTC |
| `weekday()` | 1 is Monday, 7 is Sunday, in UTC |
| `has(field)` | the optional field is there |
| `contains(text, "part")` | |
| `starts_with(text, "part")` | |

A comparison with a missing value is false, whatever it asks.

## Looking at the past

`count(login by user where not success, 10m)` counts events of one kind in the
last ten minutes that have the same `user` as the current event and meet the
condition.

- The functions are `count`, `sum`, `avg`, `min`, `max` and `distinct` (how
  many different values). All but `count` need a field: `sum(order.total by
  user, 1d)`.
- The time is written as `30s`, `10m`, `24h` or `7d`.
- **The current event is included** if it is of that kind and meets the
  condition. So `count(login by user, 1h) >= 5` holds for the fifth login.
- `by` and `where` are optional. `by a, b` groups by both fields. The fields
  after `by` must exist in the current event too.
- Inside `where`, `got lock` holds for events that got that outcome. In a rule
  the current event has no outcome yet, so there `not got lock` holds for it.
- The name of an outcome works too: `count(lock by user, 1h)` counts the events
  that got it, and `sum(discount.percent by user, 1d)` adds up its values.
- An empty `count`, `sum` or `distinct` is 0. An empty `avg`, `min` or `max` is
  missing.

## Tables

A table is a short way to write many similar rules. The first row that matches
decides.

```
table shipping on order
  when total, country then discount
  | >= 100 | any             | 10 |
  | 50..99 | in ["DE", "FR"] | 5  |
```

There is a column for each value after `when`. A cell is a value, a comparison,
`a..b` (both ends included), `in [...]` or `any`. The last column has the values
of the outcome. It is left out if the outcome has none.

## Promises

Promises do not decide anything. They say what must be true, and the search for
loopholes tries to break them.

- `never name on event "note" when condition`: the condition must not hold for
  any event, after it has got its outcomes. Here `got` also knows the outcomes
  of the current event.
- `most name on event of value`: finds the largest value that is possible, such
  as `most exposure on pay of sum(pay.amount by card where not got block, 1d)`.

A promise about a limit usually has to leave out events that the rules
stopped: `not got block`.
