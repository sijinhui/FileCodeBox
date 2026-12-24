package service

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"filecodebox/internal/config"
	"filecodebox/internal/model"
	"filecodebox/pkg/validator"

	"gorm.io/gorm"
)

const (
	MaxRelpathLen  = 255
	MaxListEntries = 500
)

// NormalizeLocalRelPath 规整 NAS 相对路径并防止路径穿越
func NormalizeLocalRelPath(raw string, allowEmpty bool) (string, error) {
	text := strings.TrimSpace(strings.ReplaceAll(raw, "\\", "/"))
	if text == "" {
		if allowEmpty {
			return "", nil
		}
		return "", fmt.Errorf("非法文件名")
	}

	if text == "." || text == ".." || strings.HasPrefix(text, "/") || strings.HasPrefix(text, "~") || strings.Contains(text, "\x00") {
		return "", fmt.Errorf("非法文件名")
	}

	firstPart := text
	if idx := strings.Index(text, "/"); idx != -1 {
		firstPart = text[:idx]
	}
	if strings.Contains(firstPart, ":") {
		return "", fmt.Errorf("非法文件名")
	}

	parts := strings.Split(text, "/")
	var cleanParts []string
	for _, p := range parts {
		if p == "" || p == "." {
			continue
		}
		if p == ".." {
			return "", fmt.Errorf("非法文件名")
		}
		cleanParts = append(cleanParts, p)
	}

	if len(cleanParts) == 0 {
		return "", fmt.Errorf("非法文件名")
	}

	relpath := strings.Join(cleanParts, "/")
	if len(relpath) > MaxRelpathLen {
		return "", fmt.Errorf("路径过长")
	}
	return relpath, nil
}

// ResolveUnderLocal 返回经过真实路径校验的位置。文件操作使用 os.Root 防止检查后链接被替换。
func ResolveUnderLocal(localRoot string, relpath string) (string, error) {
	relpath, err := NormalizeLocalRelPath(relpath, true)
	if err != nil {
		return "", err
	}
	cleanRoot, err := filepath.EvalSymlinks(localRoot)
	if err != nil {
		return "", err
	}
	cleanRoot, err = filepath.Abs(cleanRoot)
	if err != nil {
		return "", err
	}
	candidate, err := filepath.EvalSymlinks(filepath.Join(cleanRoot, relpath))
	if err != nil {
		return "", err
	}
	rel, err := filepath.Rel(cleanRoot, candidate)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("非法文件路径")
	}
	return candidate, nil
}

// OpenLocalFile 通过根目录句柄解析路径，符号链接不能跳出该根目录。
func OpenLocalFile(localRoot, filename string) (*os.File, error) {
	relpath, err := NormalizeLocalRelPath(filename, false)
	if err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(localRoot)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	file, err := root.Open(filepath.FromSlash(relpath))
	if err != nil {
		return nil, err
	}
	stat, err := file.Stat()
	if err != nil || !stat.Mode().IsRegular() {
		file.Close()
		return nil, fmt.Errorf("文件不存在或不是普通文件")
	}
	return file, nil
}

// LocalFileItem 本地目录文件项
type LocalFileItem struct {
	File  string      `json:"file"`
	Name  string      `json:"name"`
	Path  string      `json:"path"`
	Type  string      `json:"type"` // "dir" | "file"
	Ctime *string     `json:"ctime"`
	Size  interface{} `json:"size"`
}

