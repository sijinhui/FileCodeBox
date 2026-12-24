package storage

import (
	"fmt"
	"io/fs"
	"path/filepath"
	"strings"
)

// ValidatePath 保证存储键相对、可移植且不包含目录穿越。
func ValidatePath(name string) error {
	name = filepath.ToSlash(name)
	if !fs.ValidPath(name) || name == "." || strings.ContainsAny(name, "\\:\x00") {
		return fmt.Errorf("invalid storage path")
	}
	return nil
}

func ValidateUploadID(id string) error {
	if err := ValidatePath(id); err != nil {
		return err
	}
	if strings.Contains(id, "/") {
		return fmt.Errorf("invalid upload ID")
	}
	return nil
}
