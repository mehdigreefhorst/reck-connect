package holder

import (
	"os/exec"
	"syscall"
	"testing"
	"time"
)

func TestWaitExitNoReap(t *testing.T) {
	cases := []struct {
		name   string
		script string
		early  bool // let it become a zombie before we start waiting
		code   int
		sig    int
	}{
		{"exit code", "sleep 0.2; exit 9", false, 9, 0},
		{"already zombie", "exit 4", true, 4, 0},
		{"killed", "sleep 0.2; kill -9 $$", false, -1, int(syscall.SIGKILL)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cmd := exec.Command("sh", "-c", tc.script)
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			defer func() { _ = cmd.Wait() }()
			if tc.early {
				time.Sleep(300 * time.Millisecond)
			}
			st, err := waitExitNoReap(cmd.Process.Pid)
			if err != nil {
				t.Fatalf("waitExitNoReap: %v", err)
			}
			if st.Code != tc.code || st.Signal != tc.sig {
				t.Fatalf("status = %+v, want code %d signal %d", st, tc.code, tc.sig)
			}
			if err := syscall.Kill(cmd.Process.Pid, 0); err != nil {
				t.Fatalf("child was reaped: %v", err)
			}
		})
	}
}
