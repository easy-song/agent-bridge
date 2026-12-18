package board

import (
	"errors"
	"testing"
)

func TestSettingsUpgradeAndConflicts(t *testing.T) {
	b := testBoard(t, "")
	job := enqueue(t, b, sample())
	if _, err := b.db.Exec("DROP TABLE agent_settings; ALTER TABLE tasks DROP COLUMN launch_mode"); err != nil {
		t.Fatal(err)
	}
	other, err := Open(b.Dir)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	if task, err := other.Get(job.ID); err != nil || task.Launch != "" || task.Write {
		t.Fatal(task, err)
	}
	if err := other.SaveSettings([]Settings{{Agent: "claude", Model: " custom ", Mode: "read"}}); err != nil {
		t.Fatal(err)
	}
	err = b.SaveSettings([]Settings{{Agent: "agy", FullAccess: true}, {Agent: "claude", Revision: 0}})
	if !errors.Is(err, ErrSettingsConflict) {
		t.Fatal(err)
	}
	saved, err := b.Settings()
	if err != nil || saved["agy"].FullAccess || saved["claude"].Model != "custom" || saved["claude"].Revision != 1 {
		t.Fatal(saved, err)
	}
}
