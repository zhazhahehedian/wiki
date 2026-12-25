package knowledge

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"io"
	"log/slog"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
)

const (
	DefaultImageURLTTL = 15 * time.Minute
	MinImageURLTTL     = time.Minute
	MaxImageURLTTL     = 24 * time.Hour
)

// DeriveImageSigningKey creates a domain-separated HMAC-SHA256 key so image URL
// signatures never reuse raw platform encryption secrets directly.
func DeriveImageSigningKey(secret string) []byte {
	if secret == "" {
		return nil
	}
	sum := sha256.Sum256([]byte("capability-hub:knowledge-image-url:v1:" + secret))
	return sum[:]
}

func (s *Service) clock() time.Time {
	if s.now != nil {
		return s.now()
	}
	return time.Now()
}

func (s *Service) imageURLTTL() time.Duration {
	if s.ImageURLTTL >= MinImageURLTTL && s.ImageURLTTL <= MaxImageURLTTL {
		return s.ImageURLTTL
	}
	return DefaultImageURLTTL
}

func signImageAccess(key []byte, imageID, subject, credID string, exp int64) string {
	mac := hmac.New(sha256.New, key)
	_, _ = fmt.Fprintf(mac, "v1|%s|%s|%s|%d", imageID, subject, credID, exp)
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

// Preserve the original application signature format. A user signature
// cannot be replayed as an application even when the two UUIDs coincide.
func (p Principal) imageSubject() (param, id, subject string) {
	if p.ApplicationID != "" {
		return "app", p.ApplicationID, p.ApplicationID
	}
	return "user", p.UserID, "user:" + p.UserID
}

// FormatImageURL builds the external URL returned for one image. Machine search
// URLs include a short-lived HMAC signature when ImageSigningKey is configured,
// allowing external chat clients to preview images directly while still
// enforcing real-time credential, grant, deletion and active-version checks.
func (s *Service) FormatImageURL(p Principal, versionID, imageID string) string {
	var path string
	if p.ApplicationID != "" || p.CredentialID != "" {
		path = "/api/v1/knowledge/images/" + imageID
		if len(s.ImageSigningKey) > 0 && p.CredentialID != "" {
			exp := s.clock().Add(s.imageURLTTL()).Unix()
			param, id, subject := p.imageSubject()
			sig := signImageAccess(s.ImageSigningKey, imageID, subject, p.CredentialID, exp)
			path = fmt.Sprintf("%s?%s=%s&cred=%s&exp=%d&sig=%s",
				path, param, url.QueryEscape(id), url.QueryEscape(p.CredentialID), exp, sig)
		}
	} else {
		path = "/api/v1/knowledge/versions/" + versionID + "/images/" + imageID
	}
	if base := strings.TrimRight(s.PublicBaseURL, "/"); base != "" {
		return base + path
	}
	return path
}

func (s *Service) decorateImageURLs(p Principal, versionID string, images []MatchImage) {
	for i := range images {
		if images[i].ID == "" {
			continue
		}
		images[i].URL = s.FormatImageURL(p, versionID, images[i].ID)
	}
}

// VerifyImageSignature validates a signed machine image preview URL and returns
// the bound application/credential principal for real-time authorization checks.
func (s *Service) VerifyImageSignature(imageID, appID, credID, expRaw, sig string) (Principal, error) {
	return s.VerifyExternalImageSignature(imageID, appID, "", credID, expRaw, sig)
}

// VerifyExternalImageSignature authenticates the link only. ReadImage still
// checks the principal's live credential and current access before delivery.
func (s *Service) VerifyExternalImageSignature(imageID, appID, userID, credID, expRaw, sig string) (Principal, error) {
	if len(s.ImageSigningKey) == 0 || imageID == "" || (appID == "") == (userID == "") || credID == "" || expRaw == "" || sig == "" {
		return Principal{}, ErrUnauthenticated
	}
	p := Principal{ApplicationID: appID, UserID: userID, CredentialID: credID}
	_, id, subject := p.imageSubject()
	if _, err := uuid.Parse(id); err != nil {
		return Principal{}, ErrUnauthenticated
	}
	if _, err := uuid.Parse(credID); err != nil {
		return Principal{}, ErrUnauthenticated
	}
	exp, err := strconv.ParseInt(expRaw, 10, 64)
	if err != nil {
		return Principal{}, ErrUnauthenticated
	}
	now := s.clock().Unix()
	if exp < now || exp > now+int64((MaxImageURLTTL+time.Minute)/time.Second) {
		return Principal{}, ErrUnauthenticated
	}
	provided, err := base64.RawURLEncoding.DecodeString(sig)
	if err != nil {
		return Principal{}, ErrUnauthenticated
	}
	expected := signImageAccess(s.ImageSigningKey, imageID, subject, credID, exp)
	expectedBytes, err := base64.RawURLEncoding.DecodeString(expected)
	if err != nil || !hmac.Equal(provided, expectedBytes) {
		return Principal{}, ErrUnauthenticated
	}
	return p, nil
}

// Image objects are private to this publish attempt. Repeated references share
// the bytes but keep independent occurrence IDs, locators and alternative text.
func (s *Service) uploadImages(ctx context.Context, v Version, parsed []docImage) ([]StoredImage, []string, error) {
	var images []StoredImage
	var keys []string
	objects := map[string]string{}
	for _, item := range parsed {
		if err := ctx.Err(); err != nil {
			return nil, keys, err
		}
		id := uuid.NewString()
		sum := sha256.Sum256(item.data)
		digest := hex.EncodeToString(sum[:])
		key, ok := objects[digest]
		if !ok {
			key = "knowledge/" + v.KBID + "/" + v.ID + "/images/" + id
			keys = append(keys, key) // PUT may have succeeded even when its reply was lost.
			if err := s.storage.Put(ctx, key, bytes.NewReader(item.data), int64(len(item.data)), item.mime); err != nil {
				return nil, keys, err
			}
			objects[digest] = key
		}
		images = append(images, StoredImage{MatchImage: MatchImage{
			ID: id, Index: item.index, MIMEType: item.mime, Width: item.width, Height: item.height,
			Alt: item.alt, Heading: item.heading, Paragraph: item.paragraph,
		}, ObjectKey: key, SHA256: digest, SizeBytes: int64(len(item.data))})
	}
	return images, keys, nil
}

func (s *Service) discardImages(keys []string) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	failed := 0
	for _, key := range keys {
		if err := s.storage.Delete(ctx, key); err != nil {
			failed++
		}
	}
	if failed > 0 {
		slog.Warn("knowledge image cleanup failed", "object_count", failed)
	}
}

