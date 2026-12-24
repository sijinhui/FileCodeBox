package repository

import (
	"crypto/subtle"
	"encoding/json"
	"errors"
	"time"

	"filecodebox/internal/model"
	"filecodebox/internal/passkey"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const emergencyKey = "admin.passkey.emergency.v1"
const EmergencyTTL = 10 * time.Minute

type emergency struct {
	Hash    string `json:"digest"`
	Expires int64  `json:"expires"`
}

// IssueEmergency is only called by the local CLI. Reissuing replaces the
// previous capability without changing a key or granting an admin session.
func IssueEmergency(db *gorm.DB) (string, error) {
	plain := passkey.NewCode()
	raw, err := json.Marshal(emergency{passkey.CodeHash(plain), time.Now().Add(EmergencyTTL).Unix()})
	if err != nil {
		return "", err
	}
	row := model.KeyValue{Key: emergencyKey, Value: string(raw)}
	if err = db.Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "key"}}, DoUpdates: clause.AssignmentColumns([]string{"value"})}).Create(&row).Error; err != nil {
		return "", err
	}
	return plain, nil
}

func CheckEmergency(db *gorm.DB, hash string) bool {
	var row model.KeyValue
	if err := db.Where("key = ?", emergencyKey).Take(&row).Error; err != nil {
		return false
	}
	var item emergency
	return json.Unmarshal([]byte(row.Value), &item) == nil && item.Expires > time.Now().Unix() && subtle.ConstantTimeCompare([]byte(item.Hash), []byte(hash)) == 1
}

// Consume inside the same transaction that persists the newly verified
// credential. A competing CLI issue or enrollment can never be replayed.
func ConsumeEmergency(tx *gorm.DB, hash string) error {
	result := tx.Where("key = ? AND json_extract(value,'$.digest') = ? AND json_extract(value,'$.expires') > ?", emergencyKey, hash, time.Now().Unix()).Delete(&model.KeyValue{})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return errors.New("临时恢复码已失效")
	}
	return nil
}

func ClearEmergency(tx *gorm.DB) error {
	return tx.Where("key = ?", emergencyKey).Delete(&model.KeyValue{}).Error
}
