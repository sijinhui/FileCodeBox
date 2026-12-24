package onedrive

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"regexp"
	"strings"
	"sync"
	"time"

	"filecodebox/internal/config"
	"filecodebox/internal/storage"
)

const (
	// Microsoft Graph 简单上传 (PUT /content) 硬上限为 4 MiB；超过必须走 createUploadSession。
	simpleUploadLimit = 4 * 1024 * 1024
	uploadPartSize    = 16 * 320 * 1024 // Graph 要求非末片为 320 KiB 的整数倍（5 MiB）。
	maxFolderCache    = 512
)

type Driver struct {
	client                         *http.Client
	tokenURL, graphURL, root, temp string
	clientID, username, password   string
	proxy                          bool
	mu                             sync.Mutex
	token                          string
	expires                        time.Time
	knownFolders                   map[string]struct{}
}

func NewDriver(cfg *config.DynamicConfig, temp string) (*Driver, error) {
	if !regexp.MustCompile(`^[a-zA-Z0-9.-]+$`).MatchString(cfg.OneDriveDomain) || cfg.OneDriveClientID == "" || cfg.OneDriveUsername == "" || cfg.OneDrivePassword == "" {
		return nil, errors.New("OneDrive 需要 domain、client_id、username 和 password")
	}
	root := strings.Trim(cfg.OneDriveRootPath, "/")
	if root != "" {
		if err := storage.ValidatePath(root); err != nil {
			return nil, err
		}
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.ResponseHeaderTimeout = 30 * time.Second
	return &Driver{client: &http.Client{Transport: transport},
		tokenURL: "https://login.microsoftonline.com/" + cfg.OneDriveDomain + "/oauth2/v2.0/token",
		graphURL: "https://graph.microsoft.com/v1.0", root: root, temp: temp,
		clientID: cfg.OneDriveClientID, username: cfg.OneDriveUsername, password: cfg.OneDrivePassword,
		proxy: cfg.OneDriveProxy == 1, knownFolders: make(map[string]struct{})}, nil
}

func (d *Driver) accessToken(ctx context.Context) (string, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.token != "" && time.Now().Add(time.Minute).Before(d.expires) {
		return d.token, nil
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	values := url.Values{"client_id": {d.clientID}, "username": {d.username}, "password": {d.password},
		"grant_type": {"password"}, "scope": {"https://graph.microsoft.com/.default"}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, d.tokenURL, strings.NewReader(values.Encode()))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	res, err := d.client.Do(req)
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return "", httpError("OAuth", res.StatusCode)
	}
	var result struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   int    `json:"expires_in"`
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&result); err != nil {
		return "", err
	}
	if result.AccessToken == "" || result.ExpiresIn <= 0 {
		return "", errors.New("OneDrive OAuth 未返回有效 access_token")
	}
	d.token, d.expires = result.AccessToken, time.Now().Add(time.Duration(result.ExpiresIn)*time.Second)
	return d.token, nil
}

func httpError(operation string, status int) error {
	return &storage.HTTPError{Backend: "OneDrive", Operation: operation, StatusCode: status}
}

func (d *Driver) request(ctx context.Context, method, endpoint string, source io.Reader, size int64, contentType string, auth bool) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, endpoint, source)
	if err != nil {
		return nil, err
	}
	if source != nil {
		req.ContentLength = size
		if size == 0 {
			req.Body = http.NoBody
		}
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	if auth {
		token, err := d.accessToken(ctx)
		if err != nil {
			return nil, err
		}
		req.Header.Set("Authorization", "Bearer "+token)
	}
	res, err := d.client.Do(req)
	if err == nil && auth && res.StatusCode == http.StatusUnauthorized {
		d.mu.Lock()
		d.token = ""
		d.mu.Unlock()
	}
	return res, err
}

func escaped(name string) string {
	parts := strings.Split(name, "/")
	for i := range parts {
		parts[i] = url.PathEscape(parts[i])
	}
	return strings.Join(parts, "/")
}

