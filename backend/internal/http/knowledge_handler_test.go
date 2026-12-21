package http

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"testing"
	"time"

	k "github.com/zenith-wang/it-wiki/backend/internal/knowledge"
)

func knowledgeRouter(t *testing.T, h *KnowledgeHandler) http.Handler {
	t.Helper()
	auth := newTestAuthHandler(t, &fakeAuthFlow{}, &fakeSessionStore{}, fakeUserResolver{})
	return NewCapabilityHubRouter(Handlers{Auth: auth, Knowledge: h})
}

type auditedSearchRepo struct {
	k.Repository
	requestID string
	status    string
	count     int
	ids       []string
}

func (*auditedSearchRepo) Authenticate(context.Context, []byte) (k.Principal, error) {
	return k.Principal{ApplicationID: "app", CredentialID: "credential"}, nil
}
func (*auditedSearchRepo) VersionImages(context.Context, k.Principal, []string) (map[string][]k.MatchImage, error) {
	return nil, nil
}
func (*auditedSearchRepo) Authorize(context.Context, k.Principal, []string) ([]k.KB, error) {
	return []k.KB{{HasActive: true, Model: "fixture", Dim: 2}}, nil
}
func (*auditedSearchRepo) Search(context.Context, []string, []float32, int, float32) ([]k.Match, error) {
	return []k.Match{{ChunkID: "c", DocumentID: "d", VersionID: "v"}}, nil
}
func (*auditedSearchRepo) LexicalSearch(context.Context, []string, []string, int) ([]k.Match, error) {
	return nil, nil
}
func (*auditedSearchRepo) Recheck(_ context.Context, _ k.Principal, _ []string, m []k.Match) ([]k.Match, error) {
	return m, nil
}
func (r *auditedSearchRepo) Audit(_ context.Context, _ k.Principal, ids []string, requestID string, status string, count int, _ time.Duration) error {
	r.ids, r.status, r.count, r.requestID = ids, status, count, requestID
	return nil
}

type fixtureEmbedder struct{}

func (fixtureEmbedder) Model() string { return "fixture" }
func (fixtureEmbedder) Dim() int      { return 2 }
func (fixtureEmbedder) Embed(_ context.Context, in []string) ([][]float32, error) {
	out := make([][]float32, len(in))
	for i := range out {
		out[i] = []float32{1, 0}
	}
	return out, nil
}

// The audit row must describe exactly the response: same outcome, same result
// count and the canonical, deduplicated knowledge base IDs.
func TestKnowledgeSearchAuditMatchesResponse(t *testing.T) {
	repo := &auditedSearchRepo{}
	router := knowledgeRouter(t, NewKnowledgeHandler(k.New(repo, nil, fixtureEmbedder{}, 0.5)))
	search := func(body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/knowledge/search", strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer kh_"+strings.Repeat("a", 43))
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}
	id := "0000000A-0000-0000-0000-000000000001"
	rec := search(`{"knowledge_base_ids":["` + id + `","` + strings.ToLower(id) + `"],"query":"q"}`)
	var body struct {
		RequestID string    `json:"request_id"`
		Matches   []k.Match `json:"matches"`
	}
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &body) != nil {
		t.Fatal(rec.Code, rec.Body.String())
	}
	if body.RequestID == "" || repo.requestID != body.RequestID || rec.Header().Get("X-Request-Id") != body.RequestID {
		t.Fatal("request ID differs between audit, response and header")
	}
	if repo.status != "ok" || repo.count != len(body.Matches) || len(body.Matches) != 1 || !reflect.DeepEqual(repo.ids, []string{strings.ToLower(id)}) {
		t.Fatal("audit disagrees with response", repo.status, repo.count, repo.ids, len(body.Matches))
	}
	if rec = search(`{"knowledge_base_ids":["` + id + `"],"query":"q","top_k":99}`); rec.Code != 400 || repo.status != "invalid_request" || repo.count != 0 || len(repo.ids) != 0 {
		t.Fatal("invalid search audit", rec.Code, repo.status, repo.ids)
	}
}

type imageReadRepo struct {
	auditedSearchRepo
	wantApp   string
	img       k.StoredImage
	checks    int
	secondErr error
}

func (r *imageReadRepo) AuthorizedImage(_ context.Context, p k.Principal, versionID, id string) (k.StoredImage, error) {
	r.checks++
	wantApp := r.wantApp
	if wantApp == "" {
		wantApp = "app"
	}
	if p.ApplicationID != wantApp || p.UserID != "" || versionID != "" {
		return k.StoredImage{}, k.ErrForbidden
	}
	if r.checks == 2 && r.secondErr != nil {
		return k.StoredImage{}, r.secondErr
	}
	return r.img, nil
}

