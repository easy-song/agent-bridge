package board

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func testBoard(t testing.TB, config string) *Board {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "data")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if config != "" {
		if err := os.WriteFile(filepath.Join(dir, "policy.json"), []byte(config), 0600); err != nil {
			t.Fatal(err)
		}
	}
	b, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { b.Close() })
	return b
}
func sample() Spec { return Spec{Agent: "codex", Prompt: "hello"} }

func TestQuotaReservesCompletion(t *testing.T) {
	b := testBoard(t, `{"database_mb":8}`)
	count := 0
	for ; count < 20; count++ {
		_, err := b.Submit([]Spec{sample()})
		if err != nil {
			if !strings.Contains(err.Error(), "quota") {
				t.Fatal(err)
			}
			break
		}
	}
	if count < 2 || count >= 8 {
		t.Fatalf("admitted %d", count)
	}
	for i := 0; i < count; i++ {
		job, err := b.Claim()
		if err != nil || job.ID == "" {
			t.Fatal(i, err)
		}
		if err = b.Complete(job.ID, strings.Repeat("a", MiB), "", false); err != nil {
			t.Fatal(err)
		}
	}
	s, err := b.Storage()
	if err != nil || s.Live >= 8*MiB || s.Tasks != count || s.Messages != count {
		t.Fatal(s, err)
	}
	t.Logf("%d pending, %d bytes live, %d results", count, s.Live, s.Messages)
}

func TestRetentionAndLowDisk(t *testing.T) {
	b := testBoard(t, `{"tasks":3,"messages":2,"events":5,"database_mb":8}`)
	for i := 0; i < 65; i++ {
		if _, err := b.Submit([]Spec{sample()}); err != nil {
			t.Fatal(i, err)
		}
		job, err := b.Claim()
		if err != nil {
			t.Fatal(err)
		}
		if err = b.Complete(job.ID, strings.Repeat("b", 64000), "", false); err != nil {
			t.Fatal(err)
		}
	}
	before, err := b.Storage()
	if err != nil {
		t.Fatal(err)
	}
	if before.Tasks > 12 {
		t.Fatal("automatic prune did not run", before)
	}
	if err = b.GC(); err != nil {
		t.Fatal(err)
	}
	s, err := b.Storage()
	if err != nil || s.Tasks != 3 || s.Messages != 2 || s.Events != 5 {
		t.Fatal(s, err)
	}
	t.Logf("before GC: %+v, after GC: %+v", before, s)
	b.Policy.MinFreeMB = 1 << 30
	if _, err = b.Submit([]Spec{sample()}); err == nil || !strings.Contains(err.Error(), "reserve") {
		t.Fatal(err)
	}
}

func TestPinnedWAL(t *testing.T) {
	b := testBoard(t, `{"database_mb":8}`)
	reader, err := Open(b.Dir)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	rows, err := reader.db.Query("SELECT * FROM limits")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	if !rows.Next() {
		t.Fatal(rows.Err())
	}
	for i := 0; i < 3000; i++ {
		err = b.Capacity("codex", 1+i%2)
		if err != nil {
			break
		}
	}
	if err == nil || !strings.Contains(err.Error(), "WAL is pinned") {
		t.Fatal(err)
	}
	rows.Close()
	if err = b.Capacity("codex", 1); err != nil {
		t.Fatal(err)
	}
}
