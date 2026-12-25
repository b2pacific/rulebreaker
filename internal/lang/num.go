package lang

import (
	"fmt"
	"math"
	"math/bits"
	"strconv"
	"strings"
)

// Num is a decimal number with four places. Sums are exact, which floating
// point cannot promise, so the engine and the solver always agree.
type Num int64

const (
	places = 4
	// One is the number 1.
	One Num = 10000
	// Largest is the biggest value that a field may hold.
	Largest = 1_000_000_000_000 * One
	// Usual bounds a field that declares no range.
	Usual = 1_000_000_000 * One
)

// ParseNum reads a decimal number such as -12.5.
func ParseNum(s string) (Num, error) {
	digits, neg := strings.CutPrefix(s, "-")
	whole, frac, _ := strings.Cut(digits, ".")
	if frac = strings.TrimRight(frac, "0"); len(frac) > places {
		return 0, fmt.Errorf("%s has more than %d decimal places", s, places)
	}
	v, err := strconv.ParseUint(whole+frac+strings.Repeat("0", places-len(frac)), 10, 63)
	if err != nil || whole == "" || Num(v) > Largest { // #nosec G115 -- 63 bits
		return 0, fmt.Errorf("%s is not a number between %s and %s", s, -Largest, Largest)
	}
	if neg {
		return -Num(v), nil // #nosec G115 -- 63 bits
	}
	return Num(v), nil // #nosec G115 -- 63 bits
}

func (n Num) String() string {
	sign, v := "", n
	if n < 0 {
		sign, v = "-", -n
	}
	s := fmt.Sprintf("%s%d", sign, v/One)
	if f := v % One; f != 0 {
		s += "." + strings.TrimRight(fmt.Sprintf("%0*d", places, f), "0")
	}
	return s
}

// MarshalJSON writes a plain JSON number.
func (n Num) MarshalJSON() ([]byte, error) { return []byte(n.String()), nil }

// UnmarshalJSON reads a plain JSON number without rounding.
func (n *Num) UnmarshalJSON(b []byte) (err error) {
	*n, err = ParseNum(string(b))
	return err
}

// Add stops at the ends of the range instead of wrapping around.
func (n Num) Add(m Num) Num {
	s := n + m
	if n > 0 && m > 0 && s < 0 {
		return math.MaxInt64
	}
	if n < 0 && m < 0 && s >= 0 {
		return -math.MaxInt64
	}
	return s
}

// Mul rounds down.
func (n Num) Mul(m Num) Num { return mulDiv(int64(n), int64(m), int64(One)) }

// Div rounds down. It is not defined for zero.
func (n Num) Div(m Num) (Num, bool) {
	if m == 0 {
		return 0, false
	}
	return mulDiv(int64(n), int64(One), int64(m)), true
}

func abs(x int64) uint64 {
	if x < 0 {
		return uint64(-x) // #nosec G115 -- negative
	}
	return uint64(x)
}

// mulDiv is floor(a*b/c) without overflow in between.
func mulDiv(a, b, c int64) Num {
	neg := (a < 0) != (b < 0) != (c < 0)
	hi, lo := bits.Mul64(abs(a), abs(b))
	if hi >= abs(c) {
		if neg {
			return -math.MaxInt64
		}
		return math.MaxInt64
	}
	q, r := bits.Div64(hi, lo, abs(c))
	if q > math.MaxInt64 {
		q, r = math.MaxInt64, 0
	}
	if !neg {
		return Num(q) // #nosec G115 -- checked
	}
	if r != 0 && q < math.MaxInt64 {
		q++
	}
	return -Num(q) // #nosec G115 -- checked
}
