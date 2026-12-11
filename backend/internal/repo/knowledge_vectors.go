package repo

// pgvector operations use pgx directly because
// sqlc does not model runtime embedding dimensions. Business SQL stays in queries.
import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/pgvector/pgvector-go"
	k "github.com/zenith-wang/it-wiki/backend/internal/knowledge"
	"github.com/zenith-wang/it-wiki/backend/internal/repo/generated"
)

// storedLocator keeps the occurrence index in PostgreSQL even if splitting a long
// transcription removes the visible image marker from a continuation chunk.
type storedLocator struct {
	k.Locator
	ImageIndex int `json:"image_index,omitempty"`
}

func decodeLocator(raw []byte, loc *k.Locator) error {
	var stored storedLocator
	if err := json.Unmarshal(raw, &stored); err != nil {
		return err
	}
	*loc = stored.Locator
	loc.ImageIndex = stored.ImageIndex
	return nil
}

// Publish atomically stores all chunks and images of a version and switches the active
// pointer. Process has already validated block/vector pairing and vectors, and
// Stage guaranteed the version matches the base embedding model/dimension.
func (r *KnowledgeRepository) Publish(ctx context.Context, v k.Version, blocks []k.Block, vectors [][]float32, images []k.StoredImage) error {
	contents := make([]string, len(blocks))
	locators := make([]string, len(blocks))
	embeddings := make([]string, len(blocks))
	for i, b := range blocks {
		loc, e := json.Marshal(storedLocator{Locator: b.Locator, ImageIndex: b.Locator.ImageIndex})
		if e != nil {
			return e
		}
		contents[i], locators[i], embeddings[i] = b.Content, string(loc), pgvector.NewVector(vectors[i]).String()
	}
	err := r.mutate(ctx, func(q *generated.Queries, tx pgx.Tx) error {
		d, e := q.KnowledgeLockDocument(ctx, ku(v.DocumentID))
		if e != nil {
			return ke(e)
		}
		if ks(d.PendingVersionID) != v.ID {
			return k.ErrConflict
		}
		if _, e = tx.Exec(ctx, "DELETE FROM knowledge_chunks WHERE version_id=$1", ku(v.ID)); e != nil {
			return e
		}
		if _, e = tx.Exec(ctx, `INSERT INTO knowledge_chunks(version_id,seq,content,locator,embedding)
 SELECT $1::uuid,(t.n-1)::int,t.content,t.locator::jsonb,t.embedding::vector
 FROM unnest($2::text[],$3::text[],$4::text[]) WITH ORDINALITY AS t(content,locator,embedding,n)`, ku(v.ID), contents, locators, embeddings); e != nil {
			return e
		}
		for _, img := range images {
			if e = q.KnowledgeInsertImage(ctx, generated.KnowledgeInsertImageParams{
				ID: ku(img.ID), VersionID: ku(v.ID), ImageIndex: int32(img.Index),
				ObjectKey: img.ObjectKey, MimeType: img.MIMEType, SizeBytes: img.SizeBytes,
				Width: int32(img.Width), Height: int32(img.Height), Sha256: img.SHA256,
				AltText: img.Alt, Heading: img.Heading, Paragraph: int32(img.Paragraph),
			}); e != nil {
				return e
			}
		}
		if e = q.KnowledgeVersionReady(ctx, ku(v.ID)); e != nil {
			return e
		}
		n, e := q.KnowledgeActivate(ctx, generated.KnowledgeActivateParams{ID: d.ID, ActiveVersionID: kn(v.ID), Title: v.Title, Checksum: v.Checksum})
		if e != nil {
			return e
		}
		if n != 1 {
			return k.ErrConflict
		}
		return nil
	})
	var commit *commitError
	if len(images) == 0 || !errors.As(err, &commit) {
		return err
	}
	// Wait out the original transaction before deciding whether object cleanup is safe.
	check, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	published := false
	verify := r.mutate(check, func(q *generated.Queries, tx pgx.Tx) error {
		if _, e := q.KnowledgeLockDocument(check, ku(v.DocumentID)); e != nil {
			return e
		}
		rows, e := q.KnowledgeVersionImages(check, []uuid.UUID{ku(v.ID)})
		for _, row := range rows {
			if row.ID == ku(images[0].ID) {
				published = true
				break
			}
		}
		return e
	})
	if verify != nil {
		return errors.Join(k.ErrPublishUncertain, err)
	}
	if published {
		return nil
	}
	return err
}
func (r *KnowledgeRepository) Search(ctx context.Context, ids []string, vec []float32, top int, min float32) ([]k.Match, error) {
	kbIDs := make([]uuid.UUID, len(ids))
	for i, id := range ids {
		kbIDs[i] = ku(id)
	}
	rows, e := r.pool.Query(ctx, `WITH candidates AS MATERIALIZED (
 SELECT c.id,c.version_id,c.content,c.locator,c.embedding,d.id AS document_id,d.kb_id,v.title
 FROM knowledge_chunks c JOIN knowledge_versions v ON v.id=c.version_id
 JOIN documents d ON d.id=v.document_id AND d.active_version_id=v.id
 JOIN knowledge_bases b ON b.id=d.kb_id
 WHERE d.kb_id=ANY($1::uuid[]) AND d.deleted_at IS NULL AND b.deleted_at IS NULL AND v.status='ready'
 ) SELECT kb_id,document_id,version_id,id,title,content,locator,(1-(embedding <=> $2::vector))::real AS score
 FROM candidates WHERE 1-(embedding <=> $2::vector)>=$3 ORDER BY embedding <=> $2::vector,id LIMIT $4`, kbIDs, pgvector.NewVector(vec).String(), min, top)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	out := []k.Match{}
	for rows.Next() {
		var m k.Match
		var loc []byte
		if e = rows.Scan(&m.KBID, &m.DocumentID, &m.VersionID, &m.ChunkID, &m.Title, &m.Content, &loc, &m.Score); e != nil {
			return nil, e
		}
		if e = decodeLocator(loc, &m.Locator); e != nil {
			return nil, e
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// LexicalSearch shares the vector retrieval boundary: only live active versions
// in explicitly authorized KBs are scored. No cross-library corpus statistics.
// Substring bigrams support Chinese without requiring a PostgreSQL extension.
func (r *KnowledgeRepository) LexicalSearch(ctx context.Context, ids []string, terms []string, top int) ([]k.Match, error) {
	if len(terms) == 0 {
		return []k.Match{}, nil
	}
	kbIDs := make([]uuid.UUID, len(ids))
	for i, id := range ids {
		kbIDs[i] = ku(id)
	}
	rows, e := r.pool.Query(ctx, `WITH candidates AS MATERIALIZED (
 SELECT c.id,c.version_id,c.content,c.locator,d.id AS document_id,d.kb_id,v.title,
 lower(v.title || ' ' || COALESCE(c.locator->>'heading','') || ' ' || c.content) AS text
 FROM knowledge_chunks c JOIN knowledge_versions v ON v.id=c.version_id
 JOIN documents d ON d.id=v.document_id AND d.active_version_id=v.id
 JOIN knowledge_bases b ON b.id=d.kb_id
 WHERE d.kb_id=ANY($1::uuid[]) AND d.deleted_at IS NULL AND b.deleted_at IS NULL AND v.status='ready'
 ), scored AS (
 SELECT *, (SELECT count(*)::real / cardinality($2::text[]) FROM unnest($2::text[]) term WHERE strpos(text,term)>0) AS score
 FROM candidates
 ) SELECT kb_id,document_id,version_id,id,title,content,locator,score
 FROM scored WHERE score>=0.5 ORDER BY score DESC,id LIMIT $3`, kbIDs, terms, top)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	out := []k.Match{}
	for rows.Next() {
		var m k.Match
		var loc []byte
		if e = rows.Scan(&m.KBID, &m.DocumentID, &m.VersionID, &m.ChunkID, &m.Title, &m.Content, &loc, &m.Score); e != nil {
			return nil, e
		}
		if e = decodeLocator(loc, &m.Locator); e != nil {
			return nil, e
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// ProbeTarget searches only active versions in the requested base. Compute the
// two exact distances on the selected evidence chunk, independent of ANN limits.
func (r *KnowledgeRepository) ProbeTarget(ctx context.Context, kb string, c k.EvalCase, terms []string, original, rewritten []float32, preferred string) (*k.EvalTargetProbe, error) {
	vector := func(v []float32) any {
		if len(v) == 0 {
			return nil
		}
		return pgvector.NewVector(v).String()
	}
	var p k.EvalTargetProbe
	var loc []byte
	var content string
	err := r.pool.QueryRow(ctx, `WITH docs AS MATERIALIZED (
 SELECT d.id AS document_id,v.id,v.title FROM documents d
 JOIN knowledge_bases b ON b.id=d.kb_id AND b.deleted_at IS NULL
 JOIN knowledge_versions v ON v.id=d.active_version_id AND v.document_id=d.id AND v.status='ready'
 WHERE d.kb_id=$1 AND d.deleted_at IS NULL AND ($2='' OR v.title=$2)
 ), target AS MATERIALIZED (
 SELECT d.document_id,d.id AS version_id,d.title,c.id,c.content,c.locator,c.embedding
 FROM docs d JOIN knowledge_chunks c ON c.version_id=d.id
 WHERE NOT EXISTS(SELECT 1 FROM unnest($3::text[]) term WHERE strpos(c.content,term)=0)
 ORDER BY (c.id=$4::uuid) DESC,c.id LIMIT 1
 )
 SELECT EXISTS(SELECT 1 FROM docs),t.id IS NOT NULL,coalesce(t.id::text,''),coalesce(t.version_id::text,''),
 coalesce(t.document_id::text,''),coalesce(t.title,''),coalesce(t.content,''),t.locator,
 (1-(t.embedding <=> $5::vector))::real,(1-(t.embedding <=> $6::vector))::real
 FROM (SELECT 1) seed LEFT JOIN target t ON true`, ku(kb), c.ExpectedTitle, c.ExpectedEvidence, kn(preferred), vector(original), vector(rewritten)).
		Scan(&p.DocumentFound, &p.ChunkFound, &p.ChunkID, &p.VersionID, &p.DocumentID, &p.Title, &content, &loc, &p.OriginalVectorScore, &p.RewrittenVectorScore)
	if err != nil {
		return nil, err
	}
	if p.ChunkFound {
		var l k.Locator
		if err = decodeLocator(loc, &l); err != nil {
			return nil, err
		}
		p.Locator = &l
		p.MatchedTerms, p.MissingTerms = k.MatchTerms(terms, p.Title+" "+l.Heading+" "+content)
		var coverage float32
		if len(terms) > 0 {
			coverage = float32(len(p.MatchedTerms)) / float32(len(terms))
		}
		p.LexicalCoverage = &coverage
		excerpt := []rune(content)
		p.ContentExcerpt = string(excerpt[:min(300, len(excerpt))])
	}
	return &p, nil
}
