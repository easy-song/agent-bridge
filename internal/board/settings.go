package board

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"unicode"
)

// Store one bounded row per agent. No config watcher or additional daemon.
const settingsSchema = `CREATE TABLE IF NOT EXISTS agent_settings (
 agent TEXT PRIMARY KEY CHECK(agent IN ('codex','agy','claude')),
 model TEXT NOT NULL, effort TEXT NOT NULL, mode TEXT NOT NULL,
 full_access INTEGER NOT NULL, revision INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS agent_profiles(
 agent TEXT PRIMARY KEY, default_name TEXT NOT NULL, profiles TEXT NOT NULL, revision INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS model_changes(
 seq INTEGER PRIMARY KEY, task TEXT NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
 agent TEXT NOT NULL, profile TEXT NOT NULL, model TEXT NOT NULL, effort TEXT NOT NULL,
 reason TEXT NOT NULL, created INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS changes_by_task ON model_changes(task,seq);
CREATE TABLE IF NOT EXISTS execution_hosts(
 task TEXT PRIMARY KEY REFERENCES tasks(id) ON DELETE CASCADE,
 pid INTEGER NOT NULL UNIQUE
);
CREATE TRIGGER IF NOT EXISTS release_execution_host AFTER UPDATE OF state ON tasks
 WHEN old.state='running' AND new.state<>'running' BEGIN
 DELETE FROM execution_hosts WHERE task=new.id;
END;
CREATE TABLE IF NOT EXISTS task_runtime(
 task TEXT PRIMARY KEY REFERENCES tasks(id) ON DELETE CASCADE,
 input INTEGER NOT NULL DEFAULT 0,output INTEGER NOT NULL DEFAULT 0,
 reported INTEGER NOT NULL DEFAULT 0, elapsed INTEGER NOT NULL DEFAULT 0,
 retries INTEGER NOT NULL DEFAULT 0
);
`

type Profile struct {
	Model  string `json:"model"`
	Effort string `json:"effort"`
}

type Settings struct {
	DefaultProfile string             `json:"default_profile,omitempty"`
	Profiles       map[string]Profile `json:"profiles,omitempty"`
	Agent          string             `json:"agent"`
	Model          string             `json:"model"`
	Effort         string             `json:"effort"`
	Mode           string             `json:"mode"`
	FullAccess     bool               `json:"full_access"`
	Revision       int64              `json:"revision"`
}

var ErrSettingsConflict = errors.New("设置已在其他窗口更新，请重新打开设置")
var Efforts = map[string][]string{
	"codex":  {"none", "minimal", "low", "medium", "high", "xhigh", "max", "ultra", "persistent"},
	"agy":    {"low", "medium", "high", "xhigh"},
	"claude": {"low", "medium", "high", "xhigh", "max"},
}

func (s Settings) Validate() error {
	if !Agent(s.Agent) || s.Revision < 0 {
		return errors.New("无效的执行器或设置版本")
	}
	if s.Mode != "" && s.Mode != "read" && s.Mode != "edit" {
		return errors.New("不支持的权限模式")
	}
	if s.Effort != "" && !slices.Contains(Efforts[s.Agent], s.Effort) {
		return fmt.Errorf("%s 不支持该思考强度", s.Agent)
	}
	if len(s.Model) > 160 || strings.HasPrefix(s.Model, "-") || strings.IndexFunc(s.Model, unicode.IsControl) >= 0 {
		return errors.New("模型名称无效，请输入模型 ID")
	}
	return nil
}

func profileName(name string) string {
	if name == "fast" {
		return "standard"
	}
	return name
}

// Older catalogs could have a custom "standard" alongside the built-in "fast".
// Preserve both choices, including the active one, if their settings differ.
func (s *Settings) migrateProfiles() {
	if fast, ok := s.Profiles["fast"]; ok {
		if custom, exists := s.Profiles["standard"]; exists && custom != fast {
			key := "standard-legacy"
			for i := 2; ; i++ {
				if _, used := s.Profiles[key]; !used {
					break
				}
				key = fmt.Sprintf("standard-legacy-%d", i)
			}
			s.Profiles[key] = custom
			if s.DefaultProfile == "standard" {
				s.DefaultProfile = key
			}
		}
		s.Profiles["standard"] = fast
		delete(s.Profiles, "fast")
	}
	s.DefaultProfile = profileName(s.DefaultProfile)
	if _, ok := s.Profiles["lite"]; !ok && s.Profiles != nil {
		s.Profiles["lite"] = Profile{Model: s.Profiles["standard"].Model, Effort: "low"}
	}
}

// Migrate in memory on read. Only explicit settings saves change the database.
func loadSettings(db queryer, agent string) (Settings, error) {
	s := Settings{Agent: agent}
	var encoded string
	err := db.QueryRow(`SELECT s.model,s.effort,s.mode,s.full_access,s.revision,
 coalesce(p.default_name,''),coalesce(p.profiles,'')
 FROM agent_settings s LEFT JOIN agent_profiles p ON p.agent=s.agent AND p.revision=s.revision WHERE s.agent=?`, agent).
		Scan(&s.Model, &s.Effort, &s.Mode, &s.FullAccess, &s.Revision, &s.DefaultProfile, &encoded)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return s, err
	}
	if encoded != "" {
		if err = json.Unmarshal([]byte(encoded), &s.Profiles); err != nil {
			return s, err
		}
	} else {
		s.DefaultProfile = "standard"
		s.Profiles = map[string]Profile{"standard": {s.Model, s.Effort}, "deep": {s.Model, s.Effort}}
	}
	s.migrateProfiles()
	return s, s.validateProfiles()
}

