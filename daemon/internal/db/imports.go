package db

import (
	"database/sql"
	"fmt"
	"time"
)

// RecordImport notes, inside the import's own transaction, that source was
// imported into area. Recording twice is harmless.
func RecordImport(tx *sql.Tx, area, source string, rows int, at time.Time) error {
	_, err := tx.Exec(`INSERT INTO imports(area, source, rows, imported_at) VALUES (?,?,?,?)
		ON CONFLICT(area, source) DO NOTHING`, area, source, rows, NowMs(at))
	if err != nil {
		return fmt.Errorf("db: record import %s %s: %w", area, source, err)
	}
	return nil
}

// Imported reports whether source was already imported into area.
func (d *DB) Imported(area, source string) (bool, error) {
	var n int
	if err := d.W.QueryRow(`SELECT count(*) FROM imports WHERE area=? AND source=?`, area, source).Scan(&n); err != nil {
		return false, fmt.Errorf("db: imported %s %s: %w", area, source, err)
	}
	return n > 0, nil
}
