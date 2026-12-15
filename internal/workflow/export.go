package workflow

import "go.yaml.in/yaml/v3"

// Marshal exports a validated definition as V1 YAML. Formatting and comments
// from the original source are not part of the workflow definition.
func Marshal(d Definition) ([]byte, error) {
	if err := d.Validate(); err != nil {
		return nil, err
	}
	return yaml.Marshal(d)
}
