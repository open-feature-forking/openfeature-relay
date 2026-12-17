package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"math/rand/v2"
	"net/http"
	"os"
	"sort"
	"time"
)

// resyncFile is flagFile with a metadata entry "g" on every flag: a stamp of stampDigits digits, by flag key (0 when
// absent). A changed stamp changes the flag's definition, and its length stays the same.
func resyncFile(n int, stamps map[string]int64) []byte {
	var b bytes.Buffer
	md := func(key string) string { return fmt.Sprintf(`,"metadata":{"g":"%0*d"}`, stampDigits, stamps[key]) }
	b.WriteString("{\n  \"flags\": {\n")
	for i := 0; i < n-2; i++ {
		key := fmt.Sprintf("static-%05d", i)
		fmt.Fprintf(&b, "    %q: {\"state\":\"ENABLED\",\"variants\":{\"v1\":true,\"v2\":false},\"defaultVariant\":\"v1\"%s},\n",
			key, md(key))
	}
	fmt.Fprintf(&b, "    \"targeted\": {\"state\":\"ENABLED\",\"variants\":{\"v1\":true,\"v2\":false},\"defaultVariant\":\"v2\",\"targeting\":%s%s},\n",
		targeting, md("targeted"))
	fmt.Fprintf(&b, "    \"generation\": {\"state\":\"ENABLED\",%s%0*d\"},\"defaultVariant\":\"g\"%s}\n",
		stampPrefix, stampDigits, 0, md("generation"))
	b.WriteString("  }\n}\n")
	return b.Bytes()
}

type bulkResponse struct {
	Flags []struct {
		Key      string         `json:"key"`
		Metadata map[string]any `json:"metadata"`
	} `json:"flags"`
}

