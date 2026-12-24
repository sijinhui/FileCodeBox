package model

import (
	"testing"
	"time"
)

func TestFileExpiryAppliesDeadlineToEveryCountMode(t *testing.T) {
	now := time.Date(2026, 10, 9, 12, 0, 0, 0, time.UTC)
	past, future := now.Add(-time.Second), now.Add(time.Second)
	for _, tc := range []struct {
		name     string
		count    int
		deadline *time.Time
		expired  bool
	}{
		{"permanent", -1, nil, false},
		{"count_without_deadline", 1, nil, false},
		{"exhausted_without_deadline", 0, nil, true},
		{"expired_with_remaining_count", 1, &past, true},
		{"at_count_deadline", 1, &now, true},
		{"at_time_deadline", -1, &now, true},
		{"exhausted_before_deadline", 0, &future, true},
		{"available_before_deadline", 1, &future, false},
		{"time_share_before_deadline", -1, &future, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			file := FileCode{ExpiredCount: tc.count, ExpiredAt: tc.deadline}
			if got := file.IsExpired(now); got != tc.expired {
				t.Errorf("expired=%v want=%v", got, tc.expired)
			}
		})
	}
	session := PresignUploadSession{ExpiresAt: now}
	if !session.IsExpired(now) {
		t.Fatal("a presign session remained valid at its exact deadline")
	}
}
