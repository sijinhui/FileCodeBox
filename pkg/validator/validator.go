package validator

import (
	"bytes"
	"errors"
	"mime"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"
)

var (
	illegalCharsRegex = regexp.MustCompile(`[\\/*?:"<>|\x00-\x1F]`)
	multiUnderscore   = regexp.MustCompile(`_+`)
)

var (
	ErrDisallowedType    = errors.New("不允许上传该类型文件")
	ErrExtensionMismatch = errors.New("文件内容与扩展名不匹配，疑似伪造类型")
	ErrMimeMismatch      = errors.New("文件内容与 Content-Type 不匹配，疑似伪造类型")
)

// SanitizeFilename 安全清理文件名，完全对齐 Python 原版 core/utils.py
func SanitizeFilename(filename string) string {
	cleaned := filepath.Base(filename)
	// 替换非法字符为下划线
	cleaned = illegalCharsRegex.ReplaceAllString(cleaned, "_")
	// 空格替换为下划线
	cleaned = strings.ReplaceAll(cleaned, " ", "_")
	// 合并连续下划线
	cleaned = multiUnderscore.ReplaceAllString(cleaned, "_")
	// 去除首尾特殊字符
	cleaned = strings.Trim(cleaned, "._")
	if cleaned == "" {
		cleaned = "unnamed_file"
	}
	if len(cleaned) > 255 {
		cleaned = truncateUTF8Bytes(cleaned, 255)
	}
	return cleaned
}

func truncateUTF8Bytes(s string, maxBytes int) string {
	if maxBytes <= 0 {
		return ""
	}
	if len(s) <= maxBytes {
		return s
	}
	end := 0
	for i, r := range s {
		next := i + utf8.RuneLen(r)
		if next > maxBytes {
			break
		}
		end = next
	}
	return s[:end]
}

// FileKind 文件魔数与类型元数据定义
type FileKind struct {
	Name       string
	Extensions []string
	Mimes      []string
	Signatures [][]byte
}

var FileKinds = []FileKind{
	{Name: "png", Extensions: []string{".png"}, Mimes: []string{"image/png"}, Signatures: [][]byte{[]byte("\x89PNG\r\n\x1a\n")}},
	{Name: "jpg", Extensions: []string{".jpg", ".jpeg"}, Mimes: []string{"image/jpeg"}, Signatures: [][]byte{[]byte("\xff\xd8\xff")}},
	{Name: "gif", Extensions: []string{".gif"}, Mimes: []string{"image/gif"}, Signatures: [][]byte{[]byte("GIF87a"), []byte("GIF89a")}},
	{Name: "webp", Extensions: []string{".webp"}, Mimes: []string{"image/webp"}, Signatures: [][]byte{}},
	{Name: "bmp", Extensions: []string{".bmp"}, Mimes: []string{"image/bmp", "image/x-ms-bmp"}, Signatures: [][]byte{[]byte("BM")}},
	{Name: "pdf", Extensions: []string{".pdf"}, Mimes: []string{"application/pdf"}, Signatures: [][]byte{[]byte("%PDF")}},
	{
		Name:       "zip",
		Extensions: []string{".zip", ".docx", ".xlsx", ".pptx", ".apk", ".jar"},
		Mimes: []string{
			"application/zip",
			"application/x-zip-compressed",
			"application/vnd.openxmlformats-officedocument.wordprocessingml.document",
			"application/vnd.openxmlformats-officedocument.spreadsheetml.sheet",
			"application/vnd.openxmlformats-officedocument.presentationml.presentation",
			"application/java-archive",
			"application/vnd.android.package-archive",
		},
		Signatures: [][]byte{[]byte("PK\x03\x04"), []byte("PK\x05\x06"), []byte("PK\x07\x08")},
	},
	{
		Name:       "rar",
		Extensions: []string{".rar"},
		Mimes:      []string{"application/x-rar-compressed", "application/vnd.rar"},
		Signatures: [][]byte{[]byte("Rar!\x1a\x07\x00"), []byte("Rar!\x1a\x07\x01\x00")},
	},
	{Name: "7z", Extensions: []string{".7z"}, Mimes: []string{"application/x-7z-compressed"}, Signatures: [][]byte{[]byte("7z\xbc\xaf'\x1c")}},
	{Name: "gz", Extensions: []string{".gz", ".tgz"}, Mimes: []string{"application/gzip", "application/x-gzip"}, Signatures: [][]byte{[]byte("\x1f\x8b")}},
	{Name: "mp3", Extensions: []string{".mp3"}, Mimes: []string{"audio/mpeg"}, Signatures: [][]byte{[]byte("ID3"), []byte("\xff\xfb"), []byte("\xff\xf3"), []byte("\xff\xf2")}},
	{Name: "mp4", Extensions: []string{".mp4", ".m4a", ".mov"}, Mimes: []string{"video/mp4", "audio/mp4", "video/quicktime"}, Signatures: [][]byte{}},
	{Name: "exe", Extensions: []string{".exe", ".dll", ".sys"}, Mimes: []string{"application/x-msdownload", "application/x-dosexec"}, Signatures: [][]byte{[]byte("MZ")}},
	{Name: "elf", Extensions: []string{".elf", ".so", ".o"}, Mimes: []string{"application/x-executable"}, Signatures: [][]byte{[]byte("\x7fELF")}},
}

