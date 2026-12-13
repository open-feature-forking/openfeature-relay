package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"math/rand/v2"
	"os"
	"time"
)

// cmdChanger waits -after, then every -every plus a random part of -jitter, for -for, stamps the generation flag of the flag file with the current
// Unix milliseconds and writes the whole file in place with one write. The k6 stream clients subtract the stamp from
// their arrival time; both run on this machine's clock. The jitter spreads the changes over the file source's poll
// interval, so the wait for the next poll differs from change to change instead of staying the same for a whole run.
func cmdChanger(args []string) error {
	fs := flag.NewFlagSet("changer", flag.ExitOnError)
	file := fs.String("file", "", "the flag file the server reads, written by perfcheck flags")
	after := fs.Duration("after", 0, "wait before the first change")
	every := fs.Duration("every", 2*time.Second, "interval between changes")
	jitter := fs.Duration("jitter", 0, "a random extra wait of up to this, added to every interval")
	total := fs.Duration("for", 20*time.Second, "how long to keep changing, from the first change")
	_ = fs.Parse(args)
	content, err := os.ReadFile(*file)
	if err != nil {
		return err
	}
	at := bytes.Index(content, []byte(stampPrefix))
	if at < 0 {
		return errors.New("the flag file has no generation flag: write it with perfcheck flags")
	}
	at += len(stampPrefix)
	f, err := os.OpenFile(*file, os.O_WRONLY, 0)
	if err != nil {
		return err
	}
	defer f.Close()
	time.Sleep(*after)
	end := time.Now().Add(*total)
	changes := 0
	for next := time.Now(); !next.After(end); {
		time.Sleep(time.Until(next))
		copy(content[at:], fmt.Sprintf("%0*d", stampDigits, time.Now().UnixMilli()))
		if _, err := f.WriteAt(content, 0); err != nil {
			return err
		}
		changes++
		next = next.Add(*every)
		if *jitter > 0 {
			next = next.Add(rand.N(*jitter))
		}
	}
	return json.NewEncoder(os.Stdout).Encode(map[string]any{"changes": changes, "every_ms": every.Milliseconds(), "jitter_ms": jitter.Milliseconds()})
}
