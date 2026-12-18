package board

import (
	"crypto/sha256"
	"database/sql"
	"errors"
	"time"
)

// 窗口编号只能用于信件路由。没有继承会话环境的 MCP 进程使用短期凭据，
// 将通知绑定到发起者的原会话。凭据不写进任务、回复或看板事件。
func (b *Board) Bind(agent, source, cwd string) (string, error) {
	key := ID("bind-")
	digest := sha256.Sum256([]byte(key))
	err := b.write(func(tx *sql.Tx) error {
		if _, err := tx.Exec("DELETE FROM callback_bindings WHERE expires<=? OR digest IN (SELECT digest FROM callback_bindings ORDER BY expires DESC LIMIT -1 OFFSET 199)", now()); err != nil {
			return err
		}
		_, err := tx.Exec("INSERT INTO callback_bindings VALUES(?,?,?,?,?)", digest[:], agent, source, cwd, now()+int64((10*time.Minute)/time.Millisecond))
		return err
	})
	return key, err
}
func (b *Board) Bound(key, agent string) (string, string, error) {
	var source, cwd string
	digest := sha256.Sum256([]byte(key))
	if err := b.db.QueryRow("SELECT source,cwd FROM callback_bindings WHERE digest=? AND agent=? AND expires>?", digest[:], agent, now()).Scan(&source, &cwd); err != nil {
		return "", "", errors.New("invalid or expired callback binding, run agent-bridge bind in the originating conversation")
	}
	return source, cwd, nil
}