var knownExtensions map[string]bool

func init() {
	knownExtensions = make(map[string]bool)
	for _, kind := range FileKinds {
		for _, ext := range kind.Extensions {
			knownExtensions[strings.ToLower(ext)] = true
		}
	}
}

// DetectFileKind 根据文件头魔数探测文件类型
func DetectFileKind(header []byte) *FileKind {
	if len(header) == 0 {
		return nil
	}

	if len(header) >= 12 && bytes.HasPrefix(header, []byte("RIFF")) && bytes.Equal(header[8:12], []byte("WEBP")) {
		for _, kind := range FileKinds {
			if kind.Name == "webp" {
				return &kind
			}
		}
	}

	if len(header) >= 12 && bytes.Equal(header[4:8], []byte("ftyp")) {
		for _, kind := range FileKinds {
			if kind.Name == "mp4" {
				return &kind
			}
		}
	}

	type matchCandidate struct {
		sigLen int
		kind   FileKind
	}
	var candidates []matchCandidate

	for _, kind := range FileKinds {
		for _, sig := range kind.Signatures {
			if len(sig) > 0 && bytes.HasPrefix(header, sig) {
				candidates = append(candidates, matchCandidate{sigLen: len(sig), kind: kind})
			}
		}
	}

	if len(candidates) == 0 {
		return nil
	}

	sort.Slice(candidates, func(i, j int) bool {
		return candidates[i].sigLen > candidates[j].sigLen
	})

	res := candidates[0].kind
	return &res
}

// matchAllowRule 匹配单条规则 (支持 "*", "*/*", MIME 匹配如 "image/*", 或扩展名 ".pdf")
func matchAllowRule(rule, filename, contentType string) bool {
	rule = strings.ToLower(strings.TrimSpace(rule))
	if rule == "*" || rule == "*/*" {
		return true
	}
	if strings.Contains(rule, "/") {
		if matched, err := filepath.Match(rule, contentType); err == nil && matched {
			return true
		}
		return false
	}
	ext := rule
	if !strings.HasPrefix(ext, ".") {
		ext = "." + ext
	}
	return strings.HasSuffix(filename, ext)
}

// IsTypeAllowed 判断文件类型是否在允许白名单内
func IsTypeAllowed(filename string, contentType string, allowedRules []string) bool {
	if len(allowedRules) == 0 {
		return true
	}
	for _, rule := range allowedRules {
		if rule == "*" || rule == "*/*" {
			return true
		}
	}

	normName := strings.ToLower(strings.TrimSpace(filename))
	normType := strings.ToLower(strings.TrimSpace(contentType))

	for _, rule := range allowedRules {
		if matchAllowRule(rule, normName, normType) {
			return true
		}
	}
	return false
}

// Initialization has a name but no trusted body yet. Infer its declared MIME
// from the extension; later magic checks still validate recognized contents.
func IsDeclaredTypeAllowed(filename string, rules []string) bool {
	return IsTypeAllowed(filename, DeclaredContentType(filename), rules)
}

