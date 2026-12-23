package cli

import (
	"bytes"
	"testing"
)

func TestPlainWriter(t *testing.T) {
	for in, want := range map[string]string{
		"\x1b[2J\x1b[001;001H\x1b[=3hBoot\r\n":     "Boot\n",
		"[\x1b[0;32m  OK  \x1b[0m] a\tb":           "[  OK  ] a\tb",
		"a\x1b[6nb\x1b[!pc\x1b[?2004hd":            "abcd", // terminal queries and modes
		"a\x1bP+q544e\x1b\\b\x1b]3008;x=1\x1b\\c":  "abc",
		"a\x1b]0;title\x07b\x1b(Bc\x1b7d":          "abcd",
		"cut\x1b]0;off\nnext":                      "cut\nnext",
		"wait… é \u00a9 \u009b6n\x00\x07\x08\x7f.": "wait… é © 6n.",
	} {
		for _, size := range []int{len(in), 1} { // whole, and split everywhere
			var out bytes.Buffer
			w := &plainWriter{out: &out}
			for i := 0; i < len(in); i += size {
				if n, err := w.Write([]byte(in[i : i+size])); n != size || err != nil {
					t.Fatal(n, err)
				}
			}
			if out.String() != want {
				t.Errorf("%q in pieces of %d: got %q, want %q", in, size, out.String(), want)
			}
		}
	}
}