func (s *Settings) validateProfiles() error {
	for _, key := range []string{"deep", "standard", "lite"} {
		if _, ok := s.Profiles[key]; !ok {
			return fmt.Errorf("缺少 %s 配置", key)
		}
	}
	for key, p := range s.Profiles {
		if len(key) == 0 || len(key) > 64 || strings.HasPrefix(key, "-") || strings.IndexFunc(key, unicode.IsSpace) >= 0 || strings.IndexFunc(key, unicode.IsControl) >= 0 {
			return errors.New("无效的配置名")
		}
		p.Model = strings.TrimSpace(p.Model)
		if err := (Settings{Agent: s.Agent, Model: p.Model, Effort: p.Effort}).Validate(); err != nil {
			return err
		}
		s.Profiles[key] = p
	}
	active, ok := s.Profiles[s.DefaultProfile]
	if !ok {
		return errors.New("默认配置不存在")
	}
	s.Model, s.Effort = active.Model, active.Effort
	return s.Validate()
}

// Resolve freezes a single choice. The full profile catalog never goes into a job.
func (s Settings) Resolve(name string) (Settings, error) {
	if name == "" {
		name = s.DefaultProfile
	}
	name = profileName(name)
	p, ok := s.Profiles[name]
	if !ok {
		return Settings{}, fmt.Errorf("%s 没有配置 %q，请用 profiles 查看可选项", s.Agent, name)
	}
	s.DefaultProfile, s.Model, s.Effort, s.Profiles = name, p.Model, p.Effort, nil
	return s, nil
}

func (b *Board) Settings() (map[string]Settings, error) {
	tx, err := b.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	out := make(map[string]Settings, len(Agents))
	for _, a := range Agents {
		s, e := loadSettings(tx, a)
		if e != nil {
			return nil, e
		}
		out[a] = s
	}
	return out, nil
}

// SaveSettings rejects a stale form as a unit instead of overwriting another
// window's changes. Each request contains only the agents the user edited.
func (b *Board) SaveSettings(changes []Settings) error {
	if len(changes) == 0 || len(changes) > len(Agents) {
		return errors.New("请选择要修改的执行器")
	}
	seen := map[string]bool{}
	for i := range changes {
		s := &changes[i]
		s.Model = strings.TrimSpace(s.Model)
		if s.Profiles != nil {
			s.Profiles = maps.Clone(s.Profiles)
			if _, legacy := s.Profiles["fast"]; legacy {
				s.migrateProfiles()
			}
			s.DefaultProfile = profileName(s.DefaultProfile)
			if err := s.validateProfiles(); err != nil {
				return err
			}
		} else if s.DefaultProfile != "" {
			return errors.New("profiles required with default_profile")
		}
		if err := s.Validate(); err != nil {
			return err
		}
		if seen[s.Agent] {
			return errors.New("执行器重复")
		}
		seen[s.Agent] = true
	}
	return b.write(func(tx *sql.Tx) error {
		if err := b.Space(b.Dir); err != nil {
			return err
		}
		for _, s := range changes {
			var rev int64
			if err := tx.QueryRow("SELECT coalesce((SELECT revision FROM agent_settings WHERE agent=?),0)", s.Agent).Scan(&rev); err != nil {
				return err
			}
			if s.Revision != rev {
				return ErrSettingsConflict
			}
			if s.Profiles == nil {
				old, e := loadSettings(tx, s.Agent)
				if e != nil {
					return e
				}
				s.Profiles, s.DefaultProfile = old.Profiles, old.DefaultProfile
				s.Profiles[s.DefaultProfile] = Profile{s.Model, s.Effort}
				if rev == 0 {
					s.Profiles["deep"] = Profile{s.Model, s.Effort}
					s.Profiles["lite"] = Profile{s.Model, "low"}
				}
			}
			// Still-running older MCP processes require a fast entry on disk.
			stored := maps.Clone(s.Profiles)
			stored["fast"] = stored["standard"]
			raw, err := json.Marshal(stored)
			if err != nil {
				return err
			}
			if _, err = tx.Exec("INSERT OR REPLACE INTO agent_profiles VALUES(?,?,?,?)", s.Agent, s.DefaultProfile, string(raw), rev+1); err != nil {
				return err
			}
			if _, err := tx.Exec("INSERT OR REPLACE INTO agent_settings(agent,model,effort,mode,full_access,revision) VALUES(?,?,?,?,?,?)", s.Agent, s.Model, s.Effort, s.Mode, s.FullAccess, rev+1); err != nil {
				return err
			}
		}
		_, err := tx.Exec("INSERT INTO events(kind,agent,ref,detail,created) VALUES('settings','','','',?)", now())
		return err
	})
}

// A stored summary field avoids parsing every prompt on each dashboard refresh.
// Keep user_version=1 for older MCP clients, which omit the new field on insert.
func (b *Board) ensureSettings() error {
	const missing = "SELECT NOT EXISTS(SELECT 1 FROM pragma_table_info('tasks') WHERE name='launch_mode')"
	var upgrade bool
	if err := b.db.QueryRow(missing).Scan(&upgrade); err != nil {
		return err
	}
	if !upgrade {
		_, err := b.db.Exec(settingsSchema)
		return err
	}
	tx, err := b.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = tx.QueryRow(missing).Scan(&upgrade); err != nil {
		return err
	}
	if upgrade {
		if _, err = tx.Exec("ALTER TABLE tasks ADD COLUMN launch_mode TEXT NOT NULL DEFAULT ''"); err != nil {
			return err
		}
	}
	if _, err = tx.Exec(settingsSchema); err != nil {
		return err
	}
	return tx.Commit()
}