// cmdResync measures how long the server takes to serve a changed flag file, through OFREP bulk evaluation, which
// evaluates every flag and so prepares every changed one. It first rewrites -file as a resync file (every flag with a
// metadata stamp) and waits until the server serves it. Then -changes times, -every plus a random part of -jitter
// after the last change was served, it stamps every flag (-mode full) or only "targeted" (-mode incremental) with the
// write time in Unix milliseconds, writes the file in place with one write, and sends bulk requests back to back until
// the response carries the new stamp for every changed flag. The server's RSS is read before the first change and
// -settle after the last.
func cmdResync(args []string) error {
	fs := flag.NewFlagSet("resync", flag.ExitOnError)
	file := fs.String("file", "", "the flag file the server reads")
	n := fs.Int("n", 100, "flags in the file, as written by perfcheck flags")
	url := fs.String("url", "", "the OFREP bulk evaluation URL")
	mode := fs.String("mode", "full", "full: every flag changes; incremental: one flag changes")
	changes := fs.Int("changes", 10, "number of changes")
	every := fs.Duration("every", 2*time.Second, "wait after a change was served")
	jitter := fs.Duration("jitter", time.Second, "a random extra wait of up to this")
	settle := fs.Duration("settle", 2*time.Second, "wait after the last change before the RSS is read")
	pid := fs.Int("pid", 0, "server process")
	serverLog := fs.String("log", "", "the server's log, for the time it saw each change")
	timeout := fs.Duration("timeout", 60*time.Second, "give up on a change after")
	_ = fs.Parse(args)
	if *file == "" || *url == "" || *pid == 0 || (*mode != "full" && *mode != "incremental") {
		return errors.New("-file, -url and -pid are required, -mode is full or incremental")
	}
	keys := make([]string, 0, *n)
	for i := 0; i < *n-2; i++ {
		keys = append(keys, fmt.Sprintf("static-%05d", i))
	}
	keys = append(keys, "targeted", "generation")
	changed := keys
	if *mode == "incremental" {
		changed = []string{"targeted"}
	}
	client := &http.Client{Timeout: 30 * time.Second}
	body := []byte(`{"context":{"targetingKey":"user-1","email":"someone@example.com"}}`)
	// request returns the stamps of the changed flags in one bulk response and the request's duration.
	request := func() (map[string]string, time.Duration, error) {
		t0 := time.Now()
		resp, err := client.Post(*url, "application/json", bytes.NewReader(body))
		if err != nil {
			return nil, 0, err
		}
		defer resp.Body.Close()
		var r bulkResponse
		if err := json.NewDecoder(resp.Body).Decode(&r); err != nil {
			return nil, 0, err
		}
		took := time.Since(t0)
		got := make(map[string]string, len(r.Flags))
		for _, f := range r.Flags {
			if g, ok := f.Metadata["g"].(string); ok {
				got[f.Key] = g
			}
		}
		return got, took, nil
	}
	// await sends requests back to back until every changed flag has the stamp; it returns the duration of the first
	// request that saw it.
	await := func(stamp int64) (time.Duration, error) {
		want := fmt.Sprintf("%0*d", stampDigits, stamp)
		deadline := time.Now().Add(*timeout)
		for time.Now().Before(deadline) {
			got, took, err := request()
			if err != nil {
				return 0, err
			}
			done := true
			for _, k := range changed {
				if got[k] != want {
					done = false
					break
				}
			}
			if done {
				return took, nil
			}
		}
		return 0, fmt.Errorf("stamp %d not served after %s", stamp, *timeout)
	}

	stamps := map[string]int64{}
	content := resyncFile(*n, stamps)
	if err := os.WriteFile(*file, content, 0o600); err != nil {
		return err
	}
	if _, err := await(0); err != nil {
		return fmt.Errorf("the resync file was not served: %w", err)
	}
	time.Sleep(*every)
	f, err := os.OpenFile(*file, os.O_WRONLY, 0)
	if err != nil {
		return err
	}
	defer f.Close()
	rssBefore, _, err := procMem(*pid)
	if err != nil {
		return err
	}
	var written []int64
	var toVisible, firstRequest, steady []float64
	for i := 0; i < *changes; i++ {
		time.Sleep(*every + rand.N(*jitter+1))
		stamp := time.Now().UnixMilli()
		for _, k := range changed {
			stamps[k] = stamp
		}
		next := resyncFile(*n, stamps)
		if len(next) != len(content) {
			return errors.New("the resync file changed its length")
		}
		content = next
		if _, err := f.WriteAt(content, 0); err != nil {
			return err
		}
		written = append(written, stamp)
		first, err := await(stamp)
		if err != nil {
			return err
		}
		toVisible = append(toVisible, float64(time.Now().UnixMilli()-stamp))
		firstRequest = append(firstRequest, ms(first))
		// the same request once everything is prepared: the difference is the cost of the change
		var took []float64
		for range 5 {
			_, d, err := request()
			if err != nil {
				return err
			}
			took = append(took, ms(d))
		}
		sort.Float64s(took)
		steady = append(steady, took[len(took)/2])
	}
	time.Sleep(*settle)
	rssAfter, hwm, err := procMem(*pid)
	if err != nil {
		return err
	}
	res := map[string]any{"changes": len(written), "rss_before_kb": rssBefore, "rss_after_kb": rssAfter, "hwm_kb": hwm}
	addP50Max(res, "write_to_served", toVisible)
	addP50Max(res, "changed_request", firstRequest)
	addP50Max(res, "steady_request", steady)
	if *serverLog != "" {
		detected, err := detections(*serverLog)
		if err != nil {
			return err
		}
		var waits, afterDetect []float64
		for i, at := range written {
			j := sort.Search(len(detected), func(j int) bool { return detected[j] >= at-1 })
			if j < len(detected) {
				wait := float64(detected[j] - at)
				waits = append(waits, wait)
				afterDetect = append(afterDetect, toVisible[i]-wait)
			}
		}
		addP50Max(res, "poll_wait", waits)
		addP50Max(res, "detected_to_served", afterDetect)
	}
	return json.NewEncoder(os.Stdout).Encode(res)
}

func ms(d time.Duration) float64 { return float64(d.Microseconds()) / 1000 }
