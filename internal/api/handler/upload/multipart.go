package upload

import (
	"errors"
	"io"
	"mime"
	"mime/multipart"
	"net/http"

	"filecodebox/internal/service"
)

// SingleFileStream never calls ParseMultipartForm: the caller has already
// acquired admission and limited the body. Read through EOF before publishing.
func SingleFileStream(request *http.Request, field string) (io.Reader, string, error) {
	// mime/multipart otherwise allows megabytes of MIME headers before its
	// first part. Bound that phase independently of the declared file length.
	input := &multipartInput{reader: &io.LimitedReader{R: request.Body, N: 64 * 1024}}
	reader, err := multipartReader(request, input)
	if err != nil {
		return nil, "", err
	}
	part, err := reader.NextPart()
	if err != nil || part.FormName() != field || part.FileName() == "" {
		return nil, "", service.ErrUploadSizeMismatch
	}
	input.reader = request.Body
	return &soleFileReader{part: part, multipart: reader}, part.Header.Get("Content-Type"), nil
}

func multipartReader(request *http.Request, input io.Reader) (*multipart.Reader, error) {
	mediaType, parameters, err := mime.ParseMediaType(request.Header.Get("Content-Type"))
	boundary := parameters["boundary"]
	if err != nil || mediaType != "multipart/form-data" || boundary == "" || len(boundary) > 70 {
		return nil, service.ErrUploadSizeMismatch
	}
	return multipart.NewReader(input, boundary), nil
}

type multipartInput struct{ reader io.Reader }

func (r *multipartInput) Read(p []byte) (int, error) { return r.reader.Read(p) }

type soleFileReader struct {
	part      *multipart.Part
	multipart *multipart.Reader
	done      bool
}

func (r *soleFileReader) Read(p []byte) (int, error) {
	if r.done {
		return 0, io.EOF
	}
	n, err := r.part.Read(p)
	if err == io.EOF {
		r.done = true
		if _, nextErr := r.multipart.NextPart(); nextErr != io.EOF {
			return n, service.ErrUploadSizeMismatch
		}
	} else if errors.Is(err, io.ErrUnexpectedEOF) {
		return n, service.ErrUploadSizeMismatch
	}
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		return n, service.ErrUploadSizeMismatch
	}
	return n, err
}