func (d *Driver) itemURL(fullPath string) string {
	base := d.graphURL + "/me/drive/root"
	if fullPath != "" && fullPath != "." {
		base += ":/" + escaped(fullPath) + ":"
	}
	return base
}

func (d *Driver) fullPath(name string) (string, error) {
	if err := storage.ValidatePath(name); err != nil {
		return "", err
	}
	return path.Join(d.root, name), nil
}

func (d *Driver) hasKnownFolder(folder string) bool {
	if folder == "" || folder == "." {
		return true
	}
	d.mu.Lock()
	_, ok := d.knownFolders[folder]
	d.mu.Unlock()
	return ok
}

func (d *Driver) rememberFolder(folder string) {
	if folder == "" || folder == "." {
		return
	}
	d.mu.Lock()
	if d.knownFolders == nil {
		d.knownFolders = make(map[string]struct{})
	}
	if len(d.knownFolders) >= maxFolderCache {
		clear(d.knownFolders)
	}
	d.knownFolders[folder] = struct{}{}
	d.mu.Unlock()
}

func (d *Driver) forgetFolderTree(target string) {
	if target == "" || target == "." {
		return
	}
	prefix := target + "/"
	d.mu.Lock()
	for folder := range d.knownFolders {
		if folder == target || strings.HasPrefix(folder, prefix) {
			delete(d.knownFolders, folder)
		}
	}
	d.mu.Unlock()
}

func (d *Driver) ensureParents(ctx context.Context, fullPath string) error {
	targetDir := path.Dir(fullPath)
	if d.hasKnownFolder(targetDir) {
		return nil
	}
	parent := ""
	for _, part := range strings.Split(targetDir, "/") {
		if part == "" || part == "." {
			continue
		}
		folder := path.Join(parent, part)
		if d.hasKnownFolder(folder) {
			parent = folder
			continue
		}
		res, err := d.request(ctx, http.MethodGet, d.itemURL(folder), nil, 0, "", true)
		if err != nil {
			return err
		}
		status := res.StatusCode
		res.Body.Close()
		if status == http.StatusNotFound {
			body, _ := json.Marshal(map[string]interface{}{"name": part, "folder": map[string]interface{}{}, "@microsoft.graph.conflictBehavior": "fail"})
			res, err = d.request(ctx, http.MethodPost, d.itemURL(parent)+"/children", bytes.NewReader(body), int64(len(body)), "application/json", true)
			if err != nil {
				return err
			}
			status = res.StatusCode
			res.Body.Close()
			if status == http.StatusConflict {
				// 并发创建时确认另一个请求已建立该目录。
				res, err = d.request(ctx, http.MethodGet, d.itemURL(folder), nil, 0, "", true)
				if err != nil {
					return err
				}
				status = res.StatusCode
				res.Body.Close()
			}
		}
		if status != http.StatusOK && status != http.StatusCreated {
			return httpError("create folder", status)
		}
		d.rememberFolder(folder)
		parent = folder
	}
	return nil
}

type checkedReader struct {
	ctx    context.Context
	source io.Reader
}

func (r checkedReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.source.Read(p)
}

type sizedUploadSource interface {
	io.ReadSeeker
	io.ReaderAt
}

