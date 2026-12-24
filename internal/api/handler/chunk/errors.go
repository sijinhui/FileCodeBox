package chunk

import (
	"filecodebox/internal/api/handler/upload"
	"filecodebox/internal/api/httpx"
)

func uploadError(c *httpx.Context, err error) { upload.Error(c, err) }
