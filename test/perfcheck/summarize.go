package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"math"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

var propLine = regexp.MustCompile(`PROP (\d{13}) (\d+)`)

// cmdProps reads the k6 console log of a streams run and reports, per change, the time until every stream that
// received it had it: the slowest stream decides.
func cmdProps(args []string) error {
	fs := flag.NewFlagSet("props", flag.ExitOnError)
	in := fs.String("in", "", "k6 console log")
	changes := fs.Int("changes", 0, "changes the changer wrote")
	streams := fs.Int("streams", 0, "streams k6 held")
	_ = fs.Parse(args)
	f, err := os.Open(*in)
	if err != nil {
		return err
	}
	defer f.Close()
	perStamp := map[string][]float64{}
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		if m := propLine.FindStringSubmatch(sc.Text()); m != nil {
			v, _ := strconv.ParseFloat(m[2], 64)
			perStamp[m[1]] = append(perStamp[m[1]], v)
		}
	}
	if err := sc.Err(); err != nil {
		return err
	}
	var slowest []float64
	received, incomplete := 0, 0
	for _, v := range perStamp {
		received += len(v)
		if len(v) < *streams {
			incomplete++
		}
		slowest = append(slowest, maxOf(v))
	}
	sort.Float64s(slowest)
	res := map[string]any{
		"changes": *changes, "updates_expected": *changes * *streams, "updates_received": received,
		"changes_not_on_every_stream": incomplete + max(0, *changes-len(perStamp)),
	}
	if len(slowest) > 0 {
		res["all_streams_p50_ms"] = slowest[(len(slowest)-1)/2]
		res["all_streams_max_ms"] = slowest[len(slowest)-1]
	}
	return json.NewEncoder(os.Stdout).Encode(res)
}

func maxOf(v []float64) float64 {
	m := math.Inf(-1)
	for _, x := range v {
		m = math.Max(m, x)
	}
	return m
}

type record struct {
	Scenario string             `json:"scenario"`
	Impl     string             `json:"impl"`
	Round    int                `json:"round"`
	K6Exit   int                `json:"k6_exit"`
	Loadavg  string             `json:"loadavg"`
	Metrics  map[string]float64 `json:"metrics"`
}

// skipped are metrics the tables leave out; they stay in results.jsonl.
var skipped = regexp.MustCompile(`_count$|^(rpc|ofrep|fetch|connect)_max$|^server_rss_end_kb$|^changes$|^updates_expected$`)

// noVerdict names the metrics shown without a verdict.
var noVerdict = regexp.MustCompile(`^loadgen_cpu_cores$`)

// higherIsBetter names the metrics where a larger value is the better one.
var higherIsBetter = regexp.MustCompile(`_rps$|^updates_received$`)

// cmdSummarize prints one markdown table per scenario: for each metric the median and the range (min..max) across the
// rounds for released flagd and each relay build, the difference of the medians, and whether the ranges overlap.
func cmdSummarize(args []string) error {
	fs := flag.NewFlagSet("summarize", flag.ExitOnError)
	in := fs.String("in", "", "results.jsonl")
	env := fs.String("env", "", "env.txt, printed first")
	_ = fs.Parse(args)
	recs, err := readRecords(*in)
	if err != nil {
		return err
	}
	if *env != "" {
		b, err := os.ReadFile(*env)
		if err != nil {
			return err
		}
		head, _, _ := strings.Cut(string(b), "\n\n")
		fmt.Printf("```text\n%s\n```\n\n", head)
	}
	fmt.Println("Median across rounds, range min..max in brackets.")
	fmt.Println("Δ is each relay build against released flagd; \"worse\"/\"better\" only when the ranges of two rounds or more do not overlap, \"overlap\" otherwise.")
	var order []string
	byScenario := map[string][]record{}
	for _, r := range recs {
		if _, ok := byScenario[r.Scenario]; !ok {
			order = append(order, r.Scenario)
		}
		byScenario[r.Scenario] = append(byScenario[r.Scenario], r)
	}
	for _, s := range order {
		printScenario(s, byScenario[s])
	}
	return nil
}

