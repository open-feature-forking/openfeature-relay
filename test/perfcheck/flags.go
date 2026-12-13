package main

import (
	"bytes"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"os"
	"strconv"
	"time"
)

// The flag file holds n flags: n-2 static boolean flags static-00000..., the flag "targeted", whose targeting reads
// the context, and the flag "generation", whose only variant is "t" and the write time in Unix milliseconds. The
// changer rewrites that time in place; the length of the file never changes, so one write replaces it whole.
const (
	targeting = `{"if":[{"ends_with":[{"var":"email"},"@example.com"]},"v1",` +
		`{"fractional":[{"var":"targetingKey"},["v1",50],["v2",50]]}]}`
	stampPrefix = `"variants":{"g":"t`
	stampDigits = 13
)

func flagFile(n int, stamp int64) []byte {
	var b bytes.Buffer
	b.WriteString("{\n  \"flags\": {\n")
	for i := 0; i < n-2; i++ {
		fmt.Fprintf(&b, "    \"static-%05d\": {\"state\":\"ENABLED\",\"variants\":{\"v1\":true,\"v2\":false},\"defaultVariant\":\"v1\"},\n", i)
	}
	fmt.Fprintf(&b, "    \"targeted\": {\"state\":\"ENABLED\",\"variants\":{\"v1\":true,\"v2\":false},\"defaultVariant\":\"v2\",\"targeting\":%s},\n",
		targeting)
	fmt.Fprintf(&b, "    \"generation\": {\"state\":\"ENABLED\",%s%0*d\"},\"defaultVariant\":\"g\"}\n", stampPrefix, stampDigits, stamp)
	b.WriteString("  }\n}\n")
	return b.Bytes()
}

func cmdFlags(args []string) error {
	fs := flag.NewFlagSet("flags", flag.ExitOnError)
	n := fs.Int("n", 100, "number of flags, the targeting and the generation flag included")
	out := fs.String("out", "", "output file")
	_ = fs.Parse(args)
	if *n < 3 || *out == "" {
		return errors.New("-n must be at least 3 and -out is required")
	}
	return os.WriteFile(*out, flagFile(*n, 0), 0o600)
}

// cmdReady polls the readiness URL every 2 ms and prints the time from -since, the start time run.sh took right
// before it launched the server, to the first 200.
func cmdReady(args []string) error {
	fs := flag.NewFlagSet("ready", flag.ExitOnError)
	url := fs.String("url", "", "readiness URL")
	since := fs.Int64("since", 0, "start time of the server, Unix nanoseconds")
	timeout := fs.Duration("timeout", 60*time.Second, "give up after")
	_ = fs.Parse(args)
	client := &http.Client{Timeout: 200 * time.Millisecond}
	deadline := time.Now().Add(*timeout)
	for time.Now().Before(deadline) {
		resp, err := client.Get(*url)
		if err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				ms := float64(time.Now().UnixNano()-*since) / 1e6
				fmt.Println(`{"ready_ms":` + strconv.FormatFloat(ms, 'f', 2, 64) + `}`)
				return nil
			}
		}
		time.Sleep(2 * time.Millisecond)
	}
	return fmt.Errorf("%s not ready after %s", *url, *timeout)
}
