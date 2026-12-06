package store

import (
	"testing"
	"time"

	"github.com/mistergregg/unire/internal/errlog"
)

func TestErrorsGroupReopenAndPrune(t *testing.T) {
	st, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	now := time.Unix(1_000_000, 0)
	st.now = func() time.Time { return now }
	e := errlog.Entry{Source: "agent", Message: "exit status 143", Where: "agent claude"}
	for i := 0; i < 3; i++ {
		if err := st.RecordError(e, "fp1"); err != nil {
			t.Fatal(err)
		}
	}
	rows, _ := st.Errors("")
	if len(rows) != 1 || rows[0].Count != 3 || rows[0].Status != ErrNew {
		t.Fatalf("rows = %+v", rows)
	}
	if n, _ := st.CountNewErrors(); n != 1 {
		t.Fatalf("new = %d", n)
	}
	id := rows[0].ID
	if err := st.SetErrorStatus(id, ErrFixed); err != nil {
		t.Fatal(err)
	}
	if n, _ := st.CountNewErrors(); n != 0 {
		t.Fatalf("new after fixed = %d", n)
	}
	_ = st.RecordError(e, "fp1")
	rows, _ = st.Errors("new")
	if len(rows) != 1 || rows[0].Reopened != 1 || rows[0].Count != 4 {
		t.Fatalf("after coming back: %+v", rows)
	}
	// A seen error stays seen when it repeats.
	_ = st.SetErrorStatus(id, ErrSeen)
	_ = st.RecordError(e, "fp1")
	if rows, _ = st.Errors("seen"); len(rows) != 1 {
		t.Fatalf("seen error changed: %+v", rows)
	}
	if err := st.SetErrorStatus(id, "bogus"); err == nil {
		t.Error("bad status accepted")
	}
	if err := st.SetErrorStatus(999, ErrSeen); err != ErrNoError {
		t.Errorf("missing id = %v", err)
	}
	_ = st.RecordError(errlog.Entry{Source: "server", Message: "newer"}, "fp2")
	now = now.Add(time.Hour)
	_ = st.RecordError(errlog.Entry{Source: "server", Message: "newest"}, "fp3")
	if err := st.PruneErrors(now.Unix()); err != nil {
		t.Fatal(err)
	}
	if rows, _ = st.Errors(""); len(rows) != 1 || rows[0].Message != "newest" {
		t.Fatalf("after prune: %+v", rows)
	}
}
