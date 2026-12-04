package main

import (
	"bufio"
	"strings"
	"testing"
)

func TestRedisReplies(t *testing.T) {
	cases := []struct {
		wire, body string
		fails      bool
	}{
		{"+OK\r\n", "", false},
		{"$-1\r\n", "", false},
		{"$3\r\nabc\r\n", "abc", false},
		{"$3\r\nabc!!", "", true},
		{"-ERR unavailable\r\n", "", true},
		{"$1000000\r\n", "", true},
	}
	for _, c := range cases {
		out, err := readReply(bufio.NewReader(strings.NewReader(c.wire)))
		if (err != nil) != c.fails || string(out) != c.body {
			t.Errorf("%q: body=%q error=%v", c.wire, out, err)
		}
	}
}
