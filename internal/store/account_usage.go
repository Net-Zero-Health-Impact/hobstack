package store

import (
	"database/sql"
	"time"
)

// AccountUsage: how much of a Claude account's limits is used (0..1) and when the windows reset.
// AccountID 0 = Default. It is updated at the end of every run that reported the limits.
type AccountUsage struct {
	AccountID      int64     `json:"accountId"`
	Status         string    `json:"status"` // allowed, allowed_warning, rejected
	FiveHourUsed   float64   `json:"fiveHourUsed"`
	FiveHourResets time.Time `json:"fiveHourResets"`
	SevenDayUsed   float64   `json:"sevenDayUsed"`
	SevenDayResets time.Time `json:"sevenDayResets"`
	UpdatedAt      time.Time `json:"updatedAt"`
}

// SaveAccountUsage replaces the account's row.
func (s *Store) SaveAccountUsage(u AccountUsage) error {
	_, err := s.db.Exec(`INSERT INTO account_usage (account_id, status, five_hour_used, five_hour_resets, seven_day_used, seven_day_resets, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(account_id) DO UPDATE SET status = excluded.status, five_hour_used = excluded.five_hour_used,
			five_hour_resets = excluded.five_hour_resets, seven_day_used = excluded.seven_day_used,
			seven_day_resets = excluded.seven_day_resets, updated_at = excluded.updated_at`,
		u.AccountID, u.Status, u.FiveHourUsed, timeOrNull(u.FiveHourResets), u.SevenDayUsed, timeOrNull(u.SevenDayResets), now())
	return err
}

// GetAccountUsage: the account's last known limits; nil if no run has reported them yet.
func (s *Store) GetAccountUsage(accountID int64) (*AccountUsage, error) {
	u := AccountUsage{AccountID: accountID}
	var r5, r7 sql.NullString
	var updated string
	err := s.db.QueryRow(`SELECT status, five_hour_used, five_hour_resets, seven_day_used, seven_day_resets, updated_at
		FROM account_usage WHERE account_id = ?`, accountID).Scan(&u.Status, &u.FiveHourUsed, &r5, &u.SevenDayUsed, &r7, &updated)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if r5.Valid {
		u.FiveHourResets = parseTime(r5.String)
	}
	if r7.Valid {
		u.SevenDayResets = parseTime(r7.String)
	}
	u.UpdatedAt = parseTime(updated)
	return &u, nil
}

// timeOrNull: the zero time is saved as NULL (unknown).
func timeOrNull(t time.Time) any {
	if t.IsZero() {
		return nil
	}
	return t.UTC().Format(time.RFC3339Nano)
}
