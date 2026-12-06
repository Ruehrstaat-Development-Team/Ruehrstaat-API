package media

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"hash/crc32"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	"ruehrstaat-backend/db/entities"

	"github.com/google/uuid"
)

func setup(t *testing.T) {
	t.Helper()
	maxBytes = defaultMaxBytes
	if err := Init(t.TempDir(), "", "test-identity-secret-with-enough-length"); err != nil {
		t.Fatal(err)
	}
}

func encodePNG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for x := 0; x < w; x++ {
		img.Set(x, 0, color.NRGBA{R: 200, A: 255})
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// pngHeaderOnly is a PNG whose header claims the given size; DecodeConfig reads nothing else.
func pngHeaderOnly(w, h uint32) []byte {
	var ihdr [13]byte
	binary.BigEndian.PutUint32(ihdr[0:], w)
	binary.BigEndian.PutUint32(ihdr[4:], h)
	ihdr[8], ihdr[9] = 8, 6 // 8-bit RGBA
	chunk := append([]byte("IHDR"), ihdr[:]...)
	var out bytes.Buffer
	out.WriteString("\x89PNG\r\n\x1a\n")
	binary.Write(&out, binary.BigEndian, uint32(len(ihdr)))
	out.Write(chunk)
	binary.Write(&out, binary.BigEndian, crc32.ChecksumIEEE(chunk))
	return out.Bytes()
}

func TestSignedURLs(t *testing.T) {
	setup(t)
	id := uuid.New()
	now := time.Date(2026, 12, 6, 10, 20, 0, 0, time.UTC)
	exp, sig := Sign(id, now)

	if !Verify(id, exp, sig, now) {
		t.Fatal("a fresh signature should verify")
	}
	if !Verify(id, exp, sig, now.Add(90*time.Minute)) {
		t.Fatal("a signature should hold for at least an hour")
	}
	if Verify(id, exp, sig, now.Add(3*time.Hour)) {
		t.Fatal("an expired signature verified")
	}
	if Verify(uuid.New(), exp, sig, now) {
		t.Fatal("a signature verified for another image")
	}
	tampered := []byte(sig)
	tampered[0] ^= 1
	if Verify(id, exp, string(tampered), now) {
		t.Fatal("a tampered signature verified")
	}
	if Verify(id, exp+"0", sig, now) {
		t.Fatal("a signature verified with a changed expiry")
	}
	later, _ := Sign(id, now.Add(30*time.Minute))
	if later != exp {
		t.Fatal("signatures within the same hour should match, so browsers can cache the image")
	}
	if Verify(id, "", "", now) {
		t.Fatal("an empty signature verified")
	}
}

func TestURLsForPublicAndSigned(t *testing.T) {
	setup(t)
	id := uuid.New()
	public := URLsFor(id, true, time.Now())
	if public.Thumb != "media/"+id.String()+"/thumb" {
		t.Fatalf("unexpected public URL %q", public.Thumb)
	}
	signed := URLsFor(id, false, time.Now())
	if !bytes.Contains([]byte(signed.Display), []byte("?exp=")) || !bytes.Contains([]byte(signed.Display), []byte("&sig=")) {
		t.Fatalf("signed URL lacks its signature: %q", signed.Display)
	}
}

func TestIngestResizesLargeImages(t *testing.T) {
	setup(t)
	ing, err := Ingest(context.Background(), bytes.NewReader(encodePNG(t, 3000, 1000)))
	if err != nil {
		t.Fatal(err.Message())
	}
	if ing.ContentType != "image/png" || ing.Ext != "png" || ing.Width != 3000 || ing.Height != 1000 {
		t.Fatalf("unexpected metadata %+v", ing)
	}
	for name, data := range map[string][]byte{"display": ing.Display, "thumb": ing.Thumb} {
		cfg, err := jpeg.DecodeConfig(bytes.NewReader(data))
		if err != nil {
			t.Fatalf("%s is not a JPEG: %v", name, err)
		}
		want := map[string][2]int{"display": {DisplayEdge, 853}, "thumb": {ThumbEdge, 213}}[name]
		if cfg.Width != want[0] || cfg.Height != want[1] {
			t.Fatalf("%s is %dx%d, want %dx%d", name, cfg.Width, cfg.Height, want[0], want[1])
		}
	}
}

func TestIngestKeepsSmallImageSize(t *testing.T) {
	setup(t)
	ing, err := Ingest(context.Background(), bytes.NewReader(encodePNG(t, 300, 200)))
	if err != nil {
		t.Fatal(err.Message())
	}
	cfg, _ := jpeg.DecodeConfig(bytes.NewReader(ing.Thumb))
	if cfg.Width != 300 || cfg.Height != 200 {
		t.Fatalf("small image was resized to %dx%d", cfg.Width, cfg.Height)
	}
}

func TestIngestAcceptsWebP(t *testing.T) {
	setup(t)
	// 1x1 lossy WebP
	webp, _ := base64.StdEncoding.DecodeString("UklGRiQAAABXRUJQVlA4IBgAAAAwAQCdASoBAAEAAwA0JaQAA3AA/vuUAAA=")
	ing, err := Ingest(context.Background(), bytes.NewReader(webp))
	if err != nil {
		t.Fatal(err.Message())
	}
	if ing.ContentType != "image/webp" || ing.Width != 1 {
		t.Fatalf("unexpected metadata %+v", ing)
	}
}

func TestIngestRejects(t *testing.T) {
	setup(t)
	gif, _ := base64.StdEncoding.DecodeString("R0lGODlhAQABAIAAAAAAAP///ywAAAAAAQABAAACAUwAOw==")
	cases := map[string]struct {
		data []byte
		want string
	}{
		"text":            {[]byte("<svg xmlns='http://www.w3.org/2000/svg'></svg>"), ErrInvalidImage.Code()},
		"gif":             {gif, ErrInvalidImage.Code()},
		"empty":           {nil, ErrMissingFile.Code()},
		"truncated png":   {encodePNG(t, 10, 10)[:40], ErrInvalidImage.Code()},
		"too many pixels": {pngHeaderOnly(10000, 10000), ErrImageTooManyPixels.Code()},
	}
	for name, c := range cases {
		_, err := Ingest(context.Background(), bytes.NewReader(c.data))
		if err == nil || err.Code() != c.want {
			got := "nil"
			if err != nil {
				got = err.Code()
			}
			t.Errorf("%s: got %s, want %s", name, got, c.want)
		}
	}

	maxBytes = 100
	defer func() { maxBytes = defaultMaxBytes }()
	if _, err := Ingest(context.Background(), bytes.NewReader(encodePNG(t, 50, 50))); err == nil || err.Code() != ErrImageTooLarge.Code() {
		t.Fatal("an oversized file was accepted")
	}
}

func TestSaveAndRemove(t *testing.T) {
	setup(t)
	ing, err := Ingest(context.Background(), bytes.NewReader(encodePNG(t, 40, 30)))
	if err != nil {
		t.Fatal(err.Message())
	}
	asset := &entities.MediaAsset{ID: uuid.New(), ContentType: ing.ContentType}
	if err := Save(asset.ID, ing); err != nil {
		t.Fatal(err)
	}
	for _, v := range []Variant{VariantThumb, VariantDisplay, VariantOriginal} {
		path, _ := FilePath(asset, v)
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("%s missing: %v", v, err)
		}
	}
	original, contentType := FilePath(asset, VariantOriginal)
	if filepath.Base(original) != "original.png" || contentType != "image/png" {
		t.Fatalf("unexpected original %s (%s)", original, contentType)
	}
	Remove(asset.ID)
	if _, err := os.Stat(filepath.Dir(original)); !os.IsNotExist(err) {
		t.Fatal("files were not removed")
	}
}

func TestInitWithoutDirectoryDisablesUploads(t *testing.T) {
	if err := Init("", "", "secret"); err != nil {
		t.Fatal(err)
	}
	if Enabled() {
		t.Fatal("uploads should be disabled without UPLOAD_DIR")
	}
	if err := Save(uuid.New(), &Ingested{}); err == nil {
		t.Fatal("saving should fail while uploads are disabled")
	}
	if err := Init(t.TempDir(), "abc", "secret"); err == nil {
		t.Fatal("an invalid UPLOAD_MAX_BYTES was accepted")
	}
	if err := Init(t.TempDir(), "", ""); err == nil {
		t.Fatal("a missing signing secret was accepted")
	}
}
