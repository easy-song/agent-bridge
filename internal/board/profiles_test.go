package board

import (
	"encoding/json"
	"maps"
	"testing"
)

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
	if codex.DefaultProfile != "standard" || len(codex.Profiles) != 3 || codex.Profiles["standard"].Model != "kept" || codex.Mode != "read" || codex.Profiles["lite"] != (Profile{"kept", "low"}) {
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
	if e != nil || got.Profiles["standard"].Model != "kept" || got.DefaultProfile != "custom" || got.Model != "legacy" || got.Profiles["custom"].Effort != "medium" {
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

func TestProfileCatalogMigration(t *testing.T) {
	b := testBoard(t, "")
	cfg, err := b.Settings()
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range cfg {
		if s.DefaultProfile != "standard" || s.Profiles["lite"].Effort != "low" || len(s.Profiles) != 3 {
			t.Fatal(s)
		}
	}
	_, err = b.db.Exec(`INSERT INTO agent_settings VALUES('agy','normal','high','read',0,4);
 INSERT INTO agent_profiles VALUES('agy','fast','{"fast":{"model":"normal","effort":"high"},"deep":{"model":"think"},"custom":{"model":"test"}}',4)`)
	if err != nil {
		t.Fatal(err)
	}
	s, err := loadSettings(b.db, "agy")
	if err != nil || s.DefaultProfile != "standard" || s.Model != "normal" || s.Effort != "high" || s.Profiles["lite"] != (Profile{"normal", "low"}) || len(s.Profiles) != 4 {
		t.Fatal(s, err)
	}
	s.DefaultProfile = "custom"
	s.Profiles["lite"] = Profile{"small", "low"}
	if err := b.SaveSettings([]Settings{s}); err != nil {
		t.Fatal(err)
	}
	var raw string
	var stored map[string]Profile
	if err := b.db.QueryRow("SELECT profiles FROM agent_profiles WHERE agent='agy'").Scan(&raw); err != nil || json.Unmarshal([]byte(raw), &stored) != nil || stored["fast"] != s.Profiles["standard"] {
		t.Fatal("older clients need the fast alias", raw, err)
	}
	got, err := loadSettings(b.db, "agy")
	if err != nil || got.DefaultProfile != "custom" || !maps.Equal(got.Profiles, s.Profiles) {
		t.Fatal(got, err)
	}
	legacy, err := got.FallbackProfile("fast")
	if err != nil || legacy.DefaultProfile != "standard" || legacy.Model != "normal" {
		t.Fatal(legacy, err)
	}
	delete(got.Profiles, "lite")
	if b.SaveSettings([]Settings{got}) == nil {
		t.Fatal("accepted deletion of a built-in profile")
	}
}

func TestLegacyCustomProfileNames(t *testing.T) {
	b := testBoard(t, "")
	legacy := Settings{Agent: "claude", DefaultProfile: "standard", Profiles: map[string]Profile{
		"fast": {Model: "original"}, "deep": {Model: "reasoning"},
		"standard": {Model: "custom"}, "standard-legacy": {Model: "keep"},
		"lite": {Model: "my-lite", Effort: "medium"},
	}}
	if err := b.SaveSettings([]Settings{legacy}); err != nil {
		t.Fatal(err)
	}
	got, err := loadSettings(b.db, "claude")
	if err != nil || got.Model != "custom" || got.DefaultProfile != "standard-legacy-2" || got.Profiles["standard"].Model != "original" || got.Profiles["standard-legacy"].Model != "keep" || got.Profiles["lite"] != legacy.Profiles["lite"] {
		t.Fatal(got, err)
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
