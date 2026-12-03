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

const vmStatFixture = `Mach Virtual Memory Statistics: (page size of 16384 bytes)
Pages free:                                     5024.
Pages active:                                 659270.
Pages inactive:                               657642.
Pages speculative:                              1073.
Pages throttled:                                   0.
Pages wired down:                             212767.
Pages purgeable:                               15727.
"Translation faults":                     4805264251.
Pages copy-on-write:                       479027056.
`

func TestParseVmStat(t *testing.T) {
	const total = 34359738368
	got, err := parseVmStat([]byte(vmStatFixture), total)
	if err != nil {
		t.Fatal(err)
	}
	// free + inactive + purgeable + speculative, times the page size.
	want := MemInfo{Total: total, Available: (5024 + 657642 + 15727 + 1073) * 16384}
	if got != want {
		t.Fatalf("got %+v, want %+v", got, want)
	}
}

func TestParseVmStat_4KPages(t *testing.T) {
	in := "Mach Virtual Memory Statistics: (page size of 4096 bytes)\n" +
		"Pages free: 10.\nPages inactive: 20.\nPages speculative: 30.\nPages purgeable: 40.\n"
	got, err := parseVmStat([]byte(in), 1<<30)
	if err != nil {
		t.Fatal(err)
	}
	if got.Available != 100*4096 {
		t.Fatalf("available = %d, want %d", got.Available, 100*4096)
	}
}

func TestParseVmStat_NoPageSizeFails(t *testing.T) {
	if _, err := parseVmStat([]byte("Pages free: 10.\n"), 1<<30); err == nil {
		t.Fatal("want an error without a page size")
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
