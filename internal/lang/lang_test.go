package lang

import (
	"encoding/json"
	"math/big"
	"strings"
	"testing"
)

const sample = `# Logins.
event login {
  user text
  country text optional
  success bool
  risk number 0..100
}
event order {
  user text
  total number 0..100000
  items number 1..50 whole
}
outcome lock "Lock the account"
outcome allow excludes lock
outcome discount(percent number 0..100)
list risky = ["XX", "Y\"Y"]

# Kept: this comment is not part of the rule.
rule lockout on login "Many failed logins"
  when count(login by user where not success, 10m) >= 5
   and (country in risky or risk > 80)
  then lock
rule loyal on order
  when count(order by user, 30d) >= 3 and not (total < 10) and country_ok(total)
  then discount(10)
`

func good() string { return strings.Replace(sample, " and country_ok(total)", "", 1) }

const rest = `
table tiers on order
  when total, items then discount
  | >= 1000 | any   | 10     |
  | 100..999 | > 5  | 5 + 1  |
never guessing on login
  when count(login by user where not success and not got lock, 1h) > 20 and count(lock by user, 1h) = 0
most given on order of sum(discount.percent by user, 1d)
`

func TestLoadAndPrint(t *testing.T) {
	p, err := Load(good() + rest)
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Rules) != 4 || p.Rules[3].Name != "tiers#2" || p.Rules[3].When.String() != "total >= 100 and total <= 999 and items > 5" {
		t.Fatalf("rules = %v", p.Rules)
	}
	if got := p.Source[p.File.Rules[0].Span.Start:p.File.Rules[0].Span.End]; got != p.File.Rules[0].String() {
		t.Errorf("the rule prints as\n%s\nbut was\n%s", p.File.Rules[0], got)
	}
	// Printing and reading again must not change the meaning, also after the
	// trip through JSON that an editor makes.
	print := func(f *File) string {
		var b strings.Builder
		for _, d := range f.Events {
			b.WriteString(d.String() + "\n")
		}
		for _, d := range f.Outcomes {
			b.WriteString(d.String() + "\n")
		}
		for _, d := range f.Lists {
			b.WriteString(d.String() + "\n")
		}
		for _, d := range f.Rules {
			b.WriteString(d.String() + "\n")
		}
		for _, d := range f.Tables {
			b.WriteString(d.String() + "\n")
		}
		for _, d := range f.Promises {
			b.WriteString(d.String() + "\n")
		}
		return b.String()
	}
	once := print(p.File)
	data, err := json.Marshal(p.File)
	if err != nil {
		t.Fatal(err)
	}
	var f File
	if err := json.Unmarshal(data, &f); err != nil {
		t.Fatal(err)
	}
	if twice := print(&f); twice != once {
		t.Errorf("JSON changed the text:\n%s", twice)
	}
	again, err := Load(once)
	if err != nil {
		t.Fatalf("%v\n%s", err, once)
	}
	if twice := print(again.File); twice != once {
		t.Errorf("printing is not stable:\n%s\n---\n%s", once, twice)
	}
}

func TestPrecedence(t *testing.T) {
	for _, s := range []string{
		"a or b and c", "(a or b) and c", "not a = b", "(not a) = b", "x - (y - z)", "x - y - z", "x * (y + z)", "-(x + y)", "a not in [1, 2]",
		"not (a and b)", "(a and b) and c", "-5 + x", "a = (b = c)",
	} {
		toks, err := lex(s)
		if err != nil {
			t.Fatal(err)
		}
		if got := (&parser{src: s, toks: toks}).expr().String(); got != s {
			t.Errorf("%s became %s", s, got)
		}
	}
}

