package pty

import (
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"testing"
)

func TestScopeCgroupPath(t *testing.T) {
	const id = "p_0123456789ab"
	for _, tc := range []struct {
		name, file, want string
		ok               bool
	}{
		{"new slice", "0::/user.slice/user-1000.slice/user@1000.service/reck.slice/reck-chats.slice/reck-pane-" + id + ".scope\n",
			"/user.slice/user-1000.slice/user@1000.service/reck.slice/reck-chats.slice/reck-pane-" + id + ".scope", true},
		{"old place", "0::/user.slice/user-1000.slice/user@1000.service/app.slice/reck-pane-" + id + ".scope\n",
			"/user.slice/user-1000.slice/user@1000.service/app.slice/reck-pane-" + id + ".scope", true},
		{"daemon cgroup", "0::/user.slice/user-1000.slice/user@1000.service/app.slice/reck-stationd.service\n", "", false},
		{"other pane", "0::/x/reck-pane-p_ffffffffffff.scope\n", "", false},
		{"id that ends in this one", "0::/x/reck-pane-xp_0123456789ab.scope\n", "", false},
		{"v1 only", "12:memory:/x/reck-pane-" + id + ".scope\n", "", false},
		{"traversal", "0::/x/../reck-pane-" + id + ".scope\n", "", false},
	} {
		got, ok := scopeCgroupPath([]byte(tc.file), id)
		if got != tc.want || ok != tc.ok {
			t.Errorf("%s: got %q %v, want %q %v", tc.name, got, ok, tc.want, tc.ok)
		}
	}
}

func TestMemStatField(t *testing.T) {
	stat := []byte("anon 1000\nfile 5000\ninactive_file 3000\nactive_file 2000\n")
	if n, ok := memStatField(stat, "inactive_file"); !ok || n != 3000 {
		t.Fatalf("inactive_file = %d %v", n, ok)
	}
	if _, ok := memStatField(stat, "nope"); ok {
		t.Fatal("missing field found")
	}
}

// The working set of a holder pane's scope comes from its cgroup; a pane
// outside its own scope falls back to the RSS sum.
func TestScopeMemory_readsWorkingSetOfThePanesScope(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("cgroups are Linux only")
	}
	root := t.TempDir()
	oldProc, oldCg := procRoot, cgroupRoot
	procRoot, cgroupRoot = filepath.Join(root, "proc"), filepath.Join(root, "cg")
	t.Cleanup(func() { procRoot, cgroupRoot = oldProc, oldCg })
	const id, pid = "p_0123456789ab", 4242
	rel := "user.slice/reck-chats.slice/reck-pane-" + id + ".scope"
	write := func(p, s string) {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(procRoot, strconv.Itoa(pid), "cgroup"), "0::/"+rel+"\n")
	write(filepath.Join(cgroupRoot, rel, "memory.current"), "500000000\n")
	write(filepath.Join(cgroupRoot, rel, "memory.stat"), "anon 300000000\ninactive_file 100000000\n")
	if n, ok := scopeMemory(pid, id); !ok || n != 400000000 {
		t.Fatalf("scopeMemory = %d %v, want 400000000", n, ok)
	}
	if _, ok := scopeMemory(pid, "p_ffffffffffff"); ok {
		t.Fatal("another pane's scope was read")
	}
	if _, ok := scopeMemory(pid+1, id); ok {
		t.Fatal("a pid without a cgroup file was read")
	}
}
