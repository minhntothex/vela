package workflow

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func TestDescription(t *testing.T) {
	source := "version: 1\nname: Review\ndescription: %s\nsteps:\n  - {id: plan, type: command, executable: \"true\"}\n"
	// The limit counts characters, not bytes.
	longest := strings.Repeat("é", MaxDescriptionRunes)
	d, err := Parse(strings.NewReader(fmt.Sprintf(source, longest)))
	if err != nil || d.Description != longest {
		t.Fatal(err)
	}
	data, err := Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	if again, err := Parse(bytes.NewReader(data)); err != nil || again.Description != longest {
		t.Fatal("description did not survive YAML", err)
	}
	for _, refused := range []string{longest + "é", "[a]", "5"} {
		if _, err := Parse(strings.NewReader(fmt.Sprintf(source, refused))); err == nil {
			t.Fatalf("accepted %.20q", refused)
		}
	}
}

// A workflow without a description keeps the stored bytes and the JSON that
// earlier versions wrote, so its versions keep their review digest.
func TestNoDescriptionKeepsStoredBytes(t *testing.T) {
	d := Definition{Version: 1, Name: "Review", Steps: []Step{{ID: "plan", Type: Command, Executable: "true"}}}
	data, err := Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "version: 1\nname: Review\nsteps:\n    - id: plan\n      type: command\n      executable: \"true\"\n" {
		t.Fatalf("YAML %q", data)
	}
	data, err = json.Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != `{"Version":1,"Name":"Review","Inputs":null,"Steps":[{"ID":"plan","Type":"command","Disabled":false,"Timeout":0,"Retry":null,"Outputs":null,"Agent":"","Profile":"","Prompt":"","PromptFile":"","Executable":"true","Args":null,"AcceptedExitCodes":null,"Action":"","Target":"","Reason":"","Evidence":null}]}` {
		t.Fatalf("JSON %q", data)
	}
}
