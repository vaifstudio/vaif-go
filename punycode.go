package vaif

import (
	"math"
	"strings"
	"unicode/utf8"
)

// Punycode (RFC 3492) parameters for IDNA.
const (
	punycodeBase        = 36
	punycodeTMin        = 1
	punycodeTMax        = 26
	punycodeSkew        = 38
	punycodeDamp        = 700
	punycodeInitialBias = 72
	punycodeInitialN    = 128
)

// asciiHost returns host as a browser writes it in an Origin header: in
// lower case, with each label holding a character outside ASCII written as
// "xn--" followed by its punycode. It reports false for a host that is not
// UTF-8.
//
// As in net/http/cookiejar, no other IDNA (UTS 46) mapping is applied, such
// as Unicode normalization or width folding: a host written in a form a
// browser would map differently does not equal the browser's Origin, so the
// request is refused. Such a host can be written in its xn-- form.
func asciiHost(host string) (string, bool) {
	if !utf8.ValidString(host) {
		return "", false
	}
	labels := strings.Split(strings.ToLower(host), ".")
	for i, label := range labels {
		if isASCII(label) {
			continue
		}
		encoded, ok := punycode(label)
		if !ok {
			return "", false
		}
		labels[i] = "xn--" + encoded
	}
	return strings.Join(labels, "."), true
}

func isASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= utf8.RuneSelf {
			return false
		}
	}
	return true
}

// punycode encodes label as RFC 3492 section 6.3 describes, without the
// "xn--" prefix. It reports false when the encoding would overflow.
func punycode(label string) (string, bool) {
	input := []rune(label)
	var out strings.Builder
	for _, c := range input {
		if c < 0x80 {
			out.WriteRune(c)
		}
	}
	basic := out.Len()
	handled := basic
	if basic > 0 {
		out.WriteByte('-')
	}
	n, delta, bias := int64(punycodeInitialN), int64(0), int64(punycodeInitialBias)
	for handled < len(input) {
		m := int64(math.MaxInt64)
		for _, c := range input {
			if int64(c) >= n && int64(c) < m {
				m = int64(c)
			}
		}
		delta += (m - n) * int64(handled+1)
		if delta > math.MaxInt32 {
			return "", false
		}
		n = m
		for _, c := range input {
			if int64(c) < n {
				delta++
				if delta > math.MaxInt32 {
					return "", false
				}
			}
			if int64(c) != n {
				continue
			}
			q := delta
			for k := int64(punycodeBase); ; k += punycodeBase {
				t := k - bias
				if t < punycodeTMin {
					t = punycodeTMin
				} else if t > punycodeTMax {
					t = punycodeTMax
				}
				if q < t {
					break
				}
				out.WriteByte(punycodeDigit(t + (q-t)%(punycodeBase-t)))
				q = (q - t) / (punycodeBase - t)
			}
			out.WriteByte(punycodeDigit(q))
			bias = punycodeAdapt(delta, int64(handled+1), handled == basic)
			delta = 0
			handled++
		}
		delta++
		n++
	}
	return out.String(), true
}

// punycodeAdapt is RFC 3492 section 6.1's bias adaptation.
func punycodeAdapt(delta, points int64, first bool) int64 {
	if first {
		delta /= punycodeDamp
	} else {
		delta /= 2
	}
	delta += delta / points
	k := int64(0)
	for delta > ((punycodeBase-punycodeTMin)*punycodeTMax)/2 {
		delta /= punycodeBase - punycodeTMin
		k += punycodeBase
	}
	return k + (punycodeBase-punycodeTMin+1)*delta/(delta+punycodeSkew)
}

// punycodeDigit is the lower-case character for digit d (0 to 35).
func punycodeDigit(d int64) byte {
	if d < 26 {
		return byte('a' + d)
	}
	return byte('0' + d - 26)
}
