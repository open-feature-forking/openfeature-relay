// Command perfcheck holds the helpers of the performance checkup of flagd-minimal against released flagd (#399). k6
// generates the load (k6/*.js); run.sh starts the servers and calls these helpers.
//
//	perfcheck flags     -n N -out FILE                write the flag file: static flags, one targeting flag, one generation flag
//	perfcheck protoset  -out FILE                     the descriptor set k6 loads: flag evaluation v2 and flag sync v1
//	perfcheck ready     -url URL -since UNIXNANO      wait for readiness, print the time from -since
//	perfcheck changer   -file FILE -after A -every E  stamp the generation flag with the write time, every E
//	perfcheck sample    -pid PID -after A -d D        the server's CPU and memory over the measurement window
//	perfcheck props     -in CONSOLE -changes C -streams S  per change, the time until every stream had it
//	perfcheck resync    -file FILE -url URL -mode M -pid PID  per change of the flags, the time until OFREP bulk serves it
//	perfcheck summarize -in results.jsonl             the markdown tables of a run
package main

import (
	"fmt"
	"os"
)

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: perfcheck flags|protoset|ready|changer|sample|props|resync|summarize [flags]")
		os.Exit(2)
	}
	cmds := map[string]func([]string) error{
		"flags": cmdFlags, "protoset": cmdProtoset, "ready": cmdReady, "changer": cmdChanger, "sample": cmdSample,
		"props": cmdProps, "resync": cmdResync, "summarize": cmdSummarize,
	}
	cmd, ok := cmds[os.Args[1]]
	if !ok {
		fmt.Fprintf(os.Stderr, "unknown command %q\n", os.Args[1])
		os.Exit(2)
	}
	if err := cmd(os.Args[2:]); err != nil {
		fmt.Fprintf(os.Stderr, "perfcheck %s: %v\n", os.Args[1], err)
		os.Exit(1)
	}
}
