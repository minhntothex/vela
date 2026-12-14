package desktop

import (
	"encoding/json"
	"runtime"
	"testing"
)

func TestInfo(t *testing.T) {
	data, err := json.Marshal((&Service{}).Info())
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]string
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatal(err)
	}
	if got["platform"] != runtime.GOOS || got["architecture"] != runtime.GOARCH {
		t.Fatalf("unexpected desktop info: %s", data)
	}
}
