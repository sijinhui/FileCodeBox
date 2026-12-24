package middleware

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"net/http"
	"strings"
	"time"

	"filecodebox/internal/api/httpx"
)

// The original Vue clients persist only upload_id. Give them an opaque,
// single-session handle containing both the record ID and a random capability.
// A bare database ID (including one from a v2 session) never grants access.
func LegacyUpload(c *httpx.Context) {
	if c.GetHeader("X-Upload-Protocol") != "" || c.GetHeader("X-Upload-Token") != "" ||
		c.GetHeader("X-Delivery-Token") != "" || c.GetHeader("X-Management-Token") != "" {
		return
	}
	id := c.Param("upload_id")
	var credential string
	if id == "" && c.Request.Method == http.MethodPost {
		var secret [32]byte
		rand.Read(secret[:])
		credential = fmt.Sprintf("v2.%d.%x", time.Now().UnixMilli(), secret)
	} else {
		record, token, ok := strings.Cut(id, ".")
		if !ok || len(record) != 32 || len(token) != 81 || !strings.HasPrefix(token, "v2.") {
			return
		}
		if _, err := hex.DecodeString(record); err != nil {
			return
		}
		credential = token
		for i := range c.Params {
			if c.Params[i].Key == "upload_id" {
				c.Params[i].Value = record
			}
		}
	}
	c.Set("legacy_upload", credential)
	c.Request.Header.Set("X-Upload-Protocol", "2")
	c.Request.Header.Set("X-Upload-Token", credential)
}

func ClientUploadID(c *httpx.Context, id string) string {
	if credential := c.GetString("legacy_upload"); credential != "" {
		return id + "." + credential
	}
	return id
}
