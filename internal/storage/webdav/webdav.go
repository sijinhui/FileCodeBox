package webdav

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"path"
	"strings"
	"sync"
	"time"

	"filecodebox/internal/config"
	"filecodebox/internal/storage"
	"filecodebox/internal/transfer"
)

const maxWebDAVDirCache = 512

type webdavStreamKey struct{}

type Driver struct {
	baseURL, username, password string
	proxy                       bool
	httpClient                  *http.Client
	mu                          sync.Mutex
	knownDirs                   map[string]struct{}
}

func NewDriver(cfg *config.DynamicConfig) (*Driver, error) {
	parsed, err := url.Parse(cfg.WebDAVURL)
	if err != nil || parsed.Host == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.RawQuery != "" || parsed.Fragment != "" || parsed.User != nil {
		return nil, fmt.Errorf("invalid WebDAV URL")
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.ResponseHeaderTimeout = 60 * time.Second
	return &Driver{baseURL: strings.TrimRight(parsed.String(), "/") + "/", username: cfg.WebDAVUsername,
		password: cfg.WebDAVPassword, proxy: cfg.WebDAVProxy == 1,
		knownDirs: make(map[string]struct{}),
		httpClient: &http.Client{Timeout: 60 * time.Second, Transport: transport, CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 10 || req.URL.Host != via[0].URL.Host || req.URL.Scheme != via[0].URL.Scheme {
				return http.ErrUseLastResponse
			}
			return nil
		}}}, nil
}

func (d *Driver) buildURL(name string) string {
	parts := strings.Split(name, "/")
	for index := range parts {
		parts[index] = url.PathEscape(parts[index])
	}
	return d.baseURL + strings.Join(parts, "/")
}

func (d *Driver) request(ctx context.Context, method, name string, body io.Reader, contentType string) (*http.Response, error) {
	if err := storage.ValidatePath(strings.TrimSuffix(name, "/")); err != nil {
		return nil, err
	}
	request, err := http.NewRequestWithContext(ctx, method, d.buildURL(name), body)
	if err != nil {
		return nil, err
	}
	if d.username != "" || d.password != "" {
		request.SetBasicAuth(d.username, d.password)
	}
	if contentType != "" {
		request.Header.Set("Content-Type", contentType)
	}
	streamingBody := (method == http.MethodGet && (transfer.FromContext(ctx) != nil || ctx.Value(webdavStreamKey{}) != nil)) || method == http.MethodPut
	if streamingBody {
		// Streaming downloads, uploads and chunk merges rely on caller context
		// deadlines and transport ResponseHeaderTimeout instead of a 60s total cutoff.
		client := *d.httpClient
		client.Timeout = 0
		return client.Do(request)
	}
	return d.httpClient.Do(request)
}

func statusError(method string, status int) error {
	if status == http.StatusNotFound {
		return fmt.Errorf("webdav %s: %w", method, fs.ErrNotExist)
	}
	return &storage.HTTPError{Backend: "webdav", Operation: method, StatusCode: status}
}

func (d *Driver) hasKnownDir(dir string) bool {
	if dir == "" || dir == "." {
		return true
	}
	d.mu.Lock()
	_, ok := d.knownDirs[dir]
	d.mu.Unlock()
	return ok
}

func (d *Driver) rememberDir(dir string) {
	if dir == "" || dir == "." {
		return
	}
	d.mu.Lock()
	if d.knownDirs == nil {
		d.knownDirs = make(map[string]struct{})
	}
	if len(d.knownDirs) >= maxWebDAVDirCache {
		clear(d.knownDirs)
	}
	d.knownDirs[dir] = struct{}{}
	d.mu.Unlock()
}

func (d *Driver) forgetDirTree(target string) {
	target = strings.TrimSuffix(target, "/")
	if target == "" || target == "." {
		return
	}
	prefix := target + "/"
	d.mu.Lock()
	for dir := range d.knownDirs {
		if dir == target || strings.HasPrefix(dir, prefix) {
			delete(d.knownDirs, dir)
		}
	}
	d.mu.Unlock()
}

func (d *Driver) mkdirP(ctx context.Context, directory string) error {
	if directory == "" || directory == "." {
		return nil
	}
	if err := storage.ValidatePath(directory); err != nil {
		return err
	}
	if d.hasKnownDir(directory) {
		return nil
	}
	parts := strings.Split(directory, "/")
	for count := 1; count <= len(parts); count++ {
		dirKey := strings.Join(parts[:count], "/")
		if d.hasKnownDir(dirKey) {
			continue
		}
		name := dirKey + "/"
		response, err := d.request(ctx, "HEAD", name, nil, "")
		if err != nil {
			return err
		}
		response.Body.Close()
		if response.StatusCode == 200 || response.StatusCode == 204 {
			d.rememberDir(dirKey)
			continue
		}
		if response.StatusCode != 404 {
			return statusError("HEAD", response.StatusCode)
		}
		response, err = d.request(ctx, "MKCOL", name, nil, "")
		if err != nil {
			return err
		}
		response.Body.Close()
		if response.StatusCode == 200 || response.StatusCode == 201 || response.StatusCode == 204 {
			d.rememberDir(dirKey)
			continue
		}
		if response.StatusCode == 405 || response.StatusCode == 409 {
			// 另一个请求可能刚创建了目录，需要再次确认，不能直接忽略错误。
			check, err := d.request(ctx, "HEAD", name, nil, "")
			if err != nil {
				return err
			}
			check.Body.Close()
			if check.StatusCode == 200 || check.StatusCode == 204 {
				d.rememberDir(dirKey)
				continue
			}
		}
		return statusError("MKCOL", response.StatusCode)
	}
	return nil
}

