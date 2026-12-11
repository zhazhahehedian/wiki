package http

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/zenith-wang/it-wiki/backend/internal/domain"
	k "github.com/zenith-wang/it-wiki/backend/internal/knowledge"
)

func screenshotDOCX(t *testing.T) ([]byte, []byte) {
	t.Helper()
	var shot, doc bytes.Buffer
	if err := png.Encode(&shot, image.NewGray(image.Rect(0, 0, 160, 90))); err != nil {
		t.Fatal(err)
	}
	z := zip.NewWriter(&doc)
	for path, data := range map[string][]byte{
		"[Content_Types].xml":          []byte(`<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Override PartName="/word/document.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.document.main+xml"/></Types>`),
		"word/document.xml":            []byte(`<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships" xmlns:a="http://schemas.openxmlformats.org/drawingml/2006/main"><w:body><w:p><w:r><w:t>【Q1.1】报销材料有哪些？</w:t></w:r></w:p><w:p><w:r><w:t>报销需要发票。</w:t></w:r></w:p><w:p><w:r><w:drawing><a:blip r:embed="shot"/></w:drawing></w:r></w:p></w:body></w:document>`),
		"word/_rels/document.xml.rels": []byte(`<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="shot" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/image" Target="media/screenshot.png"/></Relationships>`),
		"word/media/screenshot.png":    shot.Bytes(),
	} {
		w, err := z.Create(path)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = w.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	return doc.Bytes(), shot.Bytes()
}

func testVersionImageLifecycle(t *testing.T, ctx context.Context, s *k.Service, owner k.Principal, reader, admin string) {
	kb, err := s.SaveKB(ctx, owner, "", k.KB{Name: "图文报销", Visibility: "company"})
	if err != nil {
		t.Fatal(err)
	}
	doc, shot := screenshotDOCX(t)
	publish := func(docID string) k.Document {
		t.Helper()
		d, err := s.Upload(ctx, owner, kb.ID, docID, "图文报销.docx", doc)
		if err != nil {
			t.Fatal(err)
		}
		for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); {
			docs, err := s.Repo.Documents(ctx, owner, kb.ID)
			if err != nil {
				t.Fatal(err)
			}
			for _, v := range docs {
				if v.ID == d.ID && v.ActiveVersion == d.PendingVersion {
					return v
				}
				if v.ID == d.ID && v.Status == "failed" {
					t.Fatal(v.Error)
				}
			}
			time.Sleep(50 * time.Millisecond)
		}
		t.Fatal("worker did not publish image version")
		return k.Document{}
	}
	d := publish("")
	app, err := s.SaveApplication(ctx, owner, "", k.ApplicationInput{Name: "图文客户端", Enabled: true, KBIDs: []string{kb.ID}})
	if err != nil {
		t.Fatal(err)
	}
	cred, err := s.Rotate(ctx, owner, app.ID)
	if err != nil {
		t.Fatal(err)
	}
	router := func(user string) http.Handler {
		sum := sha256.Sum256([]byte("csrf"))
		auth := newTestAuthHandler(t, &fakeAuthFlow{}, &fakeSessionStore{session: domain.Session{UserID: user, CSRFTokenHash: sum[:]}}, fakeUserResolver{user: domain.User{ID: user}})
		return NewCapabilityHubRouter(Handlers{Auth: auth, Knowledge: NewKnowledgeHandler(s)})
	}
	ownerRoute, readerRoute, adminRoute := router(owner.UserID), router(reader), router(admin)
	call := func(route http.Handler, method, path, body, token string, cookie bool, want int) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body)).WithContext(ctx)
		if cookie {
			req.AddCookie(&http.Cookie{Name: SessionCookieName, Value: "fixture"})
			req.Header.Set("Origin", "https://app.example.test")
			req.Header.Set(CSRFHeaderName, "csrf")
		}
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		w := httptest.NewRecorder()
		route.ServeHTTP(w, req)
		if w.Code != want {
			t.Fatalf("%s %s: got %d want %d", method, path, w.Code, want)
		}
		return w
	}
	const root = "/api/v1/knowledge"
	input, _ := json.Marshal(k.SearchRequest{KBIDs: []string{kb.ID}, Query: "报销材料"})
	find := func(machine bool) k.MatchImage {
		t.Helper()
		path, token := root+"/test-search", ""
		if machine {
			path, token = root+"/search", cred.Token
		}
		raw := call(readerRoute, "POST", path, string(input), token, !machine, 200).Body.Bytes()
		var result struct {
			Matches []k.Match `json:"matches"`
		}
		if err := json.Unmarshal(raw, &result); err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(raw, []byte("object_key")) {
			t.Fatal("private metadata in response")
		}
		for _, m := range result.Matches {
			if strings.Contains(m.Content, "报销") && len(m.Images) == 1 && m.Images[0].Width == 160 && m.Images[0].Height == 90 && m.Images[0].Paragraph == 3 {
				return m.Images[0]
			}
		}
		t.Fatal("FAQ text did not return screenshot", result)
		return k.MatchImage{}
	}
	machine, person := find(true), find(false)
	previewPath := root + "/versions/" + d.ActiveVersion
	if machine.URL != root+"/images/"+machine.ID || person.ID != machine.ID || person.URL != previewPath+"/images/"+machine.ID {
		t.Fatal(machine, person)
	}
	var v k.Version
	if err := json.Unmarshal(call(readerRoute, "GET", previewPath, "", "", true, 200).Body.Bytes(), &v); err != nil || len(v.Images) != 1 || v.Images[0] != person {
		t.Fatal("top-level preview images", v.Images, err)
	}
	verify := func(w *httptest.ResponseRecorder) {
		t.Helper()
		if !bytes.Equal(w.Body.Bytes(), shot) || w.Header().Get("Content-Type") != "image/png" || w.Header().Get("Content-Disposition") != `inline; filename="image-1.png"` || w.Header().Get("X-Content-Type-Options") != "nosniff" || w.Header().Get("Cache-Control") != "private, no-store" {
			t.Fatal("image response bytes/headers", w.Header())
		}
	}
	verify(call(readerRoute, "GET", machine.URL, "", cred.Token, false, 200))
	verify(call(readerRoute, "GET", person.URL, "", "", true, 200))
	call(readerRoute, "GET", machine.URL, "", "", true, 401)
	call(readerRoute, "GET", person.URL, "", cred.Token, false, 401)
	call(ownerRoute, "GET", root+"/versions/"+uuid.NewString()+"/images/"+person.ID, "", "", true, 404)
	other, err := s.SaveKB(ctx, owner, "", k.KB{Name: "其他库", Visibility: "private"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.SaveApplication(ctx, owner, app.ID, k.ApplicationInput{Name: app.Name, Enabled: true, KBIDs: []string{other.ID}}); err != nil {
		t.Fatal(err)
	}
	call(readerRoute, "GET", machine.URL, "", cred.Token, false, 403)
	if _, err = s.SaveApplication(ctx, owner, app.ID, k.ApplicationInput{Name: app.Name, Enabled: true, KBIDs: []string{kb.ID}}); err != nil {
		t.Fatal(err)
	}
	if err = s.Repo.Revoke(ctx, owner, app.ID); err != nil {
		t.Fatal(err)
	}
	call(readerRoute, "GET", machine.URL, "", cred.Token, false, 401)
	cred, err = s.Rotate(ctx, owner, app.ID)
	if err != nil {
		t.Fatal(err)
	}
	publish(d.ID)
	current := find(true)
	if current.ID == machine.ID {
		t.Fatal("new version reused image ID")
	}
	call(readerRoute, "GET", machine.URL, "", cred.Token, false, 404)
	call(readerRoute, "GET", person.URL, "", "", true, 403)
	verify(call(ownerRoute, "GET", person.URL, "", "", true, 200))
	verify(call(adminRoute, "GET", person.URL, "", "", true, 200))
	if err = s.Repo.DeleteDocument(ctx, owner, d.ID); err != nil {
		t.Fatal(err)
	}
	call(readerRoute, "GET", current.URL, "", cred.Token, false, 404)
	call(ownerRoute, "GET", person.URL, "", "", true, 404)
	publish("")
	latest := find(true)
	latestPerson := find(false)
	if err = s.Repo.DeleteKB(ctx, owner, kb.ID); err != nil {
		t.Fatal(err)
	}
	call(readerRoute, "GET", latest.URL, "", cred.Token, false, 404)
	call(ownerRoute, "GET", latestPerson.URL, "", "", true, 404)
}

func testImagePublishRollback(t *testing.T, ctx context.Context, s *k.Service, pool *pgxpool.Pool, owner k.Principal) {
	kb, err := s.SaveKB(ctx, owner, "", k.KB{Name: "原子发布", Visibility: "private"})
	if err != nil {
		t.Fatal(err)
	}
	d, err := s.Upload(ctx, owner, kb.ID, "", "old.txt", []byte("已发布正文"))
	if err != nil {
		t.Fatal(err)
	}
	if err = s.Process(ctx, d.PendingVersion); err != nil {
		t.Fatal(err)
	}
	pending, err := s.Upload(ctx, owner, kb.ID, d.ID, "new.txt", []byte("新正文"))
	if err != nil {
		t.Fatal(err)
	}
	v, err := s.Repo.LoadVersion(ctx, pending.PendingVersion)
	if err != nil {
		t.Fatal(err)
	}
	one := k.StoredImage{MatchImage: k.MatchImage{ID: uuid.NewString(), Index: 1, MIMEType: "image/png"}, SHA256: "fixture", ObjectKey: "fixture", SizeBytes: 20}
	two := one
	two.ID = uuid.NewString() // same occurrence index violates the version uniqueness constraint
	err = s.Repo.Publish(ctx, v, []k.Block{{Content: "新正文"}}, [][]float32{{1, 0, 0, 0}}, []k.StoredImage{one, two})
	if err == nil {
		t.Fatal("expected duplicate image to reject publication")
	}
	var active string
	var chunks, images int
	err = pool.QueryRow(ctx, `SELECT active_version_id,
      (SELECT count(*) FROM knowledge_chunks WHERE version_id=$2),
      (SELECT count(*) FROM knowledge_version_images WHERE version_id=$2)
      FROM documents WHERE id=$1`, d.ID, v.ID).Scan(&active, &chunks, &images)
	if err != nil || active != d.PendingVersion || chunks != 0 || images != 0 {
		t.Fatal("partial publication", active, chunks, images, err)
	}
}