// Graph 上传需要完整长度；流式源使用受限缓冲写临时文件，超过 4 MiB 时按 Graph 会话协议分段发送。
func (d *Driver) SaveFile(ctx context.Context, source io.Reader, name, contentType string) error {
	fullPath, err := d.fullPath(name)
	if err != nil {
		return err
	}
	if d.temp != "" {
		if err := os.MkdirAll(d.temp, 0700); err != nil {
			return err
		}
	}
	file, err := os.CreateTemp(d.temp, "onedrive-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	defer file.Close()
	size, err := io.CopyBuffer(file, checkedReader{ctx, source}, make([]byte, 64*1024))
	if err != nil {
		return err
	}
	return d.uploadKnownSource(ctx, fullPath, file, size, contentType)
}

func (d *Driver) uploadKnownSource(ctx context.Context, fullPath string, source sizedUploadSource, size int64, contentType string) error {
	for attempt := 0; attempt < 2; attempt++ {
		if _, err := source.Seek(0, io.SeekStart); err != nil {
			return err
		}
		if err := d.ensureParents(ctx, fullPath); err != nil {
			return err
		}
		if size <= simpleUploadLimit {
			res, err := d.request(ctx, http.MethodPut, d.itemURL(fullPath)+"/content", source, size, contentType, true)
			if err != nil {
				return err
			}
			status := res.StatusCode
			res.Body.Close()
			if status == 200 || status == 201 {
				return nil
			}
			if status == http.StatusNotFound && attempt == 0 {
				d.forgetFolderTree(path.Dir(fullPath))
				continue
			}
			return httpError("upload", status)
		}
		body := []byte(`{"item":{"@microsoft.graph.conflictBehavior":"replace"}}`)
		res, err := d.request(ctx, http.MethodPost, d.itemURL(fullPath)+"/createUploadSession", bytes.NewReader(body), int64(len(body)), "application/json", true)
		if err != nil {
			return err
		}
		if res.StatusCode != 200 && res.StatusCode != 201 {
			status := res.StatusCode
			res.Body.Close()
			if status == http.StatusNotFound && attempt == 0 {
				d.forgetFolderTree(path.Dir(fullPath))
				continue
			}
			return httpError("create upload session", status)
		}
		var session struct {
			UploadURL string `json:"uploadUrl"`
		}
		err = json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&session)
		res.Body.Close()
		if err != nil {
			return err
		}
		endpoint, err := url.Parse(session.UploadURL)
		if err != nil || endpoint.Host == "" || (endpoint.Scheme != "https" && endpoint.Scheme != "http") {
			return errors.New("OneDrive 返回无效上传会话 URL")
		}
		committed := false
		defer func() {
			if !committed {
				cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
				defer cancel()
				if res, err := d.request(cleanupCtx, http.MethodDelete, session.UploadURL, nil, 0, "", false); err == nil {
					res.Body.Close()
				}
			}
		}()
		for offset := int64(0); offset < size; {
			length := min(int64(uploadPartSize), size-offset)
			req, err := http.NewRequestWithContext(ctx, http.MethodPut, session.UploadURL, io.NewSectionReader(source, offset, length))
			if err != nil {
				return err
			}
			req.ContentLength = length
			req.Header.Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", offset, offset+length-1, size))
			req.Header.Set("Content-Type", "application/octet-stream")
			// uploadUrl 已包含授权，不能附加 Graph Bearer token。
			res, err := d.client.Do(req)
			if err != nil {
				return err
			}
			status := res.StatusCode
			res.Body.Close()
			offset += length
			if offset == size {
				if status != 200 && status != 201 {
					return httpError("finish upload", status)
				}
			} else if status != 202 {
				return httpError("upload range", status)
			}
		}
		committed = true
		return nil
	}
	return httpError("upload", http.StatusNotFound)
}

type driveItem struct {
	Size        int64                  `json:"size"`
	DownloadURL string                 `json:"@microsoft.graph.downloadUrl"`
	Modified    time.Time              `json:"lastModifiedDateTime"`
	ETag        string                 `json:"eTag"`
	Folder      map[string]interface{} `json:"folder"`
}

func (d *Driver) stat(ctx context.Context, name string) (*driveItem, error) {
	fullPath, err := d.fullPath(name)
	if err != nil {
		return nil, err
	}
	res, err := d.request(ctx, http.MethodGet, d.itemURL(fullPath), nil, 0, "", true)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return nil, httpError("stat", res.StatusCode)
	}
	var item driveItem
	if err := json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&item); err != nil {
		return nil, err
	}
	return &item, nil
}

func (d *Driver) DeleteFile(ctx context.Context, file storage.StoredFile) error {
	fullPath, err := d.fullPath(file.GetRelativePath())
	if err != nil {
		return err
	}
	res, err := d.request(ctx, http.MethodDelete, d.itemURL(fullPath), nil, 0, "", true)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode == 204 || res.StatusCode == 404 {
		d.forgetFolderTree(fullPath)
		return nil
	}
	return httpError("delete", res.StatusCode)
}

