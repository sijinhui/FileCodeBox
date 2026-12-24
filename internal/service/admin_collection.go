package service

import (
	"context"
	"errors"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"filecodebox/internal/storage"
	"gorm.io/gorm"
)

var ErrCollectionMemberOperation = errors.New("集合成员不能单独修改分享参数或删除，请在集合详情中撤回整套分享")
var ErrAdminCollectionInput = errors.New("集合标识或查询条件无效")
var collectionIDPattern = regexp.MustCompile(`^[a-f0-9]{32}$`)

type AdminCollectionSummary struct {
	StoredState       string     `json:"-"`
	ID                string     `json:"id"`
	Code              string     `json:"code"`
	State             string     `json:"state"`
	CreatedAt         time.Time  `json:"created_at"`
	UploadExpiresAt   time.Time  `json:"upload_expires_at"`
	ExpiredAt         *time.Time `json:"expired_at"`
	CleanupPending    bool       `json:"cleanup_pending"`
	MemberCount       int64      `json:"member_count"`
	StoredMemberCount int64      `json:"stored_member_count"`
	TotalBytes        int64      `json:"total_bytes"`
	UsedCount         int64      `json:"used_count"`
}

type AdminCollectionMember struct {
	Position       int    `json:"position"`
	Name           string `json:"name"`
	Size           int64  `json:"size"`
	FileID         *uint  `json:"file_id"`
	State          string `json:"state"`
	CleanupPending bool   `json:"cleanup_pending"`
}

type AdminCollectionDetail struct {
	AdminCollectionSummary
	PublicNote string                  `json:"public_note"`
	Members    []AdminCollectionMember `json:"members"`
}

type AdminCollectionList struct {
	Items     []AdminCollectionSummary `json:"items"`
	Total     int64                    `json:"total"`
	Page      int                      `json:"page"`
	Size      int                      `json:"size"`
	CountUnit string                   `json:"count_unit"`
}

// Select no credentials or upload-policy snapshots. Parent count and byte
// totals use member metadata, so cleanup does not rewrite the published set.
func adminCollectionQuery(tx *gorm.DB, now time.Time) *gorm.DB {
	return tx.Table("collections AS c").Where("length(c.id) = 32").Select(`c.id, c.code, c.state AS stored_state, c.created_at, c.upload_expires_at, c.expired_at,
 CASE WHEN (c.state = 'ready' AND c.expired_at <= ?) OR (c.state = 'uploading' AND c.upload_expires_at <= ?) THEN 1 ELSE c.cleanup_pending END AS cleanup_pending,
 CASE WHEN (c.state = 'ready' AND c.expired_at <= ?) OR (c.state = 'uploading' AND c.upload_expires_at <= ?) THEN 'expired' ELSE c.state END AS state,
 (SELECT COUNT(*) FROM collection_members m WHERE m.collection_id=c.id) AS member_count,
 (SELECT COALESCE(SUM(m.size),0) FROM collection_members m WHERE m.collection_id=c.id) AS total_bytes,
 (SELECT COUNT(*) FROM file_codes f WHERE f.collection_id=c.id) AS stored_member_count,
 MAX(c.used_count,(SELECT COALESCE(SUM(f.used_count),0) FROM file_codes f WHERE f.collection_id=c.id)) AS used_count`, now, now, now, now)
}

func adminCollectionBaseQuery(tx *gorm.DB, now time.Time, keyword, state string) *gorm.DB {
	query := tx.Table("collections AS c").Where("length(c.id) = 32")
	switch state {
	case UploadExpired:
		query = query.Where("c.state = 'expired' OR (c.state = 'ready' AND c.expired_at <= ?) OR (c.state = 'uploading' AND c.upload_expires_at <= ?)", now, now)
	case UploadReady:
		query = query.Where("c.state = 'ready' AND (c.expired_at IS NULL OR c.expired_at > ?)", now)
	case UploadUploading:
		query = query.Where("c.state = 'uploading' AND c.upload_expires_at > ?", now)
	case "":
	default:
		query = query.Where("c.state = ?", state)
	}
	if keyword != "" {
		pattern := "%" + strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(keyword) + "%"
		query = query.Where(`c.code LIKE ? ESCAPE '\' OR EXISTS (SELECT 1 FROM collection_members m WHERE m.collection_id=c.id AND m.name LIKE ? ESCAPE '\')`, pattern, pattern)
	}
	return query
}

