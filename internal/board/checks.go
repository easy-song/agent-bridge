package board

import (
	"database/sql"
	"errors"
	"fmt"
)

// 轮次从 1 开始。只读检查与是否允许原发起者修复是两回事。
// 不用提示词关键词猜测授权；后续轮次必须显式引用一次失败的检查。
const DefaultRounds = 3

func (s Spec) IsCheck() bool { return s.Retest || s.Review }

func (s Spec) CheckKind() string {
	if s.Review {
		return "review"
	}
	if s.Retest {
		return "test"
	}
	return ""
}

func (t Task) CheckState() string {
	if !t.Spec.AutoFix {
		return ""
	}
	switch {
	case t.State == "canceled":
		return "canceled"
	case !t.Terminal():
		return "checking"
	case t.Verdict == "PASS":
		return "passed"
	case t.Verdict != "FAIL":
		return "blocked"
	case t.Spec.Round >= t.Spec.MaxRounds:
		return "limit"
	case t.NextTask != "":
		return "continued"
	default:
		return "needs_fix"
	}
}

// Store links in the same transaction as task creation. The parent key is the
// idempotency key. An expired child must not silently reopen a consumed round.
const callbackSchema = `
CREATE TABLE IF NOT EXISTS check_links(
 previous TEXT PRIMARY KEY REFERENCES tasks(id) ON DELETE CASCADE,
 child TEXT NOT NULL UNIQUE
);
CREATE TABLE IF NOT EXISTS callback_bindings(
 digest TEXT PRIMARY KEY,agent TEXT NOT NULL,source TEXT NOT NULL,
 cwd TEXT NOT NULL,expires INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS pending_callbacks ON tasks(creator,source,delivery)
 WHERE delivery IN ('pending','ready');
`

// PrepareCheck only derives state from committed tasks. It never runs a repair.
func (b *Board) PrepareCheck(s *Spec) error {
	if s.Round != 0 || s.RootTask != "" || s.Note != "" {
		return errors.New("round, root_task and check_note are assigned by the bridge")
	}
	if s.Review && s.Retest {
		return errors.New("choose either review or retest")
	}
	if !s.AutoFix {
		if s.MaxRounds != 0 {
			return errors.New("max_rounds requires explicit auto_fix=true")
		}
		return nil
	}
	if s.MaxRounds < 0 {
		return errors.New("max_rounds must be positive")
	}
	if s.Previous == "" {
		if !s.Review {
			s.Retest = true
		}
		if s.MaxRounds == 0 {
			s.MaxRounds = DefaultRounds
		}
		s.Round = 1
		return nil
	}
	old, err := b.Get(s.Previous)
	if err != nil {
		return err
	}
	if !old.Spec.AutoFix || old.Verdict != "FAIL" || old.Spec.Round < 1 || old.Spec.Round >= old.Spec.MaxRounds {
		return fmt.Errorf("cannot recheck: prior task is not a failed, open check (state=%s)", old.CheckState())
	}
	if s.Source != old.Spec.Source || s.From != old.From {
		return errors.New("the original agent and conversation must request the next round")
	}
	if s.Agent == "" {
		s.Agent = old.Agent
	}
	if s.Cwd == "" {
		s.Cwd = old.Cwd
	}
	if s.Agent != old.Agent || s.Worktree != "" || s.Review && !old.Spec.Review || s.Retest && !old.Spec.Retest || s.MaxRounds != 0 && s.MaxRounds != old.Spec.MaxRounds {
		return errors.New("recheck must keep the original checker, kind and round limit")
	}
	s.Retest, s.Review = old.Spec.Retest, old.Spec.Review
	if s.QuotaFallback == nil {
		s.QuotaFallback = old.Spec.QuotaFallback
	}
	if s.IdleSeconds == 0 {
		s.IdleSeconds = old.Spec.IdleSeconds
	}
	if s.OnStall == "" {
		s.OnStall = old.Spec.OnStall
	}
	s.RootTask = old.Spec.RootTask
	s.CallbackDir = old.Spec.CallbackDir
	// An ephemeral checker has no remote history. Keep all rounds ephemeral.
	s.Ephemeral = old.Spec.Ephemeral
	s.Round, s.MaxRounds = old.Spec.Round+1, old.Spec.MaxRounds
	s.Note, s.Prompt = s.Prompt, old.Spec.Prompt
	if !validText(s.Note, 256<<10) {
		return errors.New("check note too long")
	}
	return nil
}

func existingCheck(tx *sql.Tx, s Spec) (Summary, error) {
	var id string
	err := tx.QueryRow("SELECT child FROM check_links WHERE previous=?", s.Previous).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return Summary{}, nil
	}
	if err != nil {
		return Summary{}, err
	}
	t, err := get(tx, id)
	if err != nil {
		return Summary{}, fmt.Errorf("recheck already submitted: %s: %w", id, err)
	}
	return t.Summary, nil
}
