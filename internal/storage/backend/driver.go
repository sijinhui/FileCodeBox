package backend

import (
	"context"
	"filecodebox/internal/storage"
	"io"
	"time"
)

func (m *Manager) SaveFile(ctx context.Context, r io.Reader, name, contentType string) error {
	driver, err := m.Resolve("")
	if err != nil {
		return err
	}
	return driver.SaveFile(ctx, r, name, contentType)
}

func (m *Manager) DeleteFile(ctx context.Context, file storage.StoredFile) error {
	driver, err := m.Resolve(file.StorageID)
	if err != nil {
		return err
	}
	return driver.DeleteFile(ctx, file)
}

func (m *Manager) GetFileURL(ctx context.Context, file storage.StoredFile) (string, error) {
	driver, err := m.Resolve(file.StorageID)
	if err != nil {
		return "", err
	}
	return driver.GetFileURL(ctx, file)
}

func (m *Manager) GetFileResponse(ctx context.Context, file storage.StoredFile) (*storage.StoredDownload, error) {
	driver, err := m.Resolve(file.StorageID)
	if err != nil {
		return nil, err
	}
	return driver.GetFileResponse(ctx, file)
}

func (m *Manager) SaveChunk(ctx context.Context, id string, index int, data []byte, hash, name string) error {
	driver, err := m.Resolve("")
	if err != nil {
		return err
	}
	return driver.SaveChunk(ctx, id, index, data, hash, name)
}

func (m *Manager) MergeChunks(ctx context.Context, id string, total, size int, name string, records map[int]string) (string, string, error) {
	driver, err := m.Resolve("")
	if err != nil {
		return "", "", err
	}
	return driver.MergeChunks(ctx, id, total, size, name, records)
}

func (m *Manager) GeneratePresignedUploadURL(ctx context.Context, name string, expires time.Duration) (string, error) {
	driver, err := m.Resolve("")
	if err != nil {
		return "", err
	}
	return driver.GeneratePresignedUploadURL(ctx, name, expires)
}

func (m *Manager) FileExists(ctx context.Context, name string) (bool, error) {
	driver, err := m.Resolve("")
	if err != nil {
		return false, err
	}
	return driver.FileExists(ctx, name)
}

func (m *Manager) CleanChunks(ctx context.Context, id, name string) error {
	driver, err := m.Resolve("")
	if err != nil {
		return err
	}
	return driver.CleanChunks(ctx, id, name)
}
