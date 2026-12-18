package desktop

import (
	"encoding/json"
	"errors"
	"runtime"
	"strings"
	"testing"
)

func TestPickWorkspace(t *testing.T) {
	service := NewService(func() (string, error) { return "/workspace", nil })
	if path, err := service.PickWorkspace(); err != nil || path != "/workspace" {
		t.Fatal(path, err)
	}
	service = NewService(func() (string, error) { return "private", errors.New("private") })
	if path, err := service.PickWorkspace(); path != "" || err == nil || strings.Contains(err.Error(), "private") {
		t.Fatal("picker leaked error details")
	}
}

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
