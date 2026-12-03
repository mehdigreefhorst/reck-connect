package pty

import (
	"runtime"
	"testing"
)

const meminfoFixture = `MemTotal:        8256448 kB
MemFree:          800000 kB
MemAvailable:    4678576 kB
Buffers:          916368 kB
Cached:          2549856 kB
SwapTotal:       2097148 kB
`

func TestParseMeminfo(t *testing.T) {
	got, err := parseMeminfo([]byte(meminfoFixture))
	if err != nil {
		t.Fatal(err)
	}
	want := MemInfo{Total: 8256448 << 10, Available: 4678576 << 10}
	if got != want {
		t.Fatalf("got %+v, want %+v", got, want)
	}
}

func TestParseMeminfo_MissingAvailableFails(t *testing.T) {
	// A kernel without MemAvailable (pre-3.14) must not read as "no
	// memory free": that would put every chat to sleep.
	if _, err := parseMeminfo([]byte("MemTotal: 8256448 kB\nMemFree: 1 kB\n")); err == nil {
		t.Fatal("want an error without MemAvailable")
	}
}

// macOS: kern.memorystatus_level is the percentage of memory available,
// the figure the kernel's own memory-pressure logic (and Activity
// Monitor) works from. It counts compressible and file-backed memory as
// available, which free+inactive pages do not.
func TestParseMemorystatusLevel(t *testing.T) {
	for in, want := range map[string]int{"76\n": 76, "0": 0, "100\n": 100} {
		got, err := parseMemorystatusLevel([]byte(in))
		if err != nil || got != want {
			t.Errorf("%q: got %d, %v; want %d", in, got, err, want)
		}
	}
	for _, in := range []string{"", "x", "101", "-1"} {
		if _, err := parseMemorystatusLevel([]byte(in)); err == nil {
			t.Errorf("%q: want an error", in)
		}
	}
}

func TestMemInfoFromLevel(t *testing.T) {
	const total = 16 << 30
	got := memInfoFromLevel(total, 76)
	if got.Total != total || got.Available != total/100*76 {
		t.Fatalf("got %+v", got)
	}
}

// The default floor depends on the machine: Linux stations run earlyoom
// (acting at 10%), so the floor sits well above it; macOS compresses and
// swaps instead, and a normal Mac with a browser open sits around 20-50%
// available, so its floor is low enough not to fire in everyday use.
func TestPlatformFloors(t *testing.T) {
	if platformFloorPercent("linux") != 25 || platformEmergencyPercent("linux") != 12 {
		t.Error("linux: want floor 25, emergency 12")
	}
	if platformFloorPercent("darwin") != 10 || platformEmergencyPercent("darwin") != 5 {
		t.Error("darwin: want floor 10, emergency 5")
	}
}

func TestParseSysctlMemsize(t *testing.T) {
	got, err := parseSysctlMemsize([]byte("34359738368\n"))
	if err != nil || got != 34359738368 {
		t.Fatalf("got %d, %v", got, err)
	}
	if _, err := parseSysctlMemsize([]byte("x")); err == nil {
		t.Fatal("want an error for garbage")
	}
}

// The real reader works on the machines the daemon runs on.
func TestReadMemInfo_Live(t *testing.T) {
	if runtime.GOOS != "linux" && runtime.GOOS != "darwin" {
		t.Skip("memory reading is implemented for linux and darwin")
	}
	got, err := ReadMemInfo()
	if err != nil {
		t.Fatal(err)
	}
	if got.Total == 0 || got.Available == 0 || got.Available > got.Total {
		t.Fatalf("implausible reading %+v", got)
	}
}