func TestImageHTTPValidatesMetadataAndRechecksBeforeWriting(t *testing.T) {
	good := []byte("stored fixture")
	for _, tc := range []struct {
		name, mime string
		data       []byte
		secondErr  error
		status     int
		checks     int
	}{
		{"valid", "image/jpeg", good, nil, 200, 2},
		{"illegal MIME", "text/html", good, nil, 503, 1},
		{"changed digest", "image/jpeg", bytes.Repeat([]byte{'x'}, len(good)), nil, 503, 1},
		{"oversize object", "image/jpeg", make([]byte, (10<<20)+2), nil, 503, 1},
		{"revoked during storage read", "image/jpeg", good, k.ErrUnauthenticated, 401, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo := &imageReadRepo{img: k.StoredImage{MatchImage: k.MatchImage{MIMEType: tc.mime, Index: 7}, SizeBytes: int64(len(good)), ObjectKey: "key", SHA256: fmt.Sprintf("%x", sha256.Sum256(good))}, secondErr: tc.secondErr}
			s := k.New(repo, &registryMemoryStorage{objects: map[string][]byte{"key": tc.data}}, nil, 0)
			req := httptest.NewRequest("GET", "/api/v1/knowledge/images/test", nil)
			req.Header.Set("Authorization", "Bearer kh_"+strings.Repeat("a", 43))
			w := httptest.NewRecorder()
			knowledgeRouter(t, NewKnowledgeHandler(s)).ServeHTTP(w, req)
			if w.Code != tc.status || repo.checks != tc.checks {
				t.Fatal(w.Code, repo.checks)
			}
			if tc.status == 200 {
				if !bytes.Equal(w.Body.Bytes(), good) || w.Header().Get("Content-Type") != "image/jpeg" || w.Header().Get("X-Content-Type-Options") != "nosniff" || w.Header().Get("Cache-Control") != "private, no-store" || w.Header().Get("Content-Disposition") != `inline; filename="image-7.jpg"` {
					t.Fatal(w.Header())
				}
			} else if w.Header().Get("Content-Disposition") != "" || bytes.Contains(w.Body.Bytes(), good) {
				t.Fatal("image exposed on error")
			}
		})
	}
}

func TestMachineImageAcceptsSignedURLAndRejectsBadAuth(t *testing.T) {
	good := []byte("signed png bytes")
	appID := "11111111-1111-1111-1111-111111111111"
	credID := "22222222-2222-2222-2222-222222222222"
	imgID := "33333333-3333-3333-3333-333333333333"
	repo := &imageReadRepo{
		wantApp: appID,
		img: k.StoredImage{
			MatchImage: k.MatchImage{MIMEType: "image/png", Index: 2},
			SizeBytes:  int64(len(good)),
			ObjectKey:  "key",
			SHA256:     fmt.Sprintf("%x", sha256.Sum256(good)),
		},
	}
	s := k.New(repo, &registryMemoryStorage{objects: map[string][]byte{"key": good}}, nil, 0)
	s.PublicBaseURL = "https://hub.example.com"
	s.ImageSigningKey = k.DeriveImageSigningKey("secret")
	h := NewKnowledgeHandler(s)
	r := knowledgeRouter(t, h)

	signed := s.FormatImageURL(k.Principal{ApplicationID: appID, CredentialID: credID}, "v1", imgID)
	parsed, err := url.Parse(signed)
	if err != nil {
		t.Fatal(err)
	}

	// Valid signed URL works without an Authorization header for external chat preview.
	req := httptest.NewRequest(http.MethodGet, parsed.RequestURI(), nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != 200 || !bytes.Equal(w.Body.Bytes(), good) || w.Header().Get("Referrer-Policy") != "no-referrer" {
		t.Fatalf("signed fetch failed: code=%d header=%v", w.Code, w.Header())
	}

	// If Authorization header is present and invalid, never fall back to query signature.
	badHeader := httptest.NewRequest(http.MethodGet, parsed.RequestURI(), nil)
	badHeader.Header.Set("Authorization", "Bearer invalid")
	w2 := httptest.NewRecorder()
	r.ServeHTTP(w2, badHeader)
	if w2.Code != 401 {
		t.Fatalf("expected 401 on bad Authorization header, got %d", w2.Code)
	}

	// Tampered signature is rejected with 401.
	badSig := httptest.NewRequest(http.MethodGet, parsed.RequestURI()+"x", nil)
	w3 := httptest.NewRecorder()
	r.ServeHTTP(w3, badSig)
	if w3.Code != 401 {
		t.Fatalf("expected 401 on tampered sig, got %d", w3.Code)
	}
}
