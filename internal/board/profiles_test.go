package board

import "testing"

func TestLegacySettingsAndProfileUpdates(t *testing.T) {
	b := testBoard(t, "")
	if _, err := b.db.Exec("INSERT INTO agent_settings VALUES('codex','kept','high','read',0,4)"); err != nil {
		t.Fatal(err)
	}
	cfg, e := b.Settings()
	if e != nil {
		t.Fatal(e)
	}
	codex := cfg["codex"]
	if codex.DefaultProfile != "fast" || len(codex.Profiles) != 2 || codex.Profiles["fast"].Model != "kept" || codex.Mode != "read" {
		t.Fatal(codex)
	}
	codex.DefaultProfile = "custom"
	codex.Profiles["custom"] = Profile{Model: "custom", Effort: "xhigh"}
	if e = b.SaveSettings([]Settings{codex}); e != nil {
		t.Fatal(e)
	}
	if e = b.SaveSettings([]Settings{{Agent: "codex", Revision: 5, Model: "legacy", Effort: "medium", Mode: "read"}}); e != nil {
		t.Fatal(e)
	}
	cfg, e = b.Settings()
	got := cfg["codex"]
	if e != nil || got.Profiles["fast"].Model != "kept" || got.DefaultProfile != "custom" || got.Model != "legacy" || got.Profiles["custom"].Effort != "medium" {
		t.Fatal(got, e)
	}
	for _, test := range []Profile{{Model: "--invalid"}, {Effort: "oops"}} {
		got.Profiles["bad"] = test
		if b.SaveSettings([]Settings{got}) == nil {
			t.Fatal("bad inactive profile accepted")
		}
	}
	delete(got.Profiles, "bad")
	delete(got.Profiles, "custom")
	if b.SaveSettings([]Settings{got}) == nil {
		t.Fatal("deleted active default")
	}
}

func TestExactTaskBinding(t *testing.T) {
	b := testBoard(t, "")
	first := enqueue(t, b, sample())
	second := enqueue(t, b, sample())
	for i, item := range []Summary{first, second} {
		take(t, b, item.ID)
		if e := b.BindProcess(item.ID, 10001+i); e != nil {
			t.Fatal(e)
		}
	}
	if e := b.Remember(first.ID, "session-a"); e != nil {
		t.Fatal(e)
	}
	if b.RunningTask("codex", "", 10001) != first.ID || b.RunningTask("codex", "session-a", 0) != first.ID || b.RunningTask("codex", "", 10002) != second.ID {
		t.Fatal("binding failed")
	}
	if b.RunningTask("codex", "session-a", 10002) != "" || b.RunningTask("codex", "", 0) != "" || b.RunningTask("agy", "", 10001) != "" {
		t.Fatal("matched ambiguous or unknown caller")
	}
	if e := b.Complete(first.ID, "ok", "", false); e != nil {
		t.Fatal(e)
	}
	if b.RunningTask("codex", "session-a", 10001) != "" {
		t.Fatal("stale binding")
	}
}
