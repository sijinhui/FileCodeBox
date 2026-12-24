package model

import (
	"time"
)

// Go 表采用下划线命名；repository 中的版本化迁移承接 Python 原表。
func (FileCode) TableName() string             { return "file_codes" }
func (UploadChunk) TableName() string          { return "upload_chunks" }
func (KeyValue) TableName() string             { return "key_values" }
func (PresignUploadSession) TableName() string { return "presign_upload_sessions" }
func (StorageReservation) TableName() string   { return "storage_reservations" }

// FileCode 对应分享记录表 (file_codes)
type FileCode struct {
	PublicNote string `gorm:"type:text;not null;default:''" json:"public_note,omitempty"`
	HashSource string `gorm:"size:32;not null;default:''" json:"-"`

	CollectionID   string     `gorm:"index;size:32" json:"collection_id,omitempty"`
	ManagementHash string     `gorm:"-" json:"-"`
	DeliveryID     *uint      `gorm:"index" json:"delivery_id,omitempty"`
	StorageID      string     `gorm:"size:64;index;default:''" json:"-"`
	ID             uint       `gorm:"primaryKey;autoIncrement" json:"id"`
	Code           string     `gorm:"size:255;uniqueIndex;not null" json:"code"`
	Prefix         string     `gorm:"size:255;default:''" json:"prefix"`
	Suffix         string     `gorm:"size:255;default:''" json:"suffix"`
	UUIDFileName   string     `gorm:"size:255" json:"uuid_file_name"`
	FilePath       string     `gorm:"size:255" json:"file_path"`
	Size           int64      `gorm:"default:0" json:"size"`
	Text           *string    `gorm:"type:text" json:"text"`
	ExpiredAt      *time.Time `gorm:"index" json:"expired_at"`
	RevokedAt      *time.Time `gorm:"index" json:"revoked_at,omitempty"`
	// -1: 按时间过期（看 ExpiredAt）；0: 次数耗尽即过期；>0: 剩余可用提取次数
	ExpiredCount int       `gorm:"default:-1" json:"expired_count"`
	UsedCount    int       `gorm:"default:0" json:"used_count"`
	CreatedAt    time.Time `gorm:"index;autoCreateTime" json:"created_at"`
	FileHash     string    `gorm:"size:64" json:"file_hash"`
	IsChunked    bool      `gorm:"default:false" json:"is_chunked"`
	UploadID     string    `gorm:"size:36;index" json:"upload_id"`
}

// IsExpired 判断记录是否已过期
func (f *FileCode) IsExpired(now time.Time) bool {
	return f.RevokedAt != nil || f.ExpiredCount == 0 || (f.ExpiredAt != nil && !f.ExpiredAt.After(now))
}

// GetRelativePath 获取物理文件的相对保存路径
func (f *FileCode) GetRelativePath() string {
	if f.FilePath == "" {
		return f.UUIDFileName
	}
	return f.FilePath + "/" + f.UUIDFileName
}

// UploadChunk 对应分片上传会话及切片元数据表 (upload_chunks)
// 当 ChunkIndex = -1 时，代表该记录为整个上传会话的主控记录
type UploadChunk struct {
	StorageID   string     `gorm:"size:64;index;default:''" json:"-"`
	ID          uint       `gorm:"primaryKey;autoIncrement" json:"id"`
	UploadID    string     `gorm:"size:36;index;uniqueIndex:idx_upload_chunk_part;not null" json:"upload_id"`
	ChunkIndex  int        `gorm:"uniqueIndex:idx_upload_chunk_part;not null" json:"chunk_index"`
	ChunkHash   string     `gorm:"size:64;not null" json:"chunk_hash"`
	TotalChunks int        `gorm:"not null" json:"total_chunks"`
	FileSize    int64      `gorm:"not null" json:"file_size"`
	ChunkSize   int        `gorm:"not null" json:"chunk_size"`
	FileName    string     `gorm:"size:255;not null" json:"file_name"`
	SavePath    string     `gorm:"size:512" json:"save_path"`
	CreatedAt   time.Time  `gorm:"autoCreateTime" json:"created_at"`
	Completed   bool       `gorm:"default:false" json:"completed"`
	ExpiresAt   *time.Time `json:"expires_at,omitempty"`
	// Only the session row (index -1) reserves temporary space. Keep it until
	// physical cleanup succeeds, including legacy sessions without a capability.
	TempReservedBytes int64 `gorm:"not null;default:0" json:"-"`
}

// KeyValue 对应动态系统配置与元数据表 (key_values)
type KeyValue struct {
	ID        uint      `gorm:"primaryKey;autoIncrement" json:"id"`
	Key       string    `gorm:"size:255;uniqueIndex;not null" json:"key"`
	Value     string    `gorm:"type:text" json:"value"` // JSON 字符串
	CreatedAt time.Time `gorm:"autoCreateTime" json:"created_at"`
}

// PresignUploadSession 对应预签名直传会话表 (presign_upload_sessions)
type PresignUploadSession struct {
	StorageID   string    `gorm:"size:64;index;default:''" json:"-"`
	ID          uint      `gorm:"primaryKey;autoIncrement" json:"id"`
	UploadID    string    `gorm:"size:36;uniqueIndex;not null" json:"upload_id"`
	FileName    string    `gorm:"size:255;not null" json:"file_name"`
	FileSize    int64     `gorm:"not null" json:"file_size"`
	SavePath    string    `gorm:"size:512;not null" json:"save_path"`
	Mode        string    `gorm:"size:10;not null" json:"mode"` // direct、proxy；form 用于普通上传失败时的清理追踪
	ExpireValue int       `gorm:"default:1" json:"expire_value"`
	ExpireStyle string    `gorm:"size:20;default:'day'" json:"expire_style"`
	CreatedAt   time.Time `gorm:"autoCreateTime" json:"created_at"`
	ExpiresAt   time.Time `gorm:"not null" json:"expires_at"`
}

// IsExpired 判断预签名会话是否过期
func (p *PresignUploadSession) IsExpired(now time.Time) bool {
	return !p.ExpiresAt.After(now)
}

// StorageReservation 未提交或等待对象清理的容量预留表 (storage_reservations)。
// ExpiresAt 是上传租约提示；物理清理失败时，到期预留仍计入容量。
type StorageReservation struct {
	DeliveryID       *uint      `gorm:"index" json:"-"`
	DeliveryVersion  int64      `gorm:"not null;default:0" json:"-"`
	DeliveryDeadline *time.Time `json:"-"`
	DeliveryActive   bool       `gorm:"not null;default:false" json:"-"`
	ID               uint       `gorm:"primaryKey;autoIncrement" json:"id"`
	Token            string     `gorm:"size:64;uniqueIndex;not null" json:"token"`
	Size             int64      `gorm:"not null" json:"size"`
	ExpiresAt        time.Time  `gorm:"index;not null" json:"expires_at"`
}

// StorageBackend 不可变的后端快照。只保存访问旧对象所必需的存储配置。
type StorageBackend struct {
	ID        string    `gorm:"primaryKey;size:64"`
	Kind      string    `gorm:"not null"`
	Config    string    `gorm:"type:text;not null"`
	CreatedAt time.Time `gorm:"autoCreateTime"`
}
