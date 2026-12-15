package storages

import (
	"bytes"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"image"
	"image/png"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func headerFromBytes(t *testing.T, name string, data []byte) *multipart.FileHeader {
	t.Helper()
	var body bytes.Buffer
	w := multipart.NewWriter(&body)
	part, _ := w.CreateFormFile("f", name)
	_, _ = part.Write(data)
	_ = w.Close()
	req := httptest.NewRequest(http.MethodPost, "/", &body)
	req.Header.Set("Content-Type", w.FormDataContentType())
	if err := req.ParseMultipartForm(1 << 20); err != nil {
		t.Fatal(err)
	}
	return req.MultipartForm.File["f"][0]
}

func localUploadOf(t *testing.T, name string, data []byte) (*StorageData, error) {
	t.Helper()
	return NewStorageBase(headerFromBytes(t, name, data), "documents").UploadFiles()
}

func readStored(t *testing.T, data *StorageData) []byte {
	t.Helper()
	stored, err := os.ReadFile(filepath.Join(os.Getenv("LOCAL_STORAGE_PATH"), data.Type, data.Path, data.Filename))
	if err != nil {
		t.Fatal(err)
	}
	return stored
}

// pngWithSize encodes a 1x1 PNG, then rewrites the IHDR width/height (and its CRC) so the header
// declares width x height while the file stays tiny: a decompression bomb header.
func pngWithSize(t *testing.T, width, height uint32) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewGray(image.Rect(0, 0, 1, 1))); err != nil {
		t.Fatal(err)
	}
	data := buf.Bytes()
	// 8 byte signature, 4 byte length, "IHDR", then width and height
	binary.BigEndian.PutUint32(data[16:20], width)
	binary.BigEndian.PutUint32(data[20:24], height)
	binary.BigEndian.PutUint32(data[29:33], crc32.ChecksumIEEE(data[12:29]))
	return data
}

func TestUploadFilesSameNameDoesNotOverwrite(t *testing.T) {
	t.Setenv("LOCAL_STORAGE_PATH", t.TempDir())

	victim, err := localUploadOf(t, "invoice.pdf", []byte("%PDF-1.4 victim"))
	if err != nil {
		t.Fatal(err)
	}
	attacker, err := localUploadOf(t, "invoice.pdf", []byte("%PDF-1.4 attacker payload, longer than the victim"))
	if err != nil {
		t.Fatal(err)
	}

	if victim.Filename == attacker.Filename {
		t.Fatalf("both uploads got filename %q", victim.Filename)
	}
	if got := string(readStored(t, victim)); got != "%PDF-1.4 victim" {
		t.Errorf("victim file now contains %q", got)
	}
}

func TestLocalUploadRefusesExistingFile(t *testing.T) {
	dir := t.TempDir() + "/"
	if err := os.WriteFile(dir+"taken.txt", []byte("owner"), 0o640); err != nil {
		t.Fatal(err)
	}

	base := &StorageBase{}
	err := base.localUpload(FileData{StoragePath: dir, Filename: "taken.txt"}, 80, nil)
	if err == nil {
		t.Fatal("localUpload wrote into an existing file")
	}

	if got, _ := os.ReadFile(dir + "taken.txt"); string(got) != "owner" {
		t.Errorf("existing file changed to %q", got)
	}
}

func TestUploadFilesRejectsImageBomb(t *testing.T) {
	t.Setenv("LOCAL_STORAGE_PATH", t.TempDir())

	// 100000 x 100000 would need ~10 GB to decode
	_, err := localUploadOf(t, "bomb.png", pngWithSize(t, 100000, 100000))
	if !errors.Is(err, ErrImageTooLarge) {
		t.Fatalf("err = %v, want ErrImageTooLarge", err)
	}
}

func TestUploadFilesImageIsStoredAsJPEG(t *testing.T) {
	t.Setenv("LOCAL_STORAGE_PATH", t.TempDir())

	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewGray(image.Rect(0, 0, 4, 4))); err != nil {
		t.Fatal(err)
	}

	data, err := localUploadOf(t, "avatar.png", buf.Bytes())
	if err != nil {
		t.Fatal(err)
	}

	if data.Mime != ContentTypeJPEG || !strings.HasSuffix(data.Filename, ".jpg") {
		t.Errorf("got mime %q filename %q, want image/jpeg .jpg (images are re-encoded)", data.Mime, data.Filename)
	}
	if stored := readStored(t, data); !bytes.HasPrefix(stored, []byte{0xFF, 0xD8, 0xFF}) {
		t.Error("stored image is not JPEG")
	}
}

func TestUploadFilesExtensionComesFromContent(t *testing.T) {
	t.Setenv("LOCAL_STORAGE_PATH", t.TempDir())

	data, err := localUploadOf(t, "main.go", []byte("<!DOCTYPE html><html><script>x()</script></html>"))
	if err != nil {
		t.Fatal(err)
	}

	if !strings.HasSuffix(data.Filename, ".html") || !strings.HasPrefix(data.Mime, "text/html") {
		t.Errorf("got mime %q filename %q, want sniffed text/html with .html", data.Mime, data.Filename)
	}

	info, err := os.Stat(filepath.Join(os.Getenv("LOCAL_STORAGE_PATH"), data.Type, data.Path, data.Filename))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm()&0o027 != 0 {
		t.Errorf("file mode = %v, want no group write and no access for others", info.Mode().Perm())
	}
}

func TestDetectContentType(t *testing.T) {
	cases := []struct {
		name     string
		head     []byte
		wantMime string
		wantExt  string
	}{
		{"photo.jpg", []byte("\x89PNG\r\n\x1a\n0000"), "image/png", ".png"},
		{"doc.pdf", []byte("<html><body>hi</body></html>"), "text/html; charset=utf-8", ".html"},
		{"notes.exe", []byte("plain words"), "text/plain; charset=utf-8", ".txt"},
		{"song.MP3", []byte{0, 1, 2, 3, 4, 5}, "audio/mpeg", ".mp3"},           // no magic bytes, media extension trusted
		{"evil.exe", []byte{0, 1, 2, 3, 4, 5}, "application/octet-stream", ""}, // unknown and not media: no extension
		{`c:\x\clip.mp4`, []byte{0, 1, 2, 3, 4, 5}, "video/mp4", ".mp4"},
		{"a.mp3/../b", []byte{0, 1, 2, 3, 4, 5}, "application/octet-stream", ""},
	}

	for _, c := range cases {
		mime, ext := DetectContentType(c.head, c.name)
		if mime != c.wantMime || ext != c.wantExt {
			t.Errorf("DetectContentType(%q) = %q, %q; want %q, %q", c.name, mime, ext, c.wantMime, c.wantExt)
		}
	}
}

func TestRandomFilename(t *testing.T) {
	a, b := RandomFilename(".pdf"), RandomFilename(".pdf")
	if a == b || len(a) != 36 || !strings.HasSuffix(a, ".pdf") {
		t.Errorf("RandomFilename gave %q and %q", a, b)
	}
}
