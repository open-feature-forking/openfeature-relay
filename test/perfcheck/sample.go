package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
)

type sampleResult struct {
	// ServerCPU is the server's CPU time over the window divided by the window's wall time, in cores.
	ServerCPU float64 `json:"server_cpu_cores"`
	// RSS* are sampled every -interval; HWM is the kernel's peak RSS of the process since it started.
	ServerRSSMax int64 `json:"server_rss_max_kb"`
	ServerRSSEnd int64 `json:"server_rss_end_kb"`
	ServerHWM    int64 `json:"server_hwm_kb"`
	// LoadgenCPU is k6's CPU over the window, in cores: near its CPU count, the load generator is the limit.
	LoadgenCPU float64 `json:"loadgen_cpu_cores,omitempty"`
}

// cmdSample waits -after (the warm-up), then measures the server process, and k6 if -loadgen-pid is set, for -d.
func cmdSample(args []string) error {
	fs := flag.NewFlagSet("sample", flag.ExitOnError)
	pid := fs.Int("pid", 0, "server process")
	loadgen := fs.Int("loadgen-pid", 0, "k6 process")
	after := fs.Duration("after", 0, "wait before the window")
	d := fs.Duration("d", 20*time.Second, "window")
	interval := fs.Duration("interval", 250*time.Millisecond, "RSS sampling interval")
	_ = fs.Parse(args)
	time.Sleep(*after)
	cpu0, err := procCPU(*pid)
	if err != nil {
		return err
	}
	var lg0 time.Duration
	if *loadgen > 0 {
		if lg0, err = procCPU(*loadgen); err != nil {
			return err
		}
	}
	t0 := time.Now()
	var res sampleResult
	for time.Since(t0) < *d {
		time.Sleep(*interval)
		rss, _, err := procMem(*pid)
		if err != nil {
			return err
		}
		res.ServerRSSMax = max(res.ServerRSSMax, rss)
	}
	wall := time.Since(t0).Seconds()
	cpu1, err := procCPU(*pid)
	if err != nil {
		return err
	}
	res.ServerCPU = (cpu1 - cpu0).Seconds() / wall
	if res.ServerRSSEnd, res.ServerHWM, err = procMem(*pid); err != nil {
		return err
	}
	if *loadgen > 0 {
		// k6 may have exited already when the window ends at its own end; its CPU is then not known.
		if lg1, err := procCPU(*loadgen); err == nil {
			res.LoadgenCPU = (lg1 - lg0).Seconds() / wall
		}
	}
	return json.NewEncoder(os.Stdout).Encode(res)
}

// clockTick is USER_HZ, the unit of utime and stime in /proc/<pid>/stat; it is 100 on Linux.
const clockTick = 100

func procCPU(pid int) (time.Duration, error) {
	b, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return 0, err
	}
	// The command name in parentheses may hold spaces: the fields count from the last ')', utime and stime are the
	// 14th and 15th field of the line.
	fields := strings.Fields(string(b[bytes.LastIndexByte(b, ')')+1:]))
	if len(fields) < 13 {
		return 0, fmt.Errorf("short /proc/%d/stat", pid)
	}
	utime, err1 := strconv.ParseInt(fields[11], 10, 64)
	stime, err2 := strconv.ParseInt(fields[12], 10, 64)
	if err := errors.Join(err1, err2); err != nil {
		return 0, err
	}
	return time.Duration(utime+stime) * time.Second / clockTick, nil
}

// procMem returns VmRSS and VmHWM in KiB.
func procMem(pid int) (rss, hwm int64, err error) {
	b, err := os.ReadFile(fmt.Sprintf("/proc/%d/status", pid))
	if err != nil {
		return 0, 0, err
	}
	for _, line := range strings.Split(string(b), "\n") {
		f := strings.Fields(line)
		if len(f) < 2 {
			continue
		}
		v, _ := strconv.ParseInt(f[1], 10, 64)
		switch f[0] {
		case "VmRSS:":
			rss = v
		case "VmHWM:":
			hwm = v
		}
	}
	return rss, hwm, nil
}
