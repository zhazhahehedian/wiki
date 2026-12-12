package knowledge

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"io"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"golang.org/x/image/bmp"
	"golang.org/x/image/tiff"
)

func TestMatchImagesOrderAndBounds(t *testing.T) {
	var images []MatchImage
	for i := 1; i <= 9; i++ {
		heading := "FAQ A"
		if i == 2 || i == 9 {
			heading = "FAQ B"
		}
		images = append(images, MatchImage{ID: strconv.Itoa(i), Index: i, Paragraph: i, Heading: heading})
	}
	for _, tt := range []struct {
		name, content string
		loc           Locator
		want          []int
	}{
		{"direct before section", "[图片 9 · 视觉模型识别] [图片 4 · 替代文字] [图片 4]", Locator{Heading: "FAQ A"}, []int{9, 4, 1, 3, 5}},
		{"split image transcription", "续段", Locator{Heading: "FAQ A", ImageIndex: 7}, []int{7, 1, 3, 4, 5}},
		{"direct locator before section", "正文", Locator{Heading: "FAQ A", Paragraph: 8}, []int{8, 1, 3, 4, 5}},
		{"same FAQ only", "正文", Locator{Heading: "FAQ B", Paragraph: 4}, []int{2, 9}},
		{"unknown heading", "正文", Locator{Heading: "其他", Paragraph: 2}, nil},
		{"unheaded range", "正文", Locator{Paragraph: 3, ParagraphEnd: 4}, []int{3, 4, 5, 6}},
		{"single paragraph", "正文", Locator{Paragraph: 7}, []int{7, 8, 9}},
		{"no DOCX locator", "正文", Locator{Line: 2}, nil},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got := matchImages(Match{Content: tt.content, Locator: tt.loc}, images)
			var indexes []int
			for _, img := range got {
				indexes = append(indexes, img.Index)
			}
			if !slices.Equal(indexes, tt.want) {
				t.Fatalf("indexes %v, want %v", indexes, tt.want)
			}
		})
	}
}

func TestPreparedImageOccurrences(t *testing.T) {
	body := `<w:p><w:pPr><w:pStyle w:val="Heading1"/></w:pPr><w:r><w:t>仓储</w:t></w:r></w:p><w:p>` + drawing("shot", "原图") + `</w:p><w:p><w:r><w:t>【Q1.1】如何上架？</w:t></w:r></w:p><w:p>` + drawing("shot", "步骤") + drawing("icon", "标志") + `</w:p>`
	data := imageDOCX(t, body, map[string][]byte{"word/media/shot.png": pngFixture(t, 160, 90), "word/media/icon.png": pngFixture(t, 16, 16)}, map[string]string{"shot": "media/shot.png", "icon": "media/icon.png"})
	for _, tc := range []struct {
		name   string
		vision ImageDescriber
		count  int
	}{
		{"no model", nil, 2}, {"model failure", &fakeVision{err: ErrInvalid}, 2}, {"model decorative", &fakeVision{text: decorativeMarker}, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := Parse(context.Background(), "a.docx", data)
			if err := (&Service{Vision: tc.vision}).resolveImages(context.Background(), &p); err != nil {
				t.Fatal(err)
			}
			if len(p.images) != tc.count {
				t.Fatalf("retained %d, want %d", len(p.images), tc.count)
			}
			if tc.count == 0 {
				return
			}
			a, b := p.images[0], p.images[1]
			if a.heading != "仓储" || b.heading != "仓储 / 【Q1.1】如何上架？" || b.index != 2 || b.paragraph != 4 || b.alt != "步骤" || b.width != 160 || b.height != 90 || b.mime != "image/png" || !hasDiagnostic(p, "image_not_recognized") {
				t.Fatal("incorrect image metadata or warning")
			}
		})
	}
}

func TestSplitImageTranscriptPreservesOccurrence(t *testing.T) {
	document := imageDOCX(t, `<w:p>`+drawing("shot", strings.Repeat("操作说明", 480))+`</w:p>`, map[string][]byte{"word/media/shot": pngFixture(t, 160, 90)}, map[string]string{"shot": "media/shot"})
	p := Parse(context.Background(), "manual.docx", document)
	if err := (&Service{}).resolveImages(context.Background(), &p); err != nil {
		t.Fatal(err)
	}
	chunks, err := Split(p)
	if err != nil || len(chunks) < 2 {
		t.Fatal(len(chunks), err)
	}
	for _, chunk := range chunks {
		if chunk.Locator.ImageIndex != 1 {
			t.Fatal("lost source image after splitting")
		}
	}
}

