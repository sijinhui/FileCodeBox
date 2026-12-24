package validator

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestSanitizeFilename(t *testing.T) {
	cases := []struct {
		input    string
		expected string
	}{
		{"normal.txt", "normal.txt"},
		{"../path/traversal.png", "traversal.png"},
		{"file with space.pdf", "file_with_space.pdf"},
		{"file:bad*chars?.doc", "file_bad_chars_.doc"},
		{"___multiple___under__.zip", "multiple_under_.zip"},
		{"", "unnamed_file"},
	}

	for _, c := range cases {
		out := SanitizeFilename(c.input)
		if out != c.expected {
			t.Errorf("SanitizeFilename(%q) = %q, expected %q", c.input, out, c.expected)
		}
	}
}

func TestSanitizeFilenameUTF8Boundary(t *testing.T) {
	// 255 bytes is not divisible by 3 or 4 when offset by prefix, ensuring byte-slicing would corrupt UTF-8.
	inputs := []string{
		"a" + strings.Repeat("中", 100),  // 1 + 300 bytes -> should keep 1 + 84*3 = 253 bytes
		"ab" + strings.Repeat("文", 100), // 2 + 300 bytes -> should keep 2 + 84*3 = 254 bytes
		strings.Repeat("😀", 80),         // 320 bytes -> should keep 63*4 = 252 bytes
		"a" + strings.Repeat("😀", 80),   // 1 + 320 bytes -> should keep 1 + 63*4 = 253 bytes
	}
	for _, in := range inputs {
		out := SanitizeFilename(in)
		if len(out) == 0 || len(out) > 255 {
			t.Errorf("SanitizeFilename(%q): byte len %d out of range (1..255)", in[:16], len(out))
		}
		if !utf8.ValidString(out) {
			t.Errorf("SanitizeFilename(%q): produced invalid UTF-8 (%x)", in[:16], out)
		}
		if !strings.HasPrefix(in, out) {
			t.Errorf("SanitizeFilename(%q): truncated output is not a prefix of input", in[:16])
		}
	}
}

func TestValidateFileType(t *testing.T) {
	allowed := []string{"png", "jpg", "pdf"}
	if !ValidateFileType("photo.png", allowed) {
		t.Fatal("expected photo.png to be allowed")
	}
	if !ValidateFileType("PHOTO.JPG", allowed) {
		t.Fatal("expected uppercase PHOTO.JPG to be allowed")
	}
	if ValidateFileType("malicious.exe", allowed) {
		t.Fatal("expected malicious.exe to be rejected")
	}
	// wildcard test
	if !ValidateFileType("any.exe", []string{"*"}) {
		t.Fatal("expected * wildcard to allow any extension")
	}
}

func TestValidateFileMagic(t *testing.T) {
	pngHeader := []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR")
	fakePngHeader := []byte("MZ\x90\x00\x03\x00\x00\x00\x04\x00") // exe header disguised as png

	// Genuine PNG
	if err := ValidateFileMagic("image.png", "image/png", pngHeader, []string{"*"}); err != nil {
		t.Fatalf("expected valid png, got %v", err)
	}

	// Fake PNG (exe disguised as png)
	if err := ValidateFileMagic("image.png", "image/png", fakePngHeader, []string{"*"}); err == nil {
		t.Fatal("expected spoofed png to be rejected")
	}

	// Extension mismatch
	if err := ValidateFileMagic("image.jpg", "image/jpeg", pngHeader, []string{"*"}); err == nil {
		t.Fatal("expected jpg with png header to be rejected")
	}

	// Disallowed type
	if err := ValidateFileMagic("document.pdf", "application/pdf", []byte("%PDF-1.4"), []string{"png", "jpg"}); err == nil {
		t.Fatal("expected pdf to be disallowed when only png, jpg allowed")
	}

	// MIME wildcard allow
	if err := ValidateFileMagic("image.png", "image/png", pngHeader, []string{"image/*"}); err != nil {
		t.Fatalf("expected image/* wildcard to allow image/png, got %v", err)
	}
}
