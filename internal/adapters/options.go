package adapters

import (
	"errors"
	"regexp"
	"strconv"
	"strings"
)

var modelID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:/-]*(\[1m\])?$`)

// QuoteList lists names that come from a configuration file, quoted so that a
// name cannot pass for other words of the sentence around it.
func QuoteList(names []string) string {
	quoted := make([]string, len(names))
	for i, name := range names {
		quoted[i] = strconv.Quote(name)
	}
	return strings.Join(quoted, ", ")
}

// ValidateOptions also checks stored profiles before launch. Empty values defer to the CLI,
// except for agy where both model and effort are required.
func ValidateOptions(agent, model, effort string) error {
	if agent == "agy" {
		if model == "" {
			return errors.New("Choose a model for Antigravity.")
		}
		if !modelID.MatchString(model) {
			return errors.New("Enter a model ID or alias without spaces or leading flags.")
		}
		switch effort {
		case "low", "medium", "high", "xhigh":
			return nil
		default:
			return errors.New("Choose an effort for Antigravity: low, medium, high or xhigh.")
		}
	}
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