func TestMistakes(t *testing.T) {
	head := good()
	for src, want := range map[string]string{
		sample: "there is no function country_ok",
		head + "rule x on login\n when usr = \"a\" then lock":                   "login has no field usr; did you mean user?",
		head + "rule x on login\n when user = 5 then lock":                      "never equal",
		head + "rule x on login when risk then lock":                            "risk is a number, but a bool is needed",
		head + "rule x on login when success then lock(1)":                      "lock takes 0 values, not 1",
		head + "rule x on login when success then ban":                          "there is no outcome ban",
		head + "rule x on logins when true then lock":                           "there is no event logins",
		head + "rule x on login when got lock then lock":                        "belongs in the where",
		head + "rule x on login when count(login by total, 1h) > 1 then lock":   "needs a field total in login",
		head + "rule x on login when count(login.risk, 1h) > 1 then lock":       "distinct(login.risk",
		head + "rule x on login when sum(login.user, 1h) > 1 then lock":         "sum needs a number",
		head + "rule x on login when count(login, 0m) > 1 then lock":            "whole number",
		head + "rule x on login when count(login) > 1 then lock":                "a time such as 10m",
		head + "rule x on login when user in [\"a\", 1] then lock":              "cannot mix",
		head + "rule lockout on login when true then lock":                      "used twice",
		head + "table x on order when total then discount":                      "has no rows",
		head + "table x on order when total then discount\n | >= 1 | 1 |\n | 2": "after the cell",
		"event a { b nmber }":                "must be number, text or bool",
		"event a { b number 5..1 }":          "is empty",
		"rule when":                          "a name for the rule",
		"hello":                              "expected one of event",
		"list a = [\"x]":                     "no closing quote",
		"event a { b number 0.00001..1 }":    "decimal places",
		"event a {\n b text\n b text\n}":     "two fields called b",
		"event a { b text }\noutcome o(x €)": "unexpected",
	} {
		if _, err := Load(src); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s\ngot  %v\nwant %s", src[max(0, len(src)-90):], err, want)
		}
	}
	_, err := Load("event a { b txt }\nevent c { d text }\nrule r on c when d > 1 then x\n")
	if ps := err.(Problems); len(ps) != 3 || ps[0].Line != 1 || ps[2].Line != 3 { //nolint:errorlint // Load promises the type
		t.Errorf("want one mistake in line 1 and two in line 3: %v", err)
	}
}

func TestNum(t *testing.T) {
	for in, want := range map[string]string{"1.50": "1.5", "-0.0001": "-0.0001", "007": "7", "1000000000000": "1000000000000"} {
		if n, err := ParseNum(in); err != nil || n.String() != want {
			t.Errorf("%s = %v, %v", in, n, err)
		}
	}
	for _, in := range []string{"", "-", "1e5", "1.23456", "1000000000001", ".5", "+1", "--1", "99999999999999999999999"} {
		if n, err := ParseNum(in); err == nil {
			t.Errorf("%q was read as %s", in, n)
		}
	}
}

func FuzzMulDiv(f *testing.F) {
	f.Add(int64(-7), int64(3), int64(2))
	f.Fuzz(func(t *testing.T, a, b, c int64) {
		if c == 0 || a == -a || b == -b || c == -c {
			return
		}
		q := new(big.Int).Mul(big.NewInt(a), big.NewInt(b))
		d := big.NewInt(c)
		if c < 0 { // big.Int.Div is Euclidean, which is the floor for c > 0
			q.Neg(q)
			d.Neg(d)
		}
		if q.Div(q, d); !q.IsInt64() {
			return
		}
		if got := mulDiv(a, b, c); int64(got) != q.Int64() && q.Int64() != -1<<63 {
			t.Errorf("%d*%d/%d = %d, want %s", a, b, c, got, q)
		}
	})
}

func FuzzLoad(f *testing.F) {
	f.Add(good() + rest)
	f.Add("event a { b text }\nrule r on a when b = \"x\" then")
	f.Fuzz(func(t *testing.T, src string) {
		p, err := Load(src)
		if err != nil {
			return
		}
		for _, r := range p.File.Rules {
			if r.String() == "" {
				t.Error("empty")
			}
		}
	})
}

func TestFormat(t *testing.T) {
	src := "# Top.\nevent a {b text c number}\n# Middle.\noutcome   o\nrule r on a when c>1 # Why.\n then o\nrule s on a when b=\"#\" then o # End."
	want := "# Top.\nevent a {\n  b text\n  c number\n}\n# Middle.\noutcome o\nrule r on a when c>1 # Why.\n then o\nrule s on a\n  when b = \"#\"\n  then o # End."
	p, err := Load(src)
	if err != nil {
		t.Fatal(err)
	}
	if got := Format(src, p.File); got != want {
		t.Errorf("got\n%s", got)
	}
}
