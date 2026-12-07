package main

import (
	"bufio"
	"bytes"
	"net/netip"
	"strings"
	"testing"
)

func TestSelectInterface(t *testing.T) {
	choices := []addressChoice{{netip.MustParseAddr("10.0.0.1"), "wg0"}, {netip.MustParseAddr("192.168.0.2"), "en0"}}
	for _, tc := range []struct {
		input string
		tty   bool
		want  int
	}{{"\033[B\n", true, 1}, {"2\n", false, 1}, {"\n", false, 0}, {"", false, -1}} {
		var out bytes.Buffer
		got, err := chooseAddress(bufio.NewReader(strings.NewReader(tc.input)), &out, choices, 0, tc.tty)
		if (tc.want == -1) != (err != nil) || err == nil && got != tc.want || !strings.Contains(out.String(), "wg0") {
			t.Fatal(got, err, out.String())
		}
	}
}
