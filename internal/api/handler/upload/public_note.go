package upload

import (
	"errors"
	"io"
	"net/http"

	"filecodebox/internal/api/httpx"
)

// A nil note means omission; an explicit empty note must still match init.
type PublicNoteRequest struct {
	PublicNote *string `json:"public_note" form:"public_note"`
}

func (r PublicNoteRequest) Notes() []string {
	if r.PublicNote == nil {
		return nil
	}
	return []string{*r.PublicNote}
}

// Legacy completion requests may have no body. New requests use the same
// bounded, strict parameter binding as delivery uploads.
func BindPublicNote(c *httpx.Context, target interface{}, fields ...string) error {
	if c.Request.Body == nil || c.Request.Body == http.NoBody || c.Request.ContentLength == 0 {
		return nil
	}
	err := BindStrict(c, target, append([]string{"public_note"}, fields...)...)
	if errors.Is(err, io.EOF) {
		return nil
	}
	return err
}
