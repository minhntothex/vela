package storage

import "testing"

func TestHistoryExcludesLoopRecords(t *testing.T) {
	r := newLoopRun(t, loopSteps(false))
	c := r.atLimit("CHANGES", "CHANGES")
	check := func() {
		t.Helper()
		page, err := r.s.ListRuns(t.Context(), HistoryFilter{})
		requireOK(t, err)
		if len(page.Items) != 1 || page.Items[0].CompletedSteps != 4 || page.Items[0].TotalSteps != 5 {
			t.Fatalf("history: %+v", page.Items)
		}
	}
	check()
	requireOK(t, r.s.ContinuePastLimit(t.Context(), r.id, limitStep, c.LastSequence))
	check()
}

func TestHistoryNamesLoopSteps(t *testing.T) {
	current := func(r *loopRun) [2]string {
		t.Helper()
		page, err := r.s.ListRuns(t.Context(), HistoryFilter{})
		requireOK(t, err)
		return [2]string{page.Items[0].CurrentStepID, page.Items[0].CurrentStepName}
	}
	expect := func(r *loopRun, id, name string) {
		t.Helper()
		if got := current(r); got != [2]string{id, name} {
			t.Errorf("got %q, want %q and %q", got, id, name)
		}
	}
	loop := newLoopRun(t, loopSteps(false))
	loop.run("")
	loop.run("CHANGES")
	expect(loop, "work-r2", "work · round 2")
	loop.run("")
	loop.run("CHANGES")
	requireOK(t, loop.s.FinishPending(t.Context(), loop.id, limitStep, Paused))
	expect(loop, limitStep, "fix result")

	// Without loops, an ID that looks like a round is the user's own.
	d := loopSteps(false)
	d.Loops = nil
	d.Steps[1].ID = "work-r2"
	plain := newLoopRun(t, d)
	plain.run("")
	expect(plain, "work-r2", "")
}
