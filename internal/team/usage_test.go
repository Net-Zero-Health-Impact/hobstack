package team

import (
	"testing"
	"time"

	"hobstack/internal/runner"
	"hobstack/internal/store"
)

// the limits reported by a run are saved on the project's account (here Default = 0)
func TestRunSavesAccountUsage(t *testing.T) {
	f := setup(t)
	f.task(t, "A", f.rook, store.StatusQueued)
	mustReconcile(t, f)
	reset := time.Unix(1791556800, 0)
	f.fs.finish(f.fs.last(t, f.rook).ID, runner.Outcome{Status: store.RunDone, RateLimit: &runner.RateLimit{
		Status: "allowed_warning", FiveHourUsed: 0.82, FiveHourResets: reset, SevenDayUsed: 0.4,
	}})
	u, err := f.st.GetAccountUsage(0)
	if err != nil || u == nil || u.Status != "allowed_warning" || u.FiveHourUsed != 0.82 || !u.FiveHourResets.Equal(reset) {
		t.Fatalf("%+v %v", u, err)
	}
}

// a run without rate_limit_event does not erase the known limits
func TestRunWithoutRateLimitKeepsUsage(t *testing.T) {
	f := setup(t)
	if err := f.st.SaveAccountUsage(store.AccountUsage{AccountID: 0, Status: "allowed", FiveHourUsed: 0.3}); err != nil {
		t.Fatal(err)
	}
	f.task(t, "A", f.rook, store.StatusQueued)
	mustReconcile(t, f)
	f.fs.finish(f.fs.last(t, f.rook).ID, runner.Outcome{Status: store.RunDone})
	if u, _ := f.st.GetAccountUsage(0); u == nil || u.FiveHourUsed != 0.3 {
		t.Fatalf("%+v", u)
	}
}
