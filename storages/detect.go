package storages

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"image"
	"io"
	"mime"
	"path"
	"regexp"
	"strings"

	"github.com/gabriel-vasile/mimetype"
)

// MaxImagePixels caps width*height of an image that is decoded on upload. Decoders allocate the
// whole pixel buffer from the header, so a small file declaring huge dimensions (a decompression
// bomb) would otherwise exhaust memory. 40 MP covers photos from current phone cameras.
var MaxImagePixels int64 = 40_000_000

// ErrImageTooLarge is returned when an image's declared dimensions exceed MaxImagePixels.
var ErrImageTooLarge = errors.New("image dimensions exceed the allowed maximum")

var extensionPattern = regexp.MustCompile(`^\.[a-z0-9]{1,10}$`)

// DetectContentType returns the MIME type sniffed from head (the first bytes of the file, 3072 is
// enough) and the file extension to store the file with.
//
// Both come from the content, never from the client: a file named "photo.jpg" that is really HTML
// is "text/html" with ".html". The filename is only used for audio/video formats that have no
// magic bytes; then the extension is kept only if it maps to an audio/video type. Anything else
// that cannot be identified is "application/octet-stream" with no extension.
func DetectContentType(head []byte, filename string) (contentType, ext string) {
	detected := mimetype.Detect(head)
	contentType = detected.String()

	if contentType != "application/octet-stream" {
		return contentType, detected.Extension()
	}

	clientExt := strings.ToLower(path.Ext(path.Base(strings.ReplaceAll(filename, "\\", "/"))))
	if !extensionPattern.MatchString(clientExt) {
		return contentType, ""
	}

	byExt, _, err := mime.ParseMediaType(mime.TypeByExtension(clientExt))
	if err == nil && (strings.HasPrefix(byExt, "audio/") || strings.HasPrefix(byExt, "video/")) {
		return byExt, clientExt
	}

	return contentType, ""
}

// CheckImageDimensions reads only the image header from r and fails with ErrImageTooLarge when the
// declared size is above MaxImagePixels. Call it before decoding an untrusted image.
func CheckImageDimensions(r io.Reader) error {
	config, _, err := image.DecodeConfig(r)
	if err != nil {
		return fmt.Errorf("invalid image, err := %w", err)
	}

	if config.Width <= 0 || config.Height <= 0 || int64(config.Width)*int64(config.Height) > MaxImagePixels {
		return ErrImageTooLarge
	}

	return nil
}

// RandomFilename returns 32 random hex characters followed by ext. Stored names must not be
// derived from user input or time: predictable names let one user's upload land on another's.
func RandomFilename(ext string) string {
	random := make([]byte, 16)
	_, _ = rand.Read(random) // never fails since Go 1.24
	return hex.EncodeToString(random) + ext
}
