package model

import (
	"time"

	"gorm.io/gorm"
)

// SQLite 按时间文本比较，持久化一律使用 UTC，展示层再转换时区。
func createdUTC(value time.Time) time.Time {
	if value.IsZero() {
		return time.Now().UTC()
	}
	return value.UTC()
}

func (f *FileCode) BeforeSave(*gorm.DB) error {
	f.CreatedAt = createdUTC(f.CreatedAt)
	if f.ExpiredAt != nil {
		utc := f.ExpiredAt.UTC()
		f.ExpiredAt = &utc
	}
	if f.RevokedAt != nil {
		utc := f.RevokedAt.UTC()
		f.RevokedAt = &utc
	}
	return nil
}

func (s *UploadChunk) BeforeSave(*gorm.DB) error {
	s.CreatedAt = createdUTC(s.CreatedAt)
	if s.ExpiresAt != nil {
		utc := s.ExpiresAt.UTC()
		s.ExpiresAt = &utc
	}
	return nil
}

func (k *KeyValue) BeforeSave(*gorm.DB) error {
	k.CreatedAt = createdUTC(k.CreatedAt)
	return nil
}

func (s *PresignUploadSession) BeforeSave(*gorm.DB) error {
	s.CreatedAt = createdUTC(s.CreatedAt)
	s.ExpiresAt = s.ExpiresAt.UTC()
	return nil
}

func (r *StorageReservation) BeforeSave(*gorm.DB) error {
	r.ExpiresAt = r.ExpiresAt.UTC()
	return nil
}

func (c *DownloadClaim) BeforeSave(*gorm.DB) error {
	c.CreatedAt = createdUTC(c.CreatedAt)
	c.ExpiresAt = c.ExpiresAt.UTC()
	if c.ActivatedAt != nil {
		utc := c.ActivatedAt.UTC()
		c.ActivatedAt = &utc
	}
	return nil
}
