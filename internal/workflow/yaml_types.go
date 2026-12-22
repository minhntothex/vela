package workflow

import (
	"fmt"

	"go.yaml.in/yaml/v3"
)

// Check node types where go-yaml's typed decoder can drop a null element
// or truncate a float to an integer. Leave field and shape errors to it.
func checkYAMLTypes(root *yaml.Node) error {
	return checkFields(root, func(key string, value *yaml.Node) error {
		if key != "steps" {
			return nil
		}
		return checkSequence("steps", value, func(step *yaml.Node) error {
			return checkFields(step, func(key string, value *yaml.Node) error {
				switch key {
				case "when":
					if value.Kind != yaml.SequenceNode || len(value.Content) == 0 {
						return fmt.Errorf("line %d: when requires a nonempty sequence", value.Line)
					}
					return checkSequence(key, value, func(condition *yaml.Node) error {
						if condition.Kind != yaml.MappingNode {
							return fmt.Errorf("line %d: condition requires a mapping", condition.Line)
						}
						return checkFields(condition, func(field string, value *yaml.Node) error {
							if (field == "ref" || field == "test" || field == "value") && (value.Kind != yaml.ScalarNode || value.ShortTag() != "!!str") {
								return fmt.Errorf("line %d: condition %s requires a string", value.Line, field)
							}
							return nil
						})
					})
				case "args", "evidence":
					return checkSequence(key, value, nil)
				case "accepted_exit_codes":
					return checkSequence(key, value, func(code *yaml.Node) error {
						return checkInteger(key, code)
					})
				case "retry":
					return checkFields(value, func(key string, value *yaml.Node) error {
						if key == "max_attempts" {
							return checkInteger(key, value)
						}
						return nil
					})
				}
				return nil
			})
		})
	})
}

func checkSequence(field string, node *yaml.Node, check func(*yaml.Node) error) error {
	if node.Kind != yaml.SequenceNode {
		return nil
	}
	for i, item := range node.Content {
		value := dereference(item)
		if value.ShortTag() == "!!null" {
			return fmt.Errorf("line %d: %s element %d cannot be null", item.Line, field, i+1)
		}
		if check != nil {
			if err := check(value); err != nil {
				return err
			}
		}
	}
	return nil
}

func checkInteger(field string, node *yaml.Node) error {
	if node.Kind != yaml.ScalarNode || node.ShortTag() != "!!int" {
		return fmt.Errorf("line %d: %s requires a YAML integer", node.Line, field)
	}
	return nil
}

func dereference(node *yaml.Node) *yaml.Node {
	if node.Kind == yaml.AliasNode {
		return node.Alias
	}
	return node
}

// A mapping may include fields from a merge alias or a sequence of merges.
// Visit each source once. The strict decoder remains responsible for
// rejecting malformed merges and cycles.
func checkFields(node *yaml.Node, check func(string, *yaml.Node) error) error {
	seen := make(map[*yaml.Node]bool)
	var visit func(*yaml.Node) error
	visit = func(node *yaml.Node) error {
		node = dereference(node)
		if seen[node] {
			return nil
		}
		seen[node] = true
		switch node.Kind {
		case yaml.SequenceNode:
			for _, source := range node.Content {
				if err := visit(source); err != nil {
					return err
				}
			}
		case yaml.MappingNode:
			for i := 0; i < len(node.Content); i += 2 {
				key, value := dereference(node.Content[i]), node.Content[i+1]
				if key.ShortTag() == "!!merge" {
					if err := visit(value); err != nil {
						return err
					}
				} else if err := check(key.Value, dereference(value)); err != nil {
					return err
				}
			}
		}
		return nil
	}
	return visit(node)
}