var imageReference = regexp.MustCompile(`\[图片 ([1-9][0-9]*)(?: · (?:视觉模型识别|替代文字))?\]`)

// candidates are ordered by source paragraph and occurrence index in SQL.
func matchImages(m Match, candidates []MatchImage) []MatchImage {
	if len(candidates) == 0 {
		return nil
	}
	var result []MatchImage
	seen := map[string]bool{}
	add := func(img MatchImage) {
		if !seen[img.ID] && len(result) < MaxMatchImages {
			seen[img.ID] = true
			result = append(result, img)
		}
	}
	addIndex := func(index int) {
		for _, img := range candidates {
			if img.Index == index {
				add(img)
				break
			}
		}
	}
	loc := m.Locator
	if loc.ImageIndex > 0 {
		addIndex(loc.ImageIndex)
	}
	for _, ref := range imageReference.FindAllStringSubmatch(m.Content, -1) {
		index, err := strconv.Atoi(ref[1])
		if err == nil {
			addIndex(index)
		}
	}
	end := max(loc.Paragraph, loc.ParagraphEnd)
	if loc.Paragraph > 0 {
		for _, img := range candidates {
			if img.Heading == loc.Heading && img.Paragraph >= loc.Paragraph && img.Paragraph <= end {
				add(img)
			}
		}
	}
	for _, img := range candidates {
		if len(result) == MaxMatchImages {
			break
		}
		if loc.Heading != "" {
			if img.Heading == loc.Heading {
				add(img)
			}
		} else if loc.Paragraph > 0 && img.Paragraph >= loc.Paragraph && img.Paragraph <= end+2 {
			add(img)
		}
	}
	return result
}

var imageExtensions = map[string]string{
	"image/png": "png", "image/jpeg": "jpg", "image/webp": "webp", "image/bmp": "bmp", "image/tiff": "tiff",
}

// ReadImage holds the principal's quota until the caller finishes writing.
// Recheck after object I/O so revocation or replacement during a slow GET wins.
func (s *Service) ReadImage(ctx context.Context, p Principal, versionID, id string, write func(mime, filename string, data []byte)) error {
	release, err := s.Limiter.Acquire(ctx, "image:"+principalKey(p), s.quotas(p).Image)
	if err != nil {
		return err
	}
	defer release()
	img, err := s.Repo.AuthorizedImage(ctx, p, versionID, id)
	if err != nil {
		return err
	}
	ext, ok := imageExtensions[img.MIMEType]
	if !ok || img.Index < 1 || img.SizeBytes < 1 || img.SizeBytes > maxImageBytes {
		return ErrUnavailable
	}
	r, err := s.storage.Get(ctx, img.ObjectKey)
	if err != nil {
		return ErrUnavailable
	}
	defer r.Close()
	data, err := io.ReadAll(io.LimitReader(r, maxImageBytes+1))
	if err != nil || int64(len(data)) != img.SizeBytes {
		return ErrUnavailable
	}
	sum := sha256.Sum256(data)
	if hex.EncodeToString(sum[:]) != img.SHA256 {
		return ErrUnavailable
	}
	if _, err = s.Repo.AuthorizedImage(ctx, p, versionID, id); err != nil {
		return err
	}
	write(img.MIMEType, fmt.Sprintf("image-%d.%s", img.Index, ext), data)
	return nil
}
