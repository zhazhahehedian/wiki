package repo

import (
	"context"

	"github.com/google/uuid"
	k "github.com/zenith-wang/it-wiki/backend/internal/knowledge"
	"github.com/zenith-wang/it-wiki/backend/internal/repo/generated"
)

// VersionImages enriches versions already authorized by Preview or Recheck.
func (r *KnowledgeRepository) VersionImages(ctx context.Context, p k.Principal, versions []string) (map[string][]k.MatchImage, error) {
	ids := make([]uuid.UUID, len(versions))
	for i, v := range versions {
		ids[i] = ku(v)
	}
	rows, err := generated.New(r.pool).KnowledgeVersionImages(ctx, ids)
	if err != nil {
		return nil, err
	}
	out := make(map[string][]k.MatchImage, len(ids))
	for _, row := range rows {
		version, id := row.VersionID.String(), row.ID.String()
		path := "/api/v1/knowledge/images/" + id
		if p.ApplicationID == "" {
			path = "/api/v1/knowledge/versions/" + version + "/images/" + id
		}
		out[version] = append(out[version], k.MatchImage{
			ID: id, Index: int(row.ImageIndex), MIMEType: row.MimeType, Width: int(row.Width), Height: int(row.Height),
			Alt: row.AltText, Heading: row.Heading, Paragraph: int(row.Paragraph), URL: path,
		})
	}
	return out, nil
}

func (r *KnowledgeRepository) AuthorizedImage(ctx context.Context, p k.Principal, versionID, id string) (k.StoredImage, error) {
	q := generated.New(r.pool)
	v, err := loadViewer(ctx, q, p)
	if err != nil {
		return k.StoredImage{}, err
	}
	row, err := q.KnowledgeImageAccess(ctx, ku(id))
	if err != nil {
		return k.StoredImage{}, ke(err)
	}
	active := row.VersionID.String() == ks(row.ActiveVersionID)
	// External image links, including personal MCP links, are active-only.
	if v.app || p.CredentialID != "" {
		if versionID != "" || !active {
			return k.StoredImage{}, k.ErrNotFound
		}
	} else if row.VersionID != ku(versionID) {
		return k.StoredImage{}, k.ErrNotFound
	}
	if !v.can(row.KnowledgeBase, !active) {
		return k.StoredImage{}, k.ErrForbidden
	}
	return k.StoredImage{MatchImage: k.MatchImage{Index: int(row.ImageIndex), MIMEType: row.MimeType},
		SHA256: row.Sha256, SizeBytes: row.SizeBytes, ObjectKey: row.ObjectKey}, nil
}
