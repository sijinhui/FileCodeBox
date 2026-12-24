package upload

import (
	"bytes"
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"os"

	"filecodebox/internal/service"
)

// Legacy clients may send expiration and note fields after the file, so we
// must finish reading the form before publishing. Keep only a small prefix
// in memory and spill larger files to a private, request-scoped file.
const FormMemoryLimit = 64 << 10

var ErrForm = errors.New("文件表单过大或格式错误")

type FileForm struct {
	Name, ContentType string
	Size              int64
	Content           io.ReadSeeker
	Fields            map[string]string
	temp              *os.File
}

func (f *FileForm) Close() {
	if f.temp != nil {
		f.temp.Close()
		os.Remove(f.temp.Name())
	}
}

func (f *FileForm) readFile(p *multipart.Part, maxSize int64) error {
	f.Name = p.FileName()
	f.ContentType = p.Header.Get("Content-Type")
	// maxSize is bounded by the request envelope.
	body := io.LimitReader(p, maxSize+1)
	prefix := make([]byte, FormMemoryLimit+1)
	n, err := io.ReadFull(body, prefix)
	if int64(n) > maxSize {
		return service.ErrUploadSizePolicy
	}
	if err == io.ErrUnexpectedEOF || err == io.EOF {
		f.Content = bytes.NewReader(prefix[:n])
		f.Size = int64(n)
		return nil
	}
	if err != nil {
		return err
	}
	f.temp, err = os.CreateTemp("", "fcb-form-*")
	if err != nil {
		return err
	}
	if _, err = f.temp.Write(prefix); err != nil {
		return err
	}
	rest, err := io.CopyBuffer(struct{ io.Writer }{f.temp}, body, prefix)
	if err != nil {
		return err
	}
	f.Size = int64(n) + rest
	if f.Size > maxSize {
		return service.ErrUploadSizePolicy
	}
	f.Content = f.temp
	_, err = f.temp.Seek(0, io.SeekStart)
	return err
}

func ReadFileForm(req *http.Request, maxSize int64) (*FileForm, error) {
	input := &multipartInput{reader: req.Body}
	reader, err := multipartReader(req, input)
	if err != nil {
		return nil, ErrForm
	}
	form := &FileForm{Fields: make(map[string]string)}
	valid := false
	defer func() {
		if !valid {
			form.Close()
		}
	}()
	for {
		// Bound each MIME header block independently of the file-size policy.
		input.reader = io.LimitReader(req.Body, 64<<10)
		part, err := reader.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, ErrForm
		}
		input.reader = req.Body
		key := part.FormName()
		if part.FileName() != "" {
			if key != "file" || form.Content != nil {
				return nil, ErrForm
			}
			if err := form.readFile(part, maxSize); err != nil {
				return nil, err
			}
			continue
		}
		if key != "expire_style" && key != "expire_value" && key != "public_note" {
			return nil, ErrForm
		}
		if _, exists := form.Fields[key]; exists {
			return nil, ErrForm
		}
		value, err := io.ReadAll(io.LimitReader(part, (16<<10)+1))
		if err != nil || len(value) > 16<<10 {
			return nil, ErrForm
		}
		form.Fields[key] = string(value)
	}
	if form.Content == nil {
		return nil, ErrForm
	}
	for k, values := range req.URL.Query() {
		_, exists := form.Fields[k]
		if exists || len(values) != 1 || (k != "expire_style" && k != "expire_value" && k != "public_note") {
			return nil, ErrForm
		}
	}
	valid = true
	return form, nil
}
