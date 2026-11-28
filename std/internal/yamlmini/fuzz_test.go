package yamlmini

import (
	"strings"
	"testing"
)

func nestedSeed() string {
	var b strings.Builder
	b.WriteString("a:\n")
	for i := 1; i <= 70; i++ {
		b.WriteString(strings.Repeat(" ", i))
		b.WriteString("b:\n")
	}
	return b.String()
}

func mixedSeed() string {
	b := make([]byte, 512)
	for i := range b {
		b[i] = byte(i)
	}
	return string(b)
}

var fuzzSeeds = []string{
	"",
	"name: x\n",
	"key:\n  - a\n  - b\n",
	"list: [a, b]\n",
	"list: []\n",
	"\tkey: v\n",
	"a: &anchor x\n",
	"---\nname: x\n",
	"name: x\r\n",
	"# comment\nk: v # trailing\n",
	"-\n",
	"  - x\n",
	"k: \"unterminated\n",
	"k: 'it''s'\n",
	"ключ: значение\n",
	nestedSeed(),
	mixedSeed(),
}

func FuzzParse(f *testing.F) {
	for _, seed := range fuzzSeeds {
		f.Add([]byte(seed))
	}
	f.Fuzz(func(t *testing.T, src []byte) {
		checkParse(t, src)
	})
}

func FuzzDecode(f *testing.F) {
	for _, seed := range fuzzSeeds {
		f.Add([]byte(seed))
	}
	f.Fuzz(func(t *testing.T, src []byte) {
		checkDecode(t, src)
	})
}
