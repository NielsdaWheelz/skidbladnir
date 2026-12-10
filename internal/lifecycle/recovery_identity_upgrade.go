package lifecycle

import (
	"context"
	"database/sql"
	"errors"
	"strings"
)

// SQLite cannot replace a table CHECK in place. Copy the original columns,
// keys and receipts verbatim on one connection, then verify all references
// before committing. Nothing in this migration infers a conversation.
func upgradeRecoveryIdentity(ctx context.Context, db *sql.DB) (result error) {
	conn, err := db.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	// Other tables reference recovery_session. DROP must not run their
	// cascading actions, and existing views must keep the original name.
	defer func() {
		_, err := conn.ExecContext(context.Background(), "PRAGMA legacy_alter_table=OFF; PRAGMA foreign_keys=ON")
		result = errors.Join(result, err)
	}()
	if _, err := conn.ExecContext(ctx, "PRAGMA foreign_keys=OFF; PRAGMA legacy_alter_table=ON"); err != nil {
		return err
	}
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var format int
	if err := tx.QueryRowContext(ctx, "SELECT format FROM meta WHERE singleton=1").Scan(&format); err != nil {
		return err
	}
	if format == Format {
		return nil // another opener completed the upgrade
	}
	if format != 4 {
		return errors.New("unexpected lifecycle format during recovery upgrade")
	}
	var columns string
	// table_info omits generated columns, which SQLite rebuilds from their inputs.
	if err := tx.QueryRowContext(ctx, `SELECT group_concat(printf('"%w"',name),',' ORDER BY cid) FROM pragma_table_info('recovery_session')`).Scan(&columns); err != nil {
		return err
	}
	schema := strings.Replace(recoveryTableSchema, "CREATE TABLE recovery_session (", "CREATE TABLE new_recovery_session (", 1)
	if _, err := tx.ExecContext(ctx, schema+"INSERT INTO new_recovery_session("+columns+") SELECT "+columns+" FROM recovery_session;"+
		"DROP TABLE recovery_session; ALTER TABLE new_recovery_session RENAME TO recovery_session;"+recoveryTableIndexes); err != nil {
		return err
	}
	// Previous gateways must refuse the new row shape even after a binary rollback.
	if _, err := tx.ExecContext(ctx, `ALTER TABLE meta RENAME TO previous_meta;`+hostMetaSchema+`
		INSERT INTO meta(singleton,format,host,generation,incarnation,gated,restore_pending,view_revision)
		SELECT singleton,?,host,generation,incarnation,gated,restore_pending,view_revision FROM previous_meta;
		DROP TABLE previous_meta`, Format); err != nil {
		return err
	}
	var broken bool
	if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM pragma_foreign_key_check)").Scan(&broken); err != nil {
		return err
	}
	if broken {
		return errors.New("conversation recovery schema upgrade found a broken foreign key")
	}
	return tx.Commit()
}
