package adapters

import (
	"errors"
	"regexp"
)

var modelID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:/-]*(\[1m\])?$`)

// ValidateOptions also checks stored profiles before launch. Empty values defer to the CLI.
func ValidateOptions(agent, model, effort string) error {
	if model != "" && !modelID.MatchString(model) {
		return errors.New("Enter a model ID or alias without spaces or leading flags.")
	}
	// Codex 0.179.0 advertises these four levels across its bundled models.
	switch effort {
	case "", "low", "medium", "high", "xhigh":
		return nil
	case "max":
		if agent == "claude" {
			return nil
		}
	}
	return errors.New("Unsupported effort for this agent. Edit the profile or use the CLI default.")
}