func TestPrepareRasterDimensions(t *testing.T) {
	img := image.NewGray(image.Rect(0, 0, 160, 90))
	webp, err := base64.StdEncoding.DecodeString("UklGRiIAAABXRUJQVlA4TBUAAAAvn0AWAAcQEf0PA5AQ/v9XIvqfGgQA")
	if err != nil {
		t.Fatal(err)
	}
	files := map[string][]byte{"image/png": pngFixture(t, 160, 90), "image/webp": webp}
	var b bytes.Buffer
	if err := bmp.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	files["image/bmp"] = bytes.Clone(b.Bytes())
	b.Reset()
	if err := tiff.Encode(&b, img, nil); err != nil {
		t.Fatal(err)
	}
	files["image/tiff"] = bytes.Clone(b.Bytes())
	b.Reset()
	if err := jpeg.Encode(&b, img, nil); err != nil {
		t.Fatal(err)
	}
	files["image/jpeg"] = b.Bytes()
	for want, data := range files {
		mime, out, w, h, problem, decorative := prepareImage(data)
		if mime != want || w != 160 || h != 90 || problem != "" || decorative || !bytes.Equal(data, out) {
			t.Fatal(want, mime, w, h, problem)
		}
	}
}

func TestPrepareGIFAndRejectUnsupported(t *testing.T) {
	var buf bytes.Buffer
	g := image.NewPaletted(image.Rect(0, 0, 80, 40), color.Palette{color.White, color.Black})
	if err := gif.Encode(&buf, g, nil); err != nil {
		t.Fatal(err)
	}
	mime, out, w, h, problem, decorative := prepareImage(buf.Bytes())
	if mime != "image/png" || imageMIME(out) != mime || w != 80 || h != 40 || problem != "" || decorative {
		t.Fatal(mime, w, h, problem, decorative)
	}
	for _, bad := range [][]byte{[]byte("<svg/>"), []byte("RIFFxxxxWEBPinvalid"), []byte("II*\x00invalid")} {
		if _, out, _, _, problem, _ := prepareImage(bad); problem == "" || out != nil {
			t.Fatal("accepted malformed/unsupported image")
		}
	}
}

type imageProcessRepo struct {
	Repository
	version    Version
	publishErr error
	published  []StoredImage
}

func (r *imageProcessRepo) LoadVersion(context.Context, string) (Version, error) {
	return r.version, nil
}
func (*imageProcessRepo) RecordPreview(context.Context, string, Preview) error { return nil }
func (*imageProcessRepo) Fail(context.Context, string, string) error           { return nil }
func (r *imageProcessRepo) Publish(_ context.Context, _ Version, _ []Block, _ [][]float32, images []StoredImage) error {
	r.published = images
	return r.publishErr
}

type imageStore struct {
	objects  map[string][]byte
	afterPut func() error
}

func (s *imageStore) Put(ctx context.Context, key string, r io.Reader, _ int64, _ string) error {
	data, err := io.ReadAll(r)
	if err != nil {
		return err
	}
	s.objects[key] = data
	if s.afterPut != nil {
		return s.afterPut()
	}
	return nil
}
func (s *imageStore) Get(_ context.Context, key string) (io.ReadCloser, error) {
	return io.NopCloser(bytes.NewReader(s.objects[key])), nil
}
func (s *imageStore) Delete(ctx context.Context, key string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	delete(s.objects, key)
	return nil
}

