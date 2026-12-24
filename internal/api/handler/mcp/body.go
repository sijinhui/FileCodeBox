package mcp

import (
	"bufio"
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"os"
	"strconv"
	"strings"
)

// A text share may contain 222 KiB of characters escaped as six-byte JSON
// sequences. Bound the envelope separately from the much larger file payload.
const maxEnvelope = 1536 << 10

var errEnvelopeTooLarge = errors.New("MCP metadata too large")
var errBadJSON = errors.New("invalid MCP JSON")
var errBadBase64 = errors.New("无效的 Base64")

type attachment struct {
	marker  string
	file    *os.File
	size    int64
	invalid bool
}

func (a *attachment) close() {
	if a.file != nil {
		a.file.Close()
		os.Remove(a.file.Name())
	}
}

// Keep the JSON-RPC document intact for encoding/json, replacing only a
// content_base64 string with a per-request reference. This also works when
// the client sends arguments before the tool name or uses chunked HTTP.
// The caller owns the attachment even if parsing the rest of the body fails.
func readEnvelope(body io.Reader, a *attachment) ([]byte, error) {
	in := bufio.NewReaderSize(body, 32<<10)
	var out bytes.Buffer
	var key, capture bool
	for {
		b, err := in.ReadByte()
		if err == io.EOF {
			return out.Bytes(), nil
		}
		if err != nil {
			return nil, err
		}
		if out.Len() >= maxEnvelope {
			return nil, errEnvelopeTooLarge
		}
		out.WriteByte(b)
		switch b {
		case ' ', '\t', '\r', '\n':
			continue
		case ':':
			capture = key
			key = false
		case '"':
			if capture {
				if a.file != nil {
					return nil, errBadJSON
				}
				if err := a.decode(in); err != nil {
					return nil, err
				}
				a.marker = "@" + rand.Text()
				out.WriteString(a.marker)
				out.WriteByte('"')
				capture = false
				continue
			}
			start := out.Len() - 1
			escaped := false
			for {
				c, err := in.ReadByte()
				if err != nil {
					return nil, err
				}
				if out.Len() >= maxEnvelope {
					return nil, errEnvelopeTooLarge
				}
				out.WriteByte(c)
				if !escaped && c == '"' {
					break
				}
				escaped = !escaped && c == '\\'
			}
			key = false
			if out.Len()-start <= 6*len("content_base64")+2 {
				var name string
				key = json.Unmarshal(out.Bytes()[start:], &name) == nil && strings.EqualFold(name, "content_base64")
			}
		default:
			key = false
			capture = false
		}
	}
}

// Decode integral Base64 quartets in bounded batches. Hold the final quartet
// until the closing quote, so padding cannot terminate a non-final batch.
func (a *attachment) decode(in *bufio.Reader) error {
	f, err := os.CreateTemp("", "fcb-mcp-*")
	if err != nil {
		return err
	}
	a.file = f
	var encoded [32 << 10]byte
	var decoded [24 << 10]byte
	used := 0
	for {
		c, err := in.ReadByte()
		if err != nil {
			return err
		}
		last := c == '"'
		if !last {
			if c < 0x20 {
				return errBadJSON
			}
			if c == '\\' {
				// JSON allows escaped slash and ASCII Unicode escapes in Base64.
				c, err = in.ReadByte()
				if err != nil {
					return err
				}
				switch c {
				case '/':
				case 'u':
					var raw [4]byte
					if _, err := io.ReadFull(in, raw[:]); err != nil {
						return err
					}
					n, err := strconv.ParseUint(string(raw[:]), 16, 16)
					if err != nil {
						return errBadJSON
					}
					if n > 127 {
						a.invalid = true
					}
					c = byte(n)
				case '"', '\\', 'b', 'f', 'n', 'r', 't':
					a.invalid = true
				default:
					return errBadJSON
				}
			}
			if c == '\n' || c == '\r' {
				a.invalid = true
			}
			encoded[used] = c
			used++
			if used < len(encoded) {
				continue
			}
		}
		count := used
		if !last {
			count -= 4
		}
		if !a.invalid {
			n, err := base64.StdEncoding.Strict().Decode(decoded[:], encoded[:count])
			if err != nil || !last && encoded[count-1] == '=' {
				a.invalid = true
			} else {
				if _, err := f.Write(decoded[:n]); err != nil {
					return err
				}
				a.size += int64(n)
			}
		}
		if last {
			_, err = f.Seek(0, io.SeekStart)
			return err
		}
		used = copy(encoded[:], encoded[count:used])
	}
}