// ListLocalFiles 遍历 NAS 本地目录
func ListLocalFiles(localRoot string, rawPath string) (map[string]interface{}, error) {
	relpath, err := NormalizeLocalRelPath(rawPath, true)
	if err != nil {
		return nil, err
	}

	root, err := os.OpenRoot(localRoot)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	directory := relpath
	if directory == "" {
		directory = "."
	}
	dir, err := root.Open(filepath.FromSlash(directory))
	if err != nil {
		return nil, fmt.Errorf("目录不存在: %w", err)
	}
	defer dir.Close()
	entries, err := dir.ReadDir(-1)
	if err != nil {
		return nil, fmt.Errorf("无法读取目录: %w", err)
	}

	// 预计算小写排序键并统一按 Stat 后的真实目录属性排序，避免 O(N log N) 重复 ToLower 与目录符号链接错位
	type indexedLocalEntry struct {
		name      string
		lowerName string
		info      os.FileInfo
		isDir     bool
	}
	resolved := make([]indexedLocalEntry, 0, len(entries))
	for _, entry := range entries {
		name := entry.Name()
		info, err := root.Stat(filepath.Join(directory, name))
		if err != nil {
			continue
		}
		resolved = append(resolved, indexedLocalEntry{
			name:      name,
			lowerName: strings.ToLower(name),
			info:      info,
			isDir:     info.IsDir(),
		})
	}
	sort.Slice(resolved, func(i, j int) bool {
		if resolved[i].isDir != resolved[j].isDir {
			return resolved[i].isDir
		}
		return resolved[i].lowerName < resolved[j].lowerName
	})

	items := make([]LocalFileItem, 0, min(len(resolved), MaxListEntries))
	truncated := len(resolved) > MaxListEntries
	if truncated {
		resolved = resolved[:MaxListEntries]
	}

	for _, entry := range resolved {
		name := entry.name
		info := entry.info
		childRel := name
		if relpath != "" {
			childRel = relpath + "/" + name
		}

		isDir := entry.isDir
		var ctimeStr *string
		modTime := info.ModTime().In(CstLocation).Format("2006-01-02 15:04:05")
		ctimeStr = &modTime

		var sizeVal interface{} = nil
		if !isDir {
			sizeVal = info.Size()
		}

		itemType := "file"
		if isDir {
			itemType = "dir"
		}

		items = append(items, LocalFileItem{
			File:  name,
			Name:  name,
			Path:  childRel,
			Type:  itemType,
			Ctime: ctimeStr,
			Size:  sizeVal,
		})
	}

	parent := ""
	if relpath != "" {
		p := filepath.Dir(relpath)
		if p != "." && p != "/" {
			parent = filepath.ToSlash(p)
		}
	}

	return map[string]interface{}{
		"path":      relpath,
		"parent":    parent,
		"truncated": truncated,
		"items":     items,
	}, nil
}

// ShareLocalFile 将 NAS 本地文件穿透分享（零复制）
func ShareLocalFile(db *gorm.DB, localRoot string, filename string, expireValue int, expireStyle string, cfg config.DynamicConfig) (map[string]interface{}, error) {
	if !validator.ValidateExpireStyle(expireStyle, cfg.ExpireStyle) {
		return nil, ErrUploadExpiryPolicy
	}
	relpath, err := NormalizeLocalRelPath(filename, false)
	if err != nil {
		return nil, err
	}

	file, err := OpenLocalFile(localRoot, relpath)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	stat, err := file.Stat()
	if err != nil {
		return nil, err
	}

	expiredAt, expiredCount, usedCount, code, err := GetExpireInfo(db, expireValue, expireStyle, cfg.MaxSaveSeconds, cfg.CodeGenerateType)
	if err != nil {
		return nil, err
	}

	name := filepath.Base(relpath)
	suffix := filepath.Ext(name)
	prefix := name[:len(name)-len(suffix)]

	record := model.FileCode{
		Code:         code,
		Prefix:       prefix,
		Suffix:       suffix,
		UUIDFileName: relpath,
		FilePath:     LocalRefMarker,
		Size:         stat.Size(),
		ExpiredAt:    expiredAt,
		ExpiredCount: expiredCount,
		UsedCount:    usedCount,
	}

	if err := db.Create(&record).Error; err != nil {
		return nil, fmt.Errorf("创建本地文件分享记录失败: %w", err)
	}

	return map[string]interface{}{
		"code": code,
		"name": name,
		"path": relpath,
		"id":   record.ID,
	}, nil
}

// DeleteLocalFile 删除 NAS 物理文件；若传入 db 则拒绝删除仍被有效分享引用的文件
func DeleteLocalFile(localRoot string, filename string, dbs ...*gorm.DB) error {
	relpath, err := NormalizeLocalRelPath(filename, false)
	if err != nil {
		return err
	}
	if len(dbs) > 0 && dbs[0] != nil {
		now := time.Now().UTC()
		var activeRefs int64
		if err := dbs[0].Model(&model.FileCode{}).
			Where("file_path = ? AND uuid_file_name = ? AND revoked_at IS NULL AND expired_count != 0 AND (expired_at IS NULL OR expired_at > ?)",
				LocalRefMarker, relpath, now).
			Count(&activeRefs).Error; err != nil {
			return err
		}
		if activeRefs > 0 {
			return fmt.Errorf("该本地文件存在 %d 个有效分享引用，请先在文件管理中撤销或删除对应分享", activeRefs)
		}
	}

	root, err := os.OpenRoot(localRoot)
	if err != nil {
		return err
	}
	defer root.Close()
	stat, err := root.Stat(filepath.FromSlash(relpath))
	if err != nil || !stat.Mode().IsRegular() {
		return fmt.Errorf("文件不存在或不是普通文件")
	}
	return root.Remove(filepath.FromSlash(relpath))
}
