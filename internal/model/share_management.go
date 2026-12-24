package model

import "time"

// ShareManagement retains only a capability digest and lifecycle metadata.
// Removing a file never turns a pickup code into management authority.
type ShareManagement struct {
	Adjustment        *ShareAdjustmentPolicy `gorm:"-" json:"adjustment,omitempty"`
	AdminDeadline     *time.Time             `json:"-"`
	AdminTotalLimit   *int                   `json:"-"`
	AdjustmentBlocked bool                   `gorm:"not null;default:false" json:"-"`
	TokenHash         string                 `gorm:"primaryKey;size:64" json:"-"`
	FileID            uint                   `gorm:"uniqueIndex;not null" json:"-"`
	Code              string                 `json:"code"`
	Name              string                 `json:"name"`
	State             string                 `json:"state"`
	UsedCount         int                    `json:"used_count"`
	ExpiredAt         *time.Time             `json:"expired_at"`
	ExpiredCount      int                    `json:"expired_count"`
	CleanupPending    bool                   `json:"cleanup_pending"`
	RetainUntil       *time.Time             `gorm:"index" json:"retain_until"`
}

func (ShareManagement) TableName() string { return "share_management" }

// ExpiryMode also identifies exhausted count shares without granting revival.
func ExpiryMode(deadline *time.Time, remaining int) string {
	if remaining >= 0 {
		return "count"
	}
	if deadline != nil {
		return "time"
	}
	return "permanent"
}

type ShareAdjustmentPolicy struct {
	Enabled     bool       `json:"enabled"`
	Reason      string     `json:"reason"`
	Mode        string     `json:"mode"`
	MaxDeadline *time.Time `json:"max_deadline,omitempty"`
	MaxTotal    int        `json:"max_total,omitempty"`
}
