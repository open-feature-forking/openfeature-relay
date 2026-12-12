package sse

import (
	"reflect"
	"strings"
	"testing"
	"testing/iotest"
)

func FuzzReadEvents(f *testing.F) {
	for _, s := range []string{
		"data: x\n\n", "event: update\ndata: x\n\n", "data: a\ndata: b\n\n", "data:  x\n\n", "data\n\n",
		"data: 1\n\ndata: 2\n\n", "data: a\r\n\r\ndata: b\r\n\r\n", "data: a\r\rdata: b\r\r", "\xef\xbb\xbfdata: x\n\n",
		"id: 7\nretry: 100\ndata: x\n\n", ": keepalive\n\n", "data: cut\n", "\r", "\n\r", "",
	} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, stream string) {
		if len(stream) > 1<<18 {
			t.Skip()
		}
		var whole []event
		err := readEvents(strings.NewReader(stream), func(e event) { whole = append(whole, e) })

		// a stream that is delivered in pieces of any size yields the same events
		var bytewise []event
		errBytewise := readEvents(iotest.OneByteReader(strings.NewReader(stream)), func(e event) { bytewise = append(bytewise, e) })
		if (err == nil) != (errBytewise == nil) || !reflect.DeepEqual(whole, bytewise) {
			t.Fatalf("whole %q (%v) differs from byte by byte %q (%v)", whole, err, bytewise, errBytewise)
		}

		// every line is shorter than maxLine in these inputs, so the read never fails
		if err != nil {
			t.Fatalf("read error for a %d byte stream: %v", len(stream), err)
		}
		total := 0
		for _, e := range whole {
			if e.Type == "" {
				t.Fatalf("event without a type: %q", e)
			}
			total += len(e.Data) + len(e.Type)
		}
		if total > 2*len(stream) {
			t.Fatalf("events hold %d bytes for a stream of %d", total, len(stream))
		}
	})
}

func FuzzSplitLines(f *testing.F) {
	for _, s := range []string{"a\nb", "a\r\nb", "a\rb", "\r", "\n", "", "a"} {
		f.Add([]byte(s), true)
		f.Add([]byte(s), false)
	}
	f.Fuzz(func(t *testing.T, data []byte, atEOF bool) {
		advance, token, err := splitLines(data, atEOF)
		if err != nil {
			t.Fatal(err)
		}
		if advance < 0 || advance > len(data) {
			t.Fatalf("advance %d out of range for %d bytes", advance, len(data))
		}
		if token != nil && advance == 0 {
			t.Fatalf("token %q without progress", token)
		}
		if atEOF && len(data) > 0 && advance == 0 {
			t.Fatal("no progress at the end of the stream")
		}
		if strings.ContainsAny(string(token), "\r\n") {
			t.Fatalf("token %q holds a line break", token)
		}
	})
}
