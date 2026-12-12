package testbed

import "testing"

const procNetTCP = `  sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode
   0: 00000000:1F45 00000000:0000 0A 00000000:00000000 00:00000000 00000000     0        0 1 1 0000000000000000 100 0 0 10 0
   1: 0100007F:1F4E 0100007F:A2B4 01 00000000:00000000 00:00000000 00000000     0        0 2 1 0000000000000000 100 0 0 10 0
   2: 00000000:1F91 00000000:0000 06 00000000:00000000 00:00000000 00000000     0        0 3 1 0000000000000000 100 0 0 10 0
`

func TestListensOn(t *testing.T) {
	for port, want := range map[int]bool{8005: true, 8014: false, 8081: false, 8013: false} {
		if got := listensOn(procNetTCP, port); got != want {
			t.Errorf("port %d: got %v, want %v", port, got, want)
		}
	}
}
