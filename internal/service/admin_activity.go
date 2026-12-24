package service

import (
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"filecodebox/internal/model"

	"gorm.io/gorm"
)

const (
	AdminActivityKey        = "admin_activity_events"
	FileViewPresetsKey      = "admin_file_view_presets"
	FileMetadataKeyPrefix   = "admin_file_metadata:"
	MaxAdminActivities      = 80
	MaxViewPresets          = 24
	MaxViewPresetNameLength = 32
	MaxMetadataNoteLength   = 2000
	MaxMetadataTags         = 12
	MaxMetadataTagLength    = 24
)

var keyvalueWriteLock sync.Mutex

// AdminActivityItem 审计日志项
type AdminActivityItem struct {
	ID         string                 `json:"id"`
	Action     string                 `json:"action"`
	TargetType string                 `json:"target_type"`
	TargetID   interface{}            `json:"target_id,omitempty"`
	TargetName string                 `json:"target_name"`
	Count      int                    `json:"count"`
	Meta       map[string]interface{} `json:"meta"`
	CreatedAt  string                 `json:"created_at"`
}

// AdminActivityListResult 查询审计日志结果
type AdminActivityListResult struct {
	Activities        []AdminActivityItem    `json:"activities"`
	Total             int                    `json:"total"`
	StoredTotal       int                    `json:"stored_total"`
	Limit             int                    `json:"limit"`
	Filters           map[string]interface{} `json:"filters"`
	ActionOptions     []string               `json:"action_options"`
	TargetTypeOptions []string               `json:"target_type_options"`
}

// RecordAdminActivity 记录管理员审计日志
func RecordAdminActivity(db *gorm.DB, action string, targetType string, targetID interface{}, targetName string, count int, meta map[string]interface{}) (*AdminActivityItem, error) {
	keyvalueWriteLock.Lock()
	defer keyvalueWriteLock.Unlock()

	now := time.Now().In(CstLocation)
	createdAt := now.Format(time.RFC3339)

	seed := now.UnixNano() / int64(time.Millisecond)
	rawHash := fmt.Sprintf("%s:%s:%v:%d", action, targetType, targetID, seed)
	h := sha1.Sum([]byte(rawHash))
	actID := fmt.Sprintf("act_%d_%s", seed, hex.EncodeToString(h[:4]))

	if count <= 0 {
		count = 1
	}
	if meta == nil {
		meta = make(map[string]interface{})
	}

	item := AdminActivityItem{
		ID:         actID,
		Action:     action,
		TargetType: targetType,
		TargetID:   targetID,
		TargetName: targetName,
		Count:      count,
		Meta:       meta,
		CreatedAt:  createdAt,
	}

	var kv model.KeyValue
	err := db.Where("`key` = ?", AdminActivityKey).First(&kv).Error
	var activities []AdminActivityItem
	if err == nil && kv.Value != "" {
		var wrapper struct {
			Activities []AdminActivityItem `json:"activities"`
		}
		if json.Unmarshal([]byte(kv.Value), &wrapper) == nil {
			activities = wrapper.Activities
		}
	}

	nextActivities := []AdminActivityItem{item}
	for _, act := range activities {
		if act.ID != item.ID {
			nextActivities = append(nextActivities, act)
		}
		if len(nextActivities) >= MaxAdminActivities {
			break
		}
	}

	dataBytes, _ := json.Marshal(map[string]interface{}{
		"activities": nextActivities,
	})

	var writeErr error
	if kv.ID != 0 {
		writeErr = db.Model(&kv).Update("value", string(dataBytes)).Error
	} else {
		writeErr = db.Create(&model.KeyValue{
			Key:   AdminActivityKey,
			Value: string(dataBytes),
		}).Error
	}
	if writeErr != nil {
		return nil, writeErr
	}

	return &item, nil
}

// ListAdminActivities 查询管理员审计日志
func ListAdminActivities(db *gorm.DB, limit int, action string, targetType string, keyword string) (*AdminActivityListResult, error) {
	if limit <= 0 {
		limit = 20
	}

	var kv model.KeyValue
	var activities []AdminActivityItem
	if err := db.Where("`key` = ?", AdminActivityKey).First(&kv).Error; err == nil && kv.Value != "" {
		var wrapper struct {
			Activities []AdminActivityItem `json:"activities"`
		}
		if json.Unmarshal([]byte(kv.Value), &wrapper) == nil {
			activities = wrapper.Activities
		}
	}

	// 收集 options
	actionSet := make(map[string]bool)
	targetTypeSet := make(map[string]bool)
	for _, item := range activities {
		if item.Action != "" {
			actionSet[item.Action] = true
		}
		if item.TargetType != "" {
			targetTypeSet[item.TargetType] = true
		}
	}

	var actionOptions []string
	for a := range actionSet {
		actionOptions = append(actionOptions, a)
	}
	sort.Strings(actionOptions)

	var targetTypeOptions []string
	for t := range targetTypeSet {
		targetTypeOptions = append(targetTypeOptions, t)
	}
	sort.Strings(targetTypeOptions)

	// 过滤
	normAction := strings.TrimSpace(action)
	normTargetType := strings.TrimSpace(targetType)
	normKeyword := strings.ToLower(strings.TrimSpace(keyword))

	var filtered []AdminActivityItem
	for _, item := range activities {
		if normAction != "" && item.Action != normAction {
			continue
		}
		if normTargetType != "" && item.TargetType != normTargetType {
			continue
		}
		if normKeyword != "" {
			combined := strings.ToLower(fmt.Sprintf("%s %s %s %s", item.Action, item.TargetType, item.TargetName, item.ID))
			if !strings.Contains(combined, normKeyword) {
				continue
			}
		}
		filtered = append(filtered, item)
	}

	visible := filtered
	if len(visible) > limit {
		visible = visible[:limit]
	}

	return &AdminActivityListResult{
		Activities:  visible,
		Total:       len(filtered),
		StoredTotal: len(activities),
		Limit:       limit,
		Filters: map[string]interface{}{
			"action":      normAction,
			"target_type": normTargetType,
			"keyword":     normKeyword,
		},
		ActionOptions:     actionOptions,
		TargetTypeOptions: targetTypeOptions,
	}, nil
}

