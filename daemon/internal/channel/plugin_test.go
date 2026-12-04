package channel

import (
	"os"
	"path/filepath"
	"testing"
)

func TestPluginInstalled(t *testing.T) {
	home := t.TempDir()
	if PluginInstalled(home) {
		t.Fatal("no plugins file: not installed")
	}
	dir := filepath.Join(home, ".claude", "plugins")
	_ = os.MkdirAll(dir, 0o700)
	write := func(s string) { _ = os.WriteFile(filepath.Join(dir, "installed_plugins.json"), []byte(s), 0o600) }
	write(`{"version":2,"plugins":{"ponytail@ponytail":[{}]}}`)
	if PluginInstalled(home) {
		t.Error("another plugin is not ours")
	}
	write(`{"version":2,"plugins":{"reck@reck":[{"scope":"user"}]}}`)
	if !PluginInstalled(home) {
		t.Error("installed")
	}
}