func (d *Driver) SaveFile(ctx context.Context, reader io.Reader, name, contentType string) error {
	if err := storage.ValidatePath(name); err != nil {
		return err
	}
	if contentType == "" {
		contentType = "application/octet-stream"
	}
	parent := path.Dir(name)
	for attempt := 0; attempt < 2; attempt++ {
		if err := d.mkdirP(ctx, parent); err != nil {
			return err
		}
		response, err := d.request(ctx, "PUT", name, reader, contentType)
		if err != nil {
			return err
		}
		status := response.StatusCode
		response.Body.Close()
		switch status {
		case 200, 201, 204:
			return nil
		case 404, 409:
			d.forgetDirTree(parent)
			if attempt == 0 {
				if seeker, ok := reader.(io.Seeker); ok {
					if _, seekErr := seeker.Seek(0, io.SeekStart); seekErr == nil {
						continue
					}
				}
			}
		}
		return statusError("PUT", status)
	}
	return statusError("PUT", http.StatusConflict)
}

func (d *Driver) deletePath(ctx context.Context, target string) error {
	response, err := d.request(ctx, "DELETE", target, nil, "")
	if err != nil {
		return err
	}
	defer response.Body.Close()
	switch response.StatusCode {
	case 200, 204, 404:
		d.forgetDirTree(target)
		return nil
	}
	return statusError("DELETE", response.StatusCode)
}

func (d *Driver) DeleteFile(ctx context.Context, file storage.StoredFile) error {
	return d.deletePath(ctx, file.GetRelativePath())
}

func (d *Driver) GetFileURL(context.Context, storage.StoredFile) (string, error) { return "", nil }

func (d *Driver) GetFileResponse(ctx context.Context, file storage.StoredFile) (*storage.StoredDownload, error) {
	response, err := d.request(ctx, "GET", file.GetRelativePath(), nil, "")
	if err != nil {
		return nil, err
	}
	if response.StatusCode != 200 {
		response.Body.Close()
		return nil, statusError("GET", response.StatusCode)
	}
	name := file.Prefix + file.Suffix
	if name == "" {
		name = path.Base(file.UUIDFileName)
	}
	modified, _ := http.ParseTime(response.Header.Get("Last-Modified"))
	return &storage.StoredDownload{Filename: name, MediaType: response.Header.Get("Content-Type"),
		Headers: map[string]string{"ETag": response.Header.Get("ETag")}, ModTime: modified,
		Stream: response.Body, ContentSize: response.ContentLength}, nil
}

func chunkDirectory(id, savePath string) (string, error) {
	if err := storage.ValidateUploadID(id); err != nil {
		return "", err
	}
	if err := storage.ValidatePath(savePath); err != nil {
		return "", err
	}
	return path.Join(path.Dir(savePath), "chunks", id), nil
}

func (d *Driver) SaveChunk(ctx context.Context, id string, index int, data []byte, hash, savePath string) error {
	directory, err := chunkDirectory(id, savePath)
	if err != nil {
		return err
	}
	if index < 0 {
		return fmt.Errorf("invalid chunk index")
	}
	return d.SaveFile(ctx, bytes.NewReader(data), fmt.Sprintf("%s/%d.part", directory, index), "application/octet-stream")
}

func (d *Driver) MergeChunks(ctx context.Context, id string, total, size int, savePath string, records map[int]string) (string, string, error) {
	directory, err := chunkDirectory(id, savePath)
	if err != nil {
		return "", "", err
	}
	streamCtx := context.WithValue(ctx, webdavStreamKey{}, struct{}{})
	hash, err := storage.MergeStream(streamCtx, total, size, records, func(index int) (io.ReadCloser, error) {
		object, err := d.GetFileResponse(streamCtx, storage.StoredFile{FilePath: directory, UUIDFileName: fmt.Sprintf("%d.part", index)})
		if err != nil {
			return nil, err
		}
		return object.Stream, nil
	}, func(reader io.Reader) error {
		return d.SaveFile(streamCtx, reader, savePath, "application/octet-stream")
	})
	if err != nil {
		return "", "", err
	}
	return savePath, hash, nil
}

func (d *Driver) GeneratePresignedUploadURL(context.Context, string, time.Duration) (string, error) {
	return "", nil
}

func (d *Driver) FileExists(ctx context.Context, name string) (bool, error) {
	response, err := d.request(ctx, "HEAD", name, nil, "")
	if err != nil {
		return false, err
	}
	defer response.Body.Close()
	switch response.StatusCode {
	case 200:
		return true, nil
	case 404:
		return false, nil
	}
	return false, statusError("HEAD", response.StatusCode)
}

func (d *Driver) CleanChunks(ctx context.Context, id, savePath string) error {
	directory, err := chunkDirectory(id, savePath)
	if err != nil {
		return err
	}
	// RFC 4918 集合删除携带尾斜杠，兼容 Nginx/Apache 等严格 WebDAV 服务端。
	return d.deletePath(ctx, directory+"/")
}