func TestImagePublishAttemptCleanup(t *testing.T) {
	shot := pngFixture(t, 160, 90)
	data := imageDOCX(t, `<w:p><w:r><w:t>文字</w:t></w:r>`+drawing("shot", "")+drawing("shot", "")+`</w:p>`, map[string][]byte{"word/media/shot": shot}, map[string]string{"shot": "media/shot"})
	v := Version{ID: uuid.NewString(), KBID: uuid.NewString(), Title: "a.docx", Model: "test", Dim: 2, ObjectKey: "source", Checksum: fmt.Sprintf("%x", sha256.Sum256(data))}
	for _, tc := range []struct {
		name       string
		publishErr error
		keep       bool
		wantErr    error
	}{
		{"committed", nil, true, nil}, {"superseded", ErrConflict, false, nil}, {"publish failed", ErrUnavailable, false, ErrUnavailable},
		{"commit unknown", ErrPublishUncertain, true, ErrUnavailable}, {"failed put", nil, false, ErrUnavailable}, {"cancel after put", nil, false, ErrUnavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			repo := &imageProcessRepo{version: v, publishErr: tc.publishErr}
			store := &imageStore{objects: map[string][]byte{"source": data}}
			if tc.name == "failed put" {
				store.afterPut = func() error { return ErrUnavailable }
			}
			if tc.name == "cancel after put" {
				store.afterPut = func() error { cancel(); return nil }
			}
			err := New(repo, store, &testEmbed{}, 0).Process(ctx, v.ID)
			if !errors.Is(err, tc.wantErr) {
				t.Fatal(err)
			}
			if _, ok := store.objects["source"]; !ok {
				t.Fatal("source deleted")
			}
			if tc.keep {
				if len(store.objects) != 2 || len(repo.published) != 2 {
					t.Fatal("missing objects or occurrences")
				}
				a, b := repo.published[0], repo.published[1]
				if a.ID == b.ID || a.ObjectKey != b.ObjectKey || a.ObjectKey != "knowledge/"+v.KBID+"/"+v.ID+"/images/"+a.ID || !bytes.Equal(store.objects[a.ObjectKey], shot) {
					t.Fatal("invalid deduplication or key")
				}
			} else if len(store.objects) != 1 {
				t.Fatal("orphan image objects")
			}
		})
	}
}

func TestImageOccurrencesCappedWithoutModel(t *testing.T) {
	body := "<w:p><w:r><w:t>正文</w:t></w:r>" + strings.Repeat(drawing("shot", ""), maxRecognizedImages+1) + "</w:p>"
	doc := imageDOCX(t, body, map[string][]byte{"word/media/shot": pngFixture(t, 80, 40)}, map[string]string{"shot": "media/shot"})
	p := Parse(context.Background(), "a.docx", doc)
	if err := (&Service{}).resolveImages(context.Background(), &p); err != nil || len(p.images) != maxRecognizedImages || p.images[len(p.images)-1].index != maxRecognizedImages {
		t.Fatal(len(p.images), err)
	}
}

func TestFormatAndVerifySignedImageURL(t *testing.T) {
	now := time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC)
	s := New(nil, nil, nil, 0)
	s.PublicBaseURL = "https://hub.example.com/"
	s.ImageSigningKey = DeriveImageSigningKey("test-signing-secret")
	s.ImageURLTTL = 10 * time.Minute
	s.now = func() time.Time { return now }

	appID := "11111111-1111-1111-1111-111111111111"
	credID := "22222222-2222-2222-2222-222222222222"
	imgID := "33333333-3333-3333-3333-333333333333"
	verID := "44444444-4444-4444-4444-444444444444"

	userURL := s.FormatImageURL(Principal{UserID: "u1"}, verID, imgID)
	if userURL != "https://hub.example.com/api/v1/knowledge/versions/"+verID+"/images/"+imgID {
		t.Fatalf("unexpected user URL: %s", userURL)
	}

	raw := s.FormatImageURL(Principal{ApplicationID: appID, CredentialID: credID}, verID, imgID)
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Host != "hub.example.com" || u.Path != "/api/v1/knowledge/images/"+imgID {
		t.Fatalf("unexpected signed machine URL: %s (%v)", raw, err)
	}
	q := u.Query()
	got, err := s.VerifyImageSignature(imgID, q.Get("app"), q.Get("cred"), q.Get("exp"), q.Get("sig"))
	if err != nil || got.ApplicationID != appID || got.CredentialID != credID {
		t.Fatalf("valid signature rejected: %+v, %v", got, err)
	}

	if _, err := s.VerifyImageSignature("other-image", q.Get("app"), q.Get("cred"), q.Get("exp"), q.Get("sig")); !errors.Is(err, ErrUnauthenticated) {
		t.Fatalf("wrong image accepted: %v", err)
	}
	if _, err := s.VerifyImageSignature(imgID, q.Get("app"), q.Get("cred"), q.Get("exp"), q.Get("sig")+"x"); !errors.Is(err, ErrUnauthenticated) {
		t.Fatalf("tampered sig accepted: %v", err)
	}
	now = now.Add(11 * time.Minute)
	if _, err := s.VerifyImageSignature(imgID, q.Get("app"), q.Get("cred"), q.Get("exp"), q.Get("sig")); !errors.Is(err, ErrUnauthenticated) {
		t.Fatalf("expired sig accepted: %v", err)
	}
}
