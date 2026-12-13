package sse

import (
	"errors"
	"reflect"
	"strings"
	"testing"
	"testing/iotest"

	"github.com/open-feature-forking/openfeature-relay/core/pkg/sync"
)

func FuzzReadEvents(f *testing.F) {
	for _, s := range []string{
		"data: x\n\n", "event: update\ndata: x\n\n", "data: a\ndata: b\n\n", "data:  x\n\n", "data\n\n",
		"data: 1\n\ndata: 2\n\n", "data: a\r\n\r\ndata: b\r\n\r\n", "data: a\r\rdata: b\r\r", "\xef\xbb\xbfdata: x\n\n",
		"id: 7\nretry: 100\ndata: x\n\n", ": keepalive\n\n", "data: cut\n", "\r", "\n\r", "",
	} {
		f.Add(s, int64(-1))
		f.Add(s, int64(4))
	}
	f.Fuzz(func(t *testing.T, stream string, limit int64) {
		if len(stream) > 1<<18 {
			t.Skip()
		}
		var whole []event
		err := readEvents(strings.NewReader(stream), limit, func(e event) { whole = append(whole, e) })

		// a stream that is delivered in pieces of any size yields the same events
		var bytewise []event
		errBytewise := readEvents(iotest.OneByteReader(strings.NewReader(stream)), limit, func(e event) { bytewise = append(bytewise, e) })
		if (err == nil) != (errBytewise == nil) || !reflect.DeepEqual(whole, bytewise) {
			t.Fatalf("whole %q (%v) differs from byte by byte %q (%v)", whole, err, bytewise, errBytewise)
		}

		// every line is shorter than maxLine in these inputs, so only the limit can end the stream
		if err != nil {
			var tooLarge *sync.PayloadTooLargeError
			if limit < 0 || !errors.As(err, &tooLarge) {
				t.Fatalf("read error for a %d byte stream with limit %d: %v", len(stream), limit, err)
			}
		}
		total := 0
		for _, e := range whole {
			if e.Type == "" {
				t.Fatalf("event without a type: %q", e)
			}
			if limit >= 0 && int64(len(e.Data)) > limit {
				t.Fatalf("event of %d bytes dispatched above the limit %d", len(e.Data), limit)
			}
			total += len(e.Data) + len(e.Type)
		}
		if total > 2*len(stream) {
			t.Fatalf("events hold %d bytes for a stream of %d", total, len(stream))
		}
		// without a limit the same stream is read in full, and a limit only ever drops a suffix of the events
		if limit >= 0 {
			var unbounded []event
			if uerr := readEvents(strings.NewReader(stream), -1, func(e event) { unbounded = append(unbounded, e) }); uerr != nil {
				t.Fatal(uerr)
			}
			if len(whole) > len(unbounded) || (len(whole) > 0 && !reflect.DeepEqual(whole, unbounded[:len(whole)])) {
				t.Fatalf("limit %d changed the events read: %q vs %q", limit, whole, unbounded)
			}
			if err == nil && len(whole) != len(unbounded) {
				t.Fatalf("limit %d dropped events without an error", limit)
			}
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