func readRecords(path string) ([]record, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var recs []record
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	for sc.Scan() {
		var r record
		if err := json.Unmarshal(sc.Bytes(), &r); err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
		recs = append(recs, r)
	}
	if len(recs) == 0 {
		return nil, errors.New("no results")
	}
	return recs, sc.Err()
}

func printScenario(name string, recs []record) {
	vals := map[string]map[string][]float64{} // metric -> impl -> values
	var metrics, impls []string
	seen := map[string]bool{}
	notes := map[string]bool{}
	for _, r := range recs {
		if !seen[r.Impl] {
			seen[r.Impl] = true
			impls = append(impls, r.Impl)
		}
		if r.K6Exit != 0 {
			notes[fmt.Sprintf("k6 exited %d in round %d (%s)", r.K6Exit, r.Round, r.Impl)] = true
		}
		for m, v := range r.Metrics {
			if skipped.MatchString(m) {
				continue
			}
			if _, ok := vals[m]; !ok {
				vals[m] = map[string][]float64{}
				metrics = append(metrics, m)
			}
			vals[m][r.Impl] = append(vals[m][r.Impl], v)
		}
	}
	sort.Strings(metrics)
	others := make([]string, 0, len(impls))
	for _, i := range impls {
		if i != "released" {
			others = append(others, i)
		}
	}
	fmt.Printf("\n### %s\n\n", name)
	head, rule := "| metric | released flagd |", "|---|---|"
	for _, o := range others {
		head += fmt.Sprintf(" flagd-%s | Δ | |", o)
		rule += "---|---|---|"
	}
	fmt.Println(head)
	fmt.Println(rule)
	for _, m := range metrics {
		rel := vals[m]["released"]
		row := fmt.Sprintf("| %s | %s |", m, cell(rel))
		for _, o := range others {
			v := vals[m][o]
			row += fmt.Sprintf(" %s | %s | %s |", cell(v), delta(rel, v), verdict(m, rel, v))
		}
		fmt.Println(row)
	}
	for n := range notes {
		fmt.Printf("\n%s\n", n)
	}
}

func stats(v []float64) (med, lo, hi float64) {
	s := append([]float64(nil), v...)
	sort.Float64s(s)
	n := len(s)
	med = s[n/2]
	if n%2 == 0 {
		med = (s[n/2-1] + s[n/2]) / 2
	}
	return med, s[0], s[n-1]
}

func num(x float64) string {
	switch {
	case x == math.Trunc(x) && math.Abs(x) < 1e12:
		return strconv.FormatFloat(x, 'f', 0, 64)
	case math.Abs(x) >= 100:
		return strconv.FormatFloat(x, 'f', 0, 64)
	case math.Abs(x) >= 1:
		return strconv.FormatFloat(x, 'f', 2, 64)
	default:
		return strconv.FormatFloat(x, 'f', 3, 64)
	}
}

func cell(v []float64) string {
	if len(v) == 0 {
		return "–"
	}
	med, lo, hi := stats(v)
	if len(v) == 1 {
		return num(med)
	}
	return fmt.Sprintf("%s [%s..%s]", num(med), num(lo), num(hi))
}

func delta(rel, mini []float64) string {
	if len(rel) == 0 || len(mini) == 0 {
		return "–"
	}
	r, _, _ := stats(rel)
	m, _, _ := stats(mini)
	if r == 0 {
		if m == 0 {
			return "0%"
		}
		return "n/a"
	}
	return fmt.Sprintf("%+.1f%%", (m-r)/r*100)
}

func verdict(metric string, rel, mini []float64) string {
	if len(rel) < 2 || len(mini) < 2 || noVerdict.MatchString(metric) {
		return "" // one round has no spread to compare; k6's own CPU describes the client, not the server
	}
	if r, _, _ := stats(rel); higherIsBetter.MatchString(metric) && r != 0 {
		if m, _, _ := stats(mini); math.Abs(m-r)/r < 0.01 {
			return "" // a fixed arrival rate met by both: the achieved rates differ by rounding
		}
	}
	_, rlo, rhi := stats(rel)
	_, mlo, mhi := stats(mini)
	if mlo <= rhi && rlo <= mhi {
		return "overlap"
	}
	minimalHigher := mlo > rhi
	if minimalHigher == higherIsBetter.MatchString(metric) {
		return "better"
	}
	return "**worse**"
}
