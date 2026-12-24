package service

import (
	"filecodebox/internal/config"
	"gorm.io/gorm"
	"time"
)

type CapacityPendingFiles struct {
	Count          int64 `json:"count"`
	AccountedBytes int64 `json:"accounted_bytes"`
}
type CapacityPendingUploads struct {
	Count             int64  `json:"count"`
	ReservedBytes     int64  `json:"reserved_bytes"`
	TempReservedBytes int64  `json:"temp_reserved_bytes"`
	PhysicalBytes     *int64 `json:"physical_bytes"`
}
type CapacityChunkTemporary struct {
	Limit          int64  `json:"limit"`
	Reserved       int64  `json:"reserved"`
	Available      int64  `json:"available"`
	ConfirmedBytes int64  `json:"confirmed_bytes"`
	PhysicalBytes  *int64 `json:"physical_bytes"`
}
type CapacityOverview struct {
	ObservedAt         time.Time              `json:"observed_at"`
	Business           StorageUsage           `json:"business"`
	ChunkTemporary     CapacityChunkTemporary `json:"chunk_temporary"`
	PendingFiles       CapacityPendingFiles   `json:"pending_files"`
	PendingUploads     CapacityPendingUploads `json:"pending_uploads"`
	PendingCollections int64                  `json:"pending_collections"`
	LocalReferences    int64                  `json:"local_references"`
}

// All components share a read transaction. Ledger reservations are not physical
// disk usage: in-flight/unconfirmed writes and merge outputs cannot be measured
// reliably without a scan, so physical byte fields remain explicitly unknown.
func BuildCapacityOverview(db *gorm.DB, cfg config.DynamicConfig) (*CapacityOverview, error) {
	result := &CapacityOverview{ObservedAt: time.Now().UTC()}
	result.ChunkTemporary.Limit = cfg.ChunkTempLimit
	if result.ChunkTemporary.Limit <= 0 {
		result.ChunkTemporary.Limit = config.DefaultDynamicConfig().ChunkTempLimit
	}
	err := db.Transaction(func(tx *gorm.DB) error {
		now := result.ObservedAt
		usage, err := GetStorageUsage(tx, cfg.StorageLimit)
		if err != nil {
			return err
		}
		result.Business = usage
		if err := tx.Table("upload_chunks").Where("chunk_index = -1").Select("COALESCE(SUM(temp_reserved_bytes),0)").Scan(&result.ChunkTemporary.Reserved).Error; err != nil {
			return err
		}
		result.ChunkTemporary.Available = max(0, result.ChunkTemporary.Limit-result.ChunkTemporary.Reserved)
		if err := tx.Table("upload_chunks").Where("chunk_index >= 0 AND completed = ?", true).
			Select("COALESCE(SUM(MAX(0,MIN(chunk_size,file_size-chunk_index*chunk_size))),0)").Scan(&result.ChunkTemporary.ConfirmedBytes).Error; err != nil {
			return err
		}
		if err := tx.Table("file_codes AS f").Select(`COUNT(*) AS count,COALESCE(SUM(CASE WHEN f.file_path = ? THEN 0 ELSE f.size END),0) AS accounted_bytes`, LocalRefMarker).
			Where(`f.revoked_at IS NOT NULL OR f.expired_count=0 OR f.expired_at <= ? OR EXISTS
    (SELECT 1 FROM collections c WHERE c.id=f.collection_id AND
     (c.state NOT IN ('uploading','ready') OR (c.state='ready' AND c.expired_at<=?) OR (c.state='uploading' AND c.upload_expires_at<=?)))`, now, now, now).
			Scan(&result.PendingFiles).Error; err != nil {
			return err
		}
		// Union tokens so every upload/legacy cleanup record is counted once. Keep
		// expired reservations even without metadata: those bytes are still charged.
		if err := tx.Raw(`WITH tokens AS (
    SELECT 'chunk:' || upload_id AS token FROM upload_chunks WHERE chunk_index=-1
    UNION SELECT 'presign:' || upload_id FROM presign_upload_sessions
    UNION SELECT token FROM storage_reservations
    UNION SELECT kind || ':' || upload_id FROM upload_sessions WHERE cleanup_pending=1
   ), keys AS (SELECT token,substr(token,1,instr(token,':')-1) AS kind,substr(token,instr(token,':')+1) AS upload_id FROM tokens) SELECT COUNT(*) AS count,COALESCE(SUM(r.size),0) AS reserved_bytes,COALESCE(SUM(ch.temp_reserved_bytes),0) AS temp_reserved_bytes
   FROM keys t
   LEFT JOIN storage_reservations r ON r.token=t.token
   LEFT JOIN upload_chunks ch ON t.kind='chunk' AND ch.upload_id=t.upload_id AND ch.chunk_index=-1
   LEFT JOIN presign_upload_sessions p ON t.kind='presign' AND p.upload_id=t.upload_id
   LEFT JOIN upload_sessions u ON u.upload_id=t.upload_id AND u.kind=t.kind
   LEFT JOIN collections c ON c.id=u.collection_id
   WHERE u.cleanup_pending=1 OR u.state IN ('cancelled','failed','expired')
    OR (u.state IN ('uploading','verifying') AND (u.idle_expires_at<=? OR u.absolute_expires_at<=?))
    OR ch.completed=1 OR ch.expires_at<=? OR p.expires_at<=? OR r.expires_at<=?
    OR c.state NOT IN ('uploading','ready') OR (c.state='ready' AND c.expired_at<=?) OR (c.state='uploading' AND c.upload_expires_at<=?)`, now, now, now, now, now, now, now).
			Scan(&result.PendingUploads).Error; err != nil {
			return err
		}
		if err := tx.Table("collections").Where(`cleanup_pending=1 OR (state='ready' AND expired_at<=?) OR (state='uploading' AND upload_expires_at<=?)`, now, now).
			Count(&result.PendingCollections).Error; err != nil {
			return err
		}
		return tx.Table("file_codes").Where("file_path = ?", LocalRefMarker).Count(&result.LocalReferences).Error
	})
	return result, err
}
