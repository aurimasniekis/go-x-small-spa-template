package migrations

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/aurimasniekis/go-x/sqlmigrate"
)

const webhookCreatorColumns = `
ALTER TABLE webhooks ADD COLUMN created_by TEXT NOT NULL DEFAULT '';
ALTER TABLE webhooks ADD COLUMN created_by_name TEXT NOT NULL DEFAULT '';
ALTER TABLE webhooks ADD COLUMN disabled_reason TEXT NOT NULL DEFAULT ''
    CHECK (disabled_reason IN ('', 'account_disabled', 'account_deleted'));`

// The creator has no foreign key: it has to stay when the account is deleted.
const webhookCreatorsFromAudit = `
UPDATE webhooks SET created_by = a.actor_id, created_by_name = a.actor_name FROM audit_events a
WHERE a.action = 'webhook.create' AND a.outcome = 'success' AND a.target_kind = 'webhook' AND a.target_id = webhooks.id
    AND a.actor_kind = 'user' AND a.actor_id <> ''`

// webhookCreators adds who added each webhook and fills it in from the audit
// log, as far as that still says. It is not plain SQL because the audit log's
// table is made after the migrations, so a new database does not have it yet.
func webhookCreators() sqlmigrate.Migration {
	return sqlmigrate.Migration{Version: 4, Name: "webhooks_created_by", Func: func(ctx context.Context, tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, webhookCreatorColumns); err != nil {
			return fmt.Errorf("add columns: %w", err)
		}
		var audited int
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM sqlite_master WHERE type = 'table' AND name = 'audit_events'`).Scan(&audited); err != nil || audited == 0 {
			return err
		}
		if _, err := tx.ExecContext(ctx, webhookCreatorsFromAudit); err != nil {
			return fmt.Errorf("fill in from the audit log: %w", err)
		}
		return nil
	}}
}
