package channel

import (
	"encoding/json"
	"os"
	"path/filepath"
)

// PluginID is the Reck plugin in the Reck marketplace, as --channels and
// the managed-settings allowlist name it.
const PluginID = "reck@reck"

// ReadInboxTool is read_inbox as Claude Code names the plugin's tool.
const ReadInboxTool = "mcp__plugin_reck_reck__read_inbox"

// TellOrchestratorTool is tell_orchestrator as Claude Code names it.
const TellOrchestratorTool = "mcp__plugin_reck_reck__tell_orchestrator"

// ChannelsFlag are the arguments that start a Claude chat with the Reck
// channel. Both tools are allowed up front: read_inbox only reads the
// chat's own inbox, and a permission prompt for every notice would defeat
// it; tell_orchestrator only asks, and the orchestrator asks the user
// before acting on a request. One comma-separated value: --allowedTools
// takes several, and would swallow what follows it.
var ChannelsFlag = []string{"--channels", "plugin:" + PluginID, "--allowedTools", ReadInboxTool + "," + TellOrchestratorTool}

// PluginInstalled reports whether Claude Code on this machine has the Reck
// plugin installed (home is the user's home directory).
func PluginInstalled(home string) bool {
	raw, err := os.ReadFile(filepath.Join(home, ".claude", "plugins", "installed_plugins.json"))
	if err != nil {
		return false
	}
	var f struct {
		Plugins map[string]json.RawMessage `json:"plugins"`
	}
	if json.Unmarshal(raw, &f) != nil {
		return false
	}
	_, ok := f.Plugins[PluginID]
	return ok
}
