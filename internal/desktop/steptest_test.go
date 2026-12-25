package desktop

import "testing"

func TestFormatNotificationBodyStepTest(t *testing.T) {
	got := formatNotificationBody("completed", "r1", RunDescriptor{
		WorkflowName: "Feature Flow",
		ProjectName:  "atlas",
		TestStep:     "fix",
	})
	if got != "Test of step fix · atlas" {
		t.Fatalf("completed test body = %q", got)
	}
	gotFail := formatNotificationBody("failed", "r1", RunDescriptor{
		WorkflowName:  "Feature Flow",
		ProjectName:   "atlas",
		TestStep:      "fix",
		FailureReason: "exit status 1",
	})
	if gotFail != "Test of step fix · atlas · exit status 1" {
		t.Fatalf("failed test body = %q", gotFail)
	}
	plain := formatNotificationBody("completed", "r2", RunDescriptor{
		WorkflowName: "Feature Flow",
		ProjectName:  "atlas",
	})
	if plain != "Feature Flow · atlas" {
		t.Fatalf("plain body = %q", plain)
	}
}
