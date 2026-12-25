package collect

import (
	"context"

	"github.com/jackc/pgx/v5"
)

// TextPlansStand reports whether the instance holds a text-format plan (one probe of 0062's partial index
// plans_text_idx). migrate runs DropTextPlans for an instance under normalized whenever one stands, whatever its record
// says: a collector that ran through migrate, or a record written over such plans, leaves one behind a record of
// normalized.
func TextPlansStand(ctx context.Context, db StoreDB, id int) (bool, error) {
	var stands bool
	err := db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pgvigil.plans WHERE instance_id = $1 AND (format = 'text' OR source = 'auto_explain'))`, id).Scan(&stands)
	return stands, err
}

// DropTextPlans is migrate's pass for an instance whose stored text is to be in the normalized form and that holds a
// text-format plan (TextPlansStand): it removes every text-format plan the instance
// holds, in ranges of blocks, one transaction a range (eachRange). Under normalized no text-format plan is kept
// (plans.Mask): its writers print labels of their own and constants over several lines, so no reading of its lines can
// tell where every constant stands - and a text plan stored before (v0.3.1 masked its lines) may hold one. So no line
// of such a plan is read: the pass runs before the password and settings passes, and a plan goes as purge removes one,
// by deleting its row (no table refers to pgvigil.plans). A stop leaves the committed ranges done; the next migrate
// removes what is left. stats, when not nil, gets its ranges.
func DropTextPlans(ctx context.Context, db TxConn, id int, stats *RangeStats) (int64, error) {
	if stats == nil {
		stats = &RangeStats{}
	}
	return eachRange(ctx, db, "text plans", "plans", stats, func(ctx context.Context, tx pgx.Tx, rel, lo, hi string) (int64, error) {
		tag, err := tx.Exec(ctx, `DELETE FROM `+rel+` WHERE `+rangeCond+` AND (format = 'text' OR source = 'auto_explain')`, id, lo, hi)
		if err != nil {
			return 0, err
		}
		return tag.RowsAffected(), nil
	})
}
