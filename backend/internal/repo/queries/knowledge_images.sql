-- name: KnowledgeInsertImage :exec
INSERT INTO knowledge_version_images
    (id, version_id, image_index, object_key, mime_type, size_bytes, width, height, sha256, alt_text, heading, paragraph)
VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12);

-- name: KnowledgeVersionImages :many
SELECT id, version_id, image_index, mime_type, width, height, alt_text, heading, paragraph
FROM knowledge_version_images
WHERE version_id = ANY(sqlc.arg(version_ids)::uuid[])
ORDER BY version_id, paragraph, image_index;

-- name: KnowledgeImageAccess :one
SELECT i.object_key, i.mime_type, i.image_index, i.sha256, i.size_bytes,
       i.version_id, d.active_version_id, sqlc.embed(b)
FROM knowledge_version_images i
JOIN knowledge_versions v ON v.id = i.version_id
JOIN documents d ON d.id = v.document_id AND d.deleted_at IS NULL
JOIN knowledge_bases b ON b.id = d.kb_id AND b.deleted_at IS NULL
WHERE i.id = $1;