func DeclaredContentType(filename string) string {
	contentType := mime.TypeByExtension(strings.ToLower(filepath.Ext(filename)))
	if parsed, _, err := mime.ParseMediaType(contentType); err == nil {
		return parsed
	}
	return contentType
}

func ValidateFileType(filename string, allowedTypes []string) bool {
	return IsDeclaredTypeAllowed(filename, allowedTypes)
}

// FileTypeEvidence contains only server-derived type metadata, never body bytes.
// It can be retained for policy revalidation after staging metadata is removed.
type FileTypeEvidence struct {
	Empty bool   `json:"empty"`
	Kind  string `json:"kind"`
}

func InspectFileType(header []byte) FileTypeEvidence {
	evidence := FileTypeEvidence{Empty: len(header) == 0}
	if kind := DetectFileKind(header); kind != nil {
		evidence.Kind = kind.Name
	}
	return evidence
}

// ValidateFileMagic 结合文件名、MIME 和前 64 字节魔数做防伪造校验。
func ValidateFileMagic(filename string, contentType string, header []byte, allowedRules []string) error {
	return ValidateFileEvidence(filename, contentType, InspectFileType(header), allowedRules)
}

// ValidateFileEvidence accepts only evidence previously derived by the server.
func ValidateFileEvidence(filename, contentType string, evidence FileTypeEvidence, allowedRules []string) error {
	if contentType == "" {
		contentType = DeclaredContentType(filename)
	}
	if parsed, _, err := mime.ParseMediaType(contentType); err == nil {
		contentType = parsed
	}
	if !IsTypeAllowed(filename, contentType, allowedRules) {
		return ErrDisallowedType
	}
	if evidence.Empty {
		if evidence.Kind != "" {
			return ErrDisallowedType
		}
		return nil
	}

	claimedExt := strings.ToLower(filepath.Ext(filename))
	claimedMime := strings.ToLower(strings.TrimSpace(contentType))
	var detected *FileKind
	for i := range FileKinds {
		if FileKinds[i].Name == evidence.Kind {
			detected = &FileKinds[i]
			break
		}
	}
	if evidence.Kind != "" && detected == nil {
		return ErrDisallowedType
	}

	if knownExtensions[claimedExt] {
		if detected == nil {
			return ErrExtensionMismatch
		}
		extMatched := false
		for _, ext := range detected.Extensions {
			if strings.ToLower(ext) == claimedExt {
				extMatched = true
				break
			}
		}
		if !extMatched {
			return ErrExtensionMismatch
		}
	}

	if claimedMime != "" {
		isKnownMime := false
		for _, kind := range FileKinds {
			for _, m := range kind.Mimes {
				if strings.ToLower(m) == claimedMime {
					isKnownMime = true
					break
				}
			}
			if isKnownMime {
				break
			}
		}

		if isKnownMime {
			if detected == nil {
				return ErrMimeMismatch
			}
			mimeMatched := false
			for _, m := range detected.Mimes {
				if strings.ToLower(m) == claimedMime {
					mimeMatched = true
					break
				}
			}
			if !mimeMatched {
				return ErrMimeMismatch
			}
		}
	}

	hasStar := false
	for _, rule := range allowedRules {
		if rule == "*" || rule == "*/*" {
			hasStar = true
			break
		}
	}

	if detected != nil && !hasStar && len(allowedRules) > 0 {
		allowedByDetected := false
		for _, ext := range detected.Extensions {
			mimes := detected.Mimes
			if len(mimes) == 0 {
				mimes = []string{""}
			}
			for _, mime := range mimes {
				if IsTypeAllowed("file"+ext, mime, allowedRules) {
					allowedByDetected = true
					break
				}
			}
			if allowedByDetected {
				break
			}
		}
		if !allowedByDetected {
			return ErrDisallowedType
		}
	}

	return nil
}

// ValidateExpireStyle 校验有效期方式是否在白名单内
func ValidateExpireStyle(style string, allowedStyles []string) bool {
	for _, s := range allowedStyles {
		if style == s {
			return true
		}
	}
	return false
}
