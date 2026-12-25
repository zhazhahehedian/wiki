package registry

import "context"

// PublishedFiles deliberately uses the consumer projection even for owners;
// Read(publicOnly) already hides offline or invisible capabilities. A pinned
// version prevents importing a different release after navigation. The
// returned Detail lists only that version.
func (s *Service) PublishedFiles(ctx context.Context, user, slug, versionID string) (Detail, []File, error) {
	d, err := s.Published(ctx, user, slug)
	if err != nil {
		return Detail{}, nil, err
	}
	return s.publishedFiles(ctx, d, versionID)
}

func (s *Service) publishedFiles(ctx context.Context, d Detail, versionID string) (Detail, []File, error) {
	if d.Type != "skill" {
		return Detail{}, nil, ErrNotFound
	}
	if versionID != d.CurrentVersionID {
		return Detail{}, nil, ErrConflict
	}
	for _, v := range d.Versions {
		if v.ID == versionID && v.HasBundle {
			files, err := s.skillFiles(ctx, d.Slug, v, true)
			d.Versions = []Version{v}
			return d, files, err
		}
	}
	return Detail{}, nil, ErrNotFound
}

type SkillAttachment struct {
	Name     string `json:"name"`
	Size     int    `json:"size"`
	Readable bool   `json:"readable"`
}

type PublishedSkill struct {
	Slug        string            `json:"slug"`
	VersionID   string            `json:"version_id"`
	Version     string            `json:"version"`
	File        string            `json:"file"`
	Content     string            `json:"content"`
	Attachments []SkillAttachment `json:"attachments"`
}

// ReadPublishedSkill serves one text file as a download. Read the immutable
// consumer snapshot, then recheck visibility and version after object I/O.
func (s *Service) ReadPublishedSkill(ctx context.Context, user, slug, file string) (PublishedSkill, error) {
	if file == "" {
		file = "SKILL.md"
	}
	if !validBundlePath(file) {
		return PublishedSkill{}, ErrInvalid
	}
	d, err := s.Published(ctx, user, slug)
	if err != nil {
		return PublishedSkill{}, err
	}
	d, files, err := s.publishedFiles(ctx, d, d.CurrentVersionID)
	if err != nil {
		return PublishedSkill{}, err
	}
	result := PublishedSkill{
		Slug: d.Slug, VersionID: d.CurrentVersionID, Version: d.Versions[0].Version,
		Attachments: []SkillAttachment{},
	}
	for _, f := range files {
		readable := readableSkillText(f.Data)
		if f.Name != "SKILL.md" {
			result.Attachments = append(result.Attachments, SkillAttachment{Name: f.Name, Size: len(f.Data), Readable: readable})
		}
		if f.Name == file {
			if !readable {
				return PublishedSkill{}, ErrInvalid
			}
			result.File, result.Content = f.Name, string(f.Data)
		}
	}
	if result.File == "" {
		return PublishedSkill{}, ErrNotFound
	}
	current, err := s.Published(ctx, user, slug)
	if err != nil {
		return PublishedSkill{}, err
	}
	if current.ID != d.ID || current.CurrentVersionID != d.CurrentVersionID {
		return PublishedSkill{}, ErrConflict
	}
	if err := s.repo.RecordDownload(ctx, user, d.ID, d.CurrentVersionID); err != nil {
		return PublishedSkill{}, ErrAudit
	}
	return result, nil
}
