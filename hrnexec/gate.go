package hrnexec

import (
	"encoding/json"
	"slices"

	"github.com/cristiangirlea/adanext-ada/internal/jsonobject"
)

// gateAvailable checks the selected backend only. Neither the backend nor the
// mode may change to obtain a gate. Older peers omit command_gate_modes.
func gateAvailable(data []byte, task Task) bool {
	if task.Backend == "" || (task.Skills != nil && *task.Skills) {
		return false
	}
	hello, err := jsonobject.Fields(data, nil)
	var backends []json.RawMessage
	if err != nil || json.Unmarshal(hello["backends"], &backends) != nil {
		return false
	}
	found := false
	for _, raw := range backends {
		fields, err := jsonobject.Fields(raw, nil)
		var name string
		if err != nil || json.Unmarshal(fields["name"], &name) != nil {
			return false
		}
		if name != task.Backend {
			continue
		}
		if found || string(fields["available"]) != "true" {
			return false
		}
		for _, key := range []string{"modes", "command_gate_modes"} {
			var modes []string
			if json.Unmarshal(fields[key], &modes) != nil || !slices.Contains(modes, task.Mode) {
				return false
			}
		}
		found = true
	}
	return found
}

func gateConfirmed(data []byte, task Task) bool {
	accepted, err := jsonobject.Fields(data, nil)
	if err != nil {
		return false
	}
	requested, err := jsonobject.Fields(accepted["requested"], nil)
	var backend, mode string
	return err == nil && string(requested["command_gate"]) == "true" &&
		json.Unmarshal(requested["backend"], &backend) == nil && backend == task.Backend &&
		json.Unmarshal(requested["mode"], &mode) == nil && mode == task.Mode
}
