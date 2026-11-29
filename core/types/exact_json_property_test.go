package types

import (
	"encoding/json"
	"strconv"
	"strings"
	"testing"

	"pgregory.net/rapid"
)

// numberCase is one exact decimal value denoted twice: digits scaled by
// 10^exponent, with shift naming where spelling B places the decimal point.
type numberCase struct {
	digits   string
	exponent int
	shift    int
}

var digitsGen = rapid.Custom(func(t *rapid.T) string {
	if rapid.IntRange(0, 9).Draw(t, "zero pick") == 0 {
		return "0"
	}
	n := rapid.IntRange(1, 30).Draw(t, "digit count")
	runes := make([]rune, n)
	for i := range runes {
		first := 0
		if i == 0 {
			first = 1
		}
		runes[i] = rune('0' + rapid.IntRange(first, 9).Draw(t, "digit"))
	}
	return string(runes)
})

var numberCaseGen = rapid.Custom(func(t *rapid.T) numberCase {
	d := digitsGen.Draw(t, "digits")
	return numberCase{
		digits:   d,
		exponent: rapid.IntRange(-40, 40).Draw(t, "exponent"),
		shift:    rapid.IntRange(0, len(d)).Draw(t, "point shift"),
	}
})

// spellingA writes the digits as one integer followed by the exponent, so
// the literal denotes digits * 10^exponent.
func spellingA(c numberCase) string {
	return c.digits + "e" + strconv.Itoa(c.exponent)
}

// spellingB places the decimal point after shift digits of the digits and
// compensates the exponent, so it denotes the same value as spellingA.
// Both endpoint placements stay valid JSON: a point before the digits gets
// a leading 0., a point after the last digit drops the point entirely.
func spellingB(c numberCase) string {
	shift := c.shift
	if shift == len(c.digits) {
		return spellingA(c)
	}
	mantissa := "0." + c.digits
	if shift != 0 {
		mantissa = c.digits[:shift] + "." + c.digits[shift:]
	}
	return mantissa + "e" + strconv.Itoa(c.exponent+len(c.digits)-shift)
}

// expectedCanonicalDigits expands digits * 10^exponent by placing the
// decimal point at len(digits)+exponent digits, stripping trailing fraction
// zeros and dropping an empty fraction, computed by string arithmetic
// without big.Rat.
func expectedCanonicalDigits(digits string, exponent int) string {
	if digits == "0" {
		return "0"
	}
	point := len(digits) + exponent
	switch {
	case point <= 0:
		frac := strings.TrimRight(strings.Repeat("0", -point)+digits, "0")
		return "0." + frac
	case point >= len(digits):
		return digits + strings.Repeat("0", point-len(digits))
	default:
		frac := strings.TrimRight(digits[point:], "0")
		if frac == "" {
			return digits[:point]
		}
		return digits[:point] + "." + frac
	}
}

// Both spellings denote one value, so the exact canonical form must not
// depend on where the literal places its decimal point or its exponent.
func TestCanonicalJSONValueCanonicalFormProperty(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		c := numberCaseGen.Draw(t, "number case")
		a, err := CanonicalJSONValue(json.RawMessage(`{"n":` + spellingA(c) + `}`))
		if err != nil {
			t.Fatalf("canonicalize %s: %v", spellingA(c), err)
		}
		b, err := CanonicalJSONValue(json.RawMessage(`{"n":` + spellingB(c) + `}`))
		if err != nil {
			t.Fatalf("canonicalize %s: %v", spellingB(c), err)
		}
		if string(a) != string(b) {
			t.Fatalf("spellings %s and %s diverged: %s vs %s", spellingA(c), spellingB(c), a, b)
		}
		xLast, err := CanonicalJSONValue(json.RawMessage(`{"x":1,"n":` + spellingA(c) + `}`))
		if err != nil {
			t.Fatalf("canonicalize with x last: %v", err)
		}
		xMiddle, err := CanonicalJSONValue(json.RawMessage(`{"n":` + spellingB(c) + `,"x":1}`))
		if err != nil {
			t.Fatalf("canonicalize with x first: %v", err)
		}
		if string(xLast) != string(xMiddle) {
			t.Fatalf("member order changed the canonical number: %s vs %s", xLast, xMiddle)
		}
		again, err := CanonicalJSONValue(a)
		if err != nil {
			t.Fatalf("canonicalize %s again: %v", a, err)
		}
		if string(again) != string(a) {
			t.Fatalf("canonical form %s is not a fixed point: %s", a, again)
		}
		want := `{"n":` + expectedCanonicalDigits(c.digits, c.exponent) + `}`
		if string(a) != want {
			t.Fatalf("canonical form of %s = %s, want %s", spellingA(c), a, want)
		}
	})
}
