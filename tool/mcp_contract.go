package tool

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/cristiangirlea/adanext-ada/internal/jsonobject"
)

// MCPContracts is omitted for legacy servers. A present entry must be an
// object, including when decoded directly from an operator's settings.
type MCPContracts map[string]MCPContract

func (contracts *MCPContracts) UnmarshalJSON(data []byte) error {
	entries, err := jsonobject.Fields(data, nil)
	if err != nil || len(entries) == 0 {
		return invalidContract
	}
	parsed := make(MCPContracts, len(entries))
	for name, raw := range entries {
		fields, err := jsonobject.Fields(raw, nil, "description", "unsigned", "booleans", "choices")
		if err != nil {
			return invalidContract
		}
		if _, err = jsonobject.Fields(fields["choices"], nil); err != nil {
			return invalidContract
		}
		var spec MCPContract
		if json.Unmarshal(raw, &spec) != nil || spec.validate() != nil {
			return invalidContract
		}
		parsed[name] = spec
	}
	*contracts = parsed
	return nil
}

func (contracts MCPContracts) clone() MCPContracts {
	if contracts == nil {
		return nil
	}
	frozen := make(MCPContracts, len(contracts))
	for name, spec := range contracts {
		choices := make(map[string][]string, len(spec.Choices))
		for key, options := range spec.Choices {
			choices[key] = slices.Clone(options)
		}
		spec.Choices = choices
		spec.Unsigned = slices.Clone(spec.Unsigned)
		spec.Booleans = slices.Clone(spec.Booleans)
		frozen[name] = spec
	}
	return frozen
}

// MCPContract pins one tool's exact description and the complete set of
// structured result fields that may reach the model.
type MCPContract struct {
	Description string              `json:"description"`
	Unsigned    []string            `json:"unsigned"`
	Booleans    []string            `json:"booleans"`
	Choices     map[string][]string `json:"choices"`
}

var contractField = regexp.MustCompile("^[A-Za-z_][A-Za-z0-9_]{0,63}$")
var invalidContract = errors.New("invalid MCP contract: specify a description and distinct typed fields with nonempty choices")
var invalidReport = errors.New("MCP structured result does not match the approved fields")

func (c MCPContract) validate() error {
	if strings.TrimSpace(c.Description) == "" {
		return invalidContract
	}
	names := make(map[string]bool)
	claim := func(name string) bool {
		if !contractField.MatchString(name) || names[name] {
			return false
		}
		names[name] = true
		return true
	}
	for _, group := range [][]string{c.Unsigned, c.Booleans} {
		for _, name := range group {
			if !claim(name) {
				return invalidContract
			}
		}
	}
	for name, options := range c.Choices {
		if !claim(name) || len(options) == 0 {
			return invalidContract
		}
		used := make(map[string]bool)
		for _, value := range options {
			if strings.TrimSpace(value) == "" || used[value] {
				return invalidContract
			}
			used[value] = true
		}
	}
	if len(names) == 0 {
		return invalidContract
	}
	return nil
}

func (cfg MCPConfig) validateContracts() error {
	if cfg.Contracts == nil {
		return nil
	}
	if cfg.URL == "" || cfg.Effect != Read || len(cfg.Contracts) == 0 || len(cfg.Contracts) != len(cfg.Tools) {
		return errors.New("MCP contracts require one entry per configured read-only HTTP tool")
	}
	for _, name := range cfg.Tools {
		contract, ok := cfg.Contracts[name]
		if !ok {
			return fmt.Errorf("MCP tool %q needs a contract", name)
		}
		if err := contract.validate(); err != nil {
			return fmt.Errorf("MCP tool %q: %w", name, err)
		}
	}
	return nil
}

// Build a new object from checked values. Never include remote text, field
// names, or parser diagnostics in a rejection.
func (c MCPContract) report(data json.RawMessage) (string, error) {
	fields, err := jsonobject.Fields(data, nil)
	if err != nil || len(fields) != len(c.Unsigned)+len(c.Booleans)+len(c.Choices) {
		return "", invalidReport
	}
	out := make(map[string]any, len(fields))
	for _, name := range c.Unsigned {
		var value uint64
		if json.Unmarshal(fields[name], &value) != nil {
			return "", invalidReport
		}
		out[name] = value
	}
	for _, name := range c.Booleans {
		var value bool
		if json.Unmarshal(fields[name], &value) != nil {
			return "", invalidReport
		}
		out[name] = value
	}
	for name, choices := range c.Choices {
		var value string
		if json.Unmarshal(fields[name], &value) != nil || !slices.Contains(choices, value) {
			return "", invalidReport
		}
		out[name] = value
	}
	encoded, err := json.Marshal(out)
	if err != nil {
		return "", invalidReport
	}
	return string(encoded), nil
}