func (d *Driver) GetFileURL(ctx context.Context, file storage.StoredFile) (string, error) {
	if d.proxy {
		return "", nil
	}
	item, err := d.stat(ctx, file.GetRelativePath())
	if err != nil {
		return "", err
	}
	return item.DownloadURL, nil
}

func (d *Driver) GetFileResponse(ctx context.Context, file storage.StoredFile) (*storage.StoredDownload, error) {
	item, err := d.stat(ctx, file.GetRelativePath())
	if err != nil {
		return nil, err
	}
	if item.Folder != nil {
		return nil, errors.New("OneDrive 对象不是普通文件")
	}
	endpoint, err := url.Parse(item.DownloadURL)
	if err != nil || endpoint.Host == "" || (endpoint.Scheme != "http" && endpoint.Scheme != "https") {
		return nil, errors.New("OneDrive 未返回有效下载 URL")
	}
	res, err := d.request(ctx, http.MethodGet, item.DownloadURL, nil, 0, "", false)
	if err != nil {
		return nil, err
	}
	if res.StatusCode != 200 {
		res.Body.Close()
		return nil, httpError("download", res.StatusCode)
	}
	size := item.Size
	if res.ContentLength >= 0 {
		size = res.ContentLength
	}
	etag := res.Header.Get("ETag")
	if etag == "" {
		etag = item.ETag
	}
	return &storage.StoredDownload{Stream: res.Body, ContentSize: size, ModTime: item.Modified,
		Headers:   map[string]string{"ETag": etag},
		MediaType: res.Header.Get("Content-Type"), Filename: file.Prefix + file.Suffix}, nil
}

func (d *Driver) FileExists(ctx context.Context, name string) (bool, error) {
	item, err := d.stat(ctx, name)
	var status *storage.HTTPError
	if errors.As(err, &status) && status.StatusCode == 404 {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return item.Folder == nil, nil
}

func (d *Driver) GeneratePresignedUploadURL(context.Context, string, time.Duration) (string, error) {
	return "", nil
}

func chunkDirectory(id, name string) (string, error) {
	if err := storage.ValidateUploadID(id); err != nil {
		return "", err
	}
	if err := storage.ValidatePath(name); err != nil {
		return "", err
	}
	return path.Join(path.Dir(name), "chunks", id), nil
}

func (d *Driver) SaveChunk(ctx context.Context, id string, index int, data []byte, hash, name string) error {
	directory, err := chunkDirectory(id, name)
	if err != nil {
		return err
	}
	if index < 0 {
		return errors.New("invalid chunk index")
	}
	fullPath, err := d.fullPath(path.Join(directory, fmt.Sprintf("%d.part", index)))
	if err != nil {
		return err
	}
	return d.uploadKnownSource(ctx, fullPath, bytes.NewReader(data), int64(len(data)), "application/octet-stream")
}

func (d *Driver) MergeChunks(ctx context.Context, id string, total, size int, name string, records map[int]string) (string, string, error) {
	directory, err := chunkDirectory(id, name)
	if err != nil {
		return "", "", err
	}
	hash, err := storage.MergeStream(ctx, total, size, records, func(index int) (io.ReadCloser, error) {
		object, err := d.GetFileResponse(ctx, storage.StoredFile{FilePath: directory, UUIDFileName: fmt.Sprintf("%d.part", index)})
		if err != nil {
			return nil, err
		}
		return object.Stream, nil
	}, func(source io.Reader) error { return d.SaveFile(ctx, source, name, "application/octet-stream") })
	return name, hash, err
}

func (d *Driver) CleanChunks(ctx context.Context, id, name string) error {
	directory, err := chunkDirectory(id, name)
	if err != nil {
		return err
	}
	return d.DeleteFile(ctx, storage.StoredFile{UUIDFileName: directory})
}

func (d *Driver) Close() error { d.client.CloseIdleConnections(); return nil }
