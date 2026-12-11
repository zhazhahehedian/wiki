-- +goose Up
CREATE TABLE knowledge_version_images (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    version_id UUID NOT NULL REFERENCES knowledge_versions(id) ON DELETE CASCADE,
    image_index INT NOT NULL CHECK (image_index > 0),
    object_key TEXT NOT NULL,
    mime_type TEXT NOT NULL CHECK (mime_type IN ('image/png','image/jpeg','image/webp','image/bmp','image/tiff')),
    size_bytes BIGINT NOT NULL CHECK (size_bytes > 0),
    width INT NOT NULL DEFAULT 0 CHECK (width >= 0),
    height INT NOT NULL DEFAULT 0 CHECK (height >= 0),
    sha256 TEXT NOT NULL,
    alt_text TEXT NOT NULL DEFAULT '',
    heading TEXT NOT NULL DEFAULT '',
    paragraph INT NOT NULL DEFAULT 0 CHECK (paragraph >= 0),
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (version_id, image_index)
);
CREATE INDEX knowledge_version_images_lookup_idx
    ON knowledge_version_images (version_id, heading, paragraph, image_index);

-- +goose Down
DROP TABLE knowledge_version_images;