// AdminViewPreset 视图预设
type AdminViewPreset struct {
	ID        string                 `json:"id"`
	Name      string                 `json:"name"`
	Filters   map[string]interface{} `json:"filters,omitempty"`
	Params    map[string]interface{} `json:"params,omitempty"`
	CreatedAt string                 `json:"created_at,omitempty"`
	UpdatedAt string                 `json:"updated_at,omitempty"`
}

// ListViewPresets 获取视图预设列表
func ListViewPresets(db *gorm.DB) (map[string]interface{}, error) {
	var kv model.KeyValue
	var presets []AdminViewPreset
	if err := db.Where("`key` = ?", FileViewPresetsKey).First(&kv).Error; err == nil && kv.Value != "" {
		_ = json.Unmarshal([]byte(kv.Value), &presets)
	}
	if presets == nil {
		presets = make([]AdminViewPreset, 0)
	}
	return map[string]interface{}{
		"presets": presets,
		"total":   len(presets),
	}, nil
}

// SaveViewPreset 保存/更新视图预设
func SaveViewPreset(db *gorm.DB, presetID string, name string, filters map[string]interface{}) (*AdminViewPreset, error) {
	keyvalueWriteLock.Lock()
	defer keyvalueWriteLock.Unlock()

	normName := strings.TrimSpace(name)
	if normName == "" {
		return nil, fmt.Errorf("请输入视图名称")
	}
	normName = truncateRunes(normName, MaxViewPresetNameLength)

	var kv model.KeyValue
	var presets []AdminViewPreset
	if err := db.Where("`key` = ?", FileViewPresetsKey).First(&kv).Error; err == nil && kv.Value != "" {
		_ = json.Unmarshal([]byte(kv.Value), &presets)
	}

	now := time.Now().In(CstLocation).Format(time.RFC3339)
	var target *AdminViewPreset
	isUpdate := false

	for i := range presets {
		if presetID != "" && presets[i].ID == presetID {
			presets[i].Name = normName
			presets[i].Filters = filters
			presets[i].UpdatedAt = now
			target = &presets[i]
			isUpdate = true
			break
		}
	}

	if !isUpdate {
		if len(presets) >= MaxViewPresets {
			return nil, fmt.Errorf("视图预设数量已达上限")
		}
		if presetID == "" {
			seed := time.Now().UnixNano() / int64(time.Millisecond)
			h := sha1.Sum([]byte(normName))
			presetID = fmt.Sprintf("view_%d_%s", seed, hex.EncodeToString(h[:4]))
		}
		newPreset := AdminViewPreset{
			ID:        presetID,
			Name:      normName,
			Filters:   filters,
			CreatedAt: now,
			UpdatedAt: now,
		}
		presets = append(presets, newPreset)
		target = &newPreset
	}

	dataBytes, _ := json.Marshal(presets)
	var writeErr error
	if kv.ID != 0 {
		writeErr = db.Model(&kv).Update("value", string(dataBytes)).Error
	} else {
		writeErr = db.Create(&model.KeyValue{
			Key:   FileViewPresetsKey,
			Value: string(dataBytes),
		}).Error
	}
	if writeErr != nil {
		return nil, writeErr
	}

	return target, nil
}

// DeleteViewPreset 删除视图预设
func DeleteViewPreset(db *gorm.DB, presetID string) (map[string]interface{}, error) {
	keyvalueWriteLock.Lock()
	defer keyvalueWriteLock.Unlock()

	presetID = strings.TrimSpace(presetID)
	if presetID == "" {
		return nil, fmt.Errorf("请选择要删除的视图预设")
	}

	var kv model.KeyValue
	var presets []AdminViewPreset
	if err := db.Where("`key` = ?", FileViewPresetsKey).First(&kv).Error; err == nil && kv.Value != "" {
		_ = json.Unmarshal([]byte(kv.Value), &presets)
	}

	var nextPresets []AdminViewPreset
	found := false
	for _, p := range presets {
		if p.ID == presetID {
			found = true
		} else {
			nextPresets = append(nextPresets, p)
		}
	}

	if !found {
		return nil, fmt.Errorf("视图预设不存在")
	}

	dataBytes, _ := json.Marshal(nextPresets)
	if err := db.Model(&kv).Update("value", string(dataBytes)).Error; err != nil {
		return nil, err
	}

	return map[string]interface{}{
		"deleted_preset_id": presetID,
		"total":             len(nextPresets),
	}, nil
}

// truncateRunes 按 Unicode 码点上限截断字符串，避免在多字节 UTF-8 字符中间切断。
func truncateRunes(s string, maxRunes int) string {
	if maxRunes <= 0 {
		return ""
	}
	if len(s) <= maxRunes || utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	count := 0
	for i := range s {
		if count == maxRunes {
			return s[:i]
		}
		count++
	}
	return s
}
