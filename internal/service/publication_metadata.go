package service

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"unicode/utf8"

	"filecodebox/internal/model"
)

const MaxPublicNoteCharacters = 1000
const ServerSHA256Source = "server-sha256-v1"

var ErrPublicNote = errors.New("公开说明须为最多 1000 个 Unicode 字符的纯文本")

func NormalizePublicNote(value string) (string, error) {
	if !utf8.ValidString(value) {
		return "", ErrPublicNote
	}
	value = strings.ReplaceAll(strings.ReplaceAll(value, "\r\n", "\n"), "\r", "\n")
	if utf8.RuneCountInString(value) > MaxPublicNoteCharacters {
		return "", ErrPublicNote
	}
	return value, nil
}

func optionalPublicNote(values []string) (string, error) {
	if len(values) == 0 {
		return "", nil
	}
	if len(values) != 1 {
		return "", ErrPublicNote
	}
	return NormalizePublicNote(values[0])
}

func requireSamePublicNote(stored string, values []string) error {
	if len(values) == 0 {
		return nil
	}
	value, err := optionalPublicNote(values)
	if err != nil {
		return err
	}
	if value != stored {
		return ErrUploadConflict
	}
	return nil
}

// Empty notes keep the original canonical hash, including sessions created
// before this migration. Nonempty notes are a distinct canonical suffix.
func appendPublicNote(params []byte, note string) []byte {
	if note == "" {
		return params
	}
	encoded, _ := json.Marshal([]string{"public_note", note})
	return append(params, encoded...)
}

type FileChecksum struct {
	Algorithm string `json:"algorithm"`
	Value     string `json:"value"`
}

func TrustedFileChecksum(file *model.FileCode) *FileChecksum {
	if file == nil || file.Text != nil || file.FilePath == LocalRefMarker || file.HashSource != ServerSHA256Source || len(file.FileHash) != 64 || strings.ToLower(file.FileHash) != file.FileHash {
		return nil
	}
	if _, err := hex.DecodeString(file.FileHash); err != nil {
		return nil
	}
	return &FileChecksum{Algorithm: "SHA-256", Value: file.FileHash}
}