func ListAdminCollections(db *gorm.DB, page, size int, keyword, state string) (*AdminCollectionList, error) {
	keyword = strings.TrimSpace(keyword)
	if utf8.RuneCountInString(keyword) > 240 {
		return nil, ErrAdminCollectionInput
	}
	switch state {
	case "", UploadUploading, UploadReady, UploadExpired, UploadCancelled, "revoked":
	default:
		return nil, ErrAdminCollectionInput
	}
	page, size = max(1, min(page, 10000000)), max(1, min(size, 50))
	result := &AdminCollectionList{Items: []AdminCollectionSummary{}, Page: page, Size: size, CountUnit: "collections"}
	err := db.Transaction(func(tx *gorm.DB) error {
		now := time.Now().UTC()
		base := adminCollectionBaseQuery(tx, now, keyword, state)
		if err := base.Session(&gorm.Session{}).Count(&result.Total).Error; err != nil {
			return err
		}
		if result.Total == 0 || int64(page-1) > (result.Total-1)/int64(size) {
			return nil
		}
		return base.Select(`c.id, c.code, c.state AS stored_state, c.created_at, c.upload_expires_at, c.expired_at,
 CASE WHEN (c.state = 'ready' AND c.expired_at <= ?) OR (c.state = 'uploading' AND c.upload_expires_at <= ?) THEN 1 ELSE c.cleanup_pending END AS cleanup_pending,
 CASE WHEN (c.state = 'ready' AND c.expired_at <= ?) OR (c.state = 'uploading' AND c.upload_expires_at <= ?) THEN 'expired' ELSE c.state END AS state,
 (SELECT COUNT(*) FROM collection_members m WHERE m.collection_id=c.id) AS member_count,
 (SELECT COALESCE(SUM(m.size),0) FROM collection_members m WHERE m.collection_id=c.id) AS total_bytes,
 (SELECT COUNT(*) FROM file_codes f WHERE f.collection_id=c.id) AS stored_member_count,
 MAX(c.used_count,(SELECT COALESCE(SUM(f.used_count),0) FROM file_codes f WHERE f.collection_id=c.id)) AS used_count`, now, now, now, now).
			Order("c.created_at DESC, c.id DESC").Limit(size).Offset((page - 1) * size).Scan(&result.Items).Error
	})
	return result, err
}

func AdminCollection(db *gorm.DB, id string) (*AdminCollectionDetail, error) {
	if !collectionIDPattern.MatchString(id) {
		return nil, ErrAdminCollectionInput
	}
	result := &AdminCollectionDetail{Members: []AdminCollectionMember{}}
	err := db.Transaction(func(tx *gorm.DB) error {
		now := time.Now().UTC()
		if err := tx.Table("(?) AS parents", adminCollectionQuery(tx, now)).Where("id = ?", id).Take(&result.AdminCollectionSummary).Error; err != nil {
			return err
		}
		var parent struct{ PublicNote string }
		if err := tx.Table("collections").Select("public_note").Where("id = ?", id).Take(&parent).Error; err != nil {
			return err
		}
		result.PublicNote = parent.PublicNote
		var members []struct {
			Position       int
			Name           string
			Size           int64
			FileID         *uint
			RevokedAt      *time.Time
			UploadState    string
			CleanupPending bool
		}
		err := tx.Table("collection_members AS m").Select(`m.position,m.name,m.size,f.id AS file_id,f.revoked_at,
   COALESCE(u.state,'missing') AS upload_state,COALESCE(u.cleanup_pending,0) AS cleanup_pending`).
			Joins("LEFT JOIN file_codes f ON f.upload_id=m.upload_id AND f.collection_id=m.collection_id").
			Joins("LEFT JOIN upload_sessions u ON u.upload_id=m.upload_id AND u.collection_id=m.collection_id").
			Where("m.collection_id = ?", id).Order("m.position").Limit(MaxCollectionFiles + 1).Scan(&members).Error
		if err != nil {
			return err
		}
		if len(members) > MaxCollectionFiles {
			return ErrCollectionPolicy
		}
		for _, member := range members {
			state := member.UploadState
			if member.FileID != nil {
				state = "staged"
				if result.State == UploadReady {
					state = UploadReady
				}
				if member.RevokedAt != nil {
					state = "revoked"
				}
			} else if state == UploadReady {
				state = "removed"
			}
			if result.State != UploadReady && result.State != UploadUploading {
				if member.FileID != nil || member.CleanupPending {
					state = "cleanup_pending"
				} else {
					state = "removed"
				}
			}
			result.Members = append(result.Members, AdminCollectionMember{Position: member.Position, Name: member.Name, Size: member.Size, FileID: member.FileID, State: state, CleanupPending: member.CleanupPending || member.RevokedAt != nil || state == "cleanup_pending"})
		}
		return nil
	})
	return result, err
}

// The existing lifecycle commits revocation before cancelling readers and
// cleaning storage. A failed cleanup is a durable pending result, never revival.
func RevokeAdminCollection(ctx context.Context, db *gorm.DB, driver storage.Driver, id string) (*AdminCollectionDetail, error) {
	if !collectionIDPattern.MatchString(id) {
		return nil, ErrAdminCollectionInput
	}
	err := terminateCollection(ctx, db, driver, id, "revoked")
	result, readErr := AdminCollection(db, id)
	if readErr != nil {
		return nil, errors.Join(err, readErr)
	}
	if err != nil && (result.StoredState != "revoked" || !result.CleanupPending) {
		return nil, err
	}
	return result, nil
}
