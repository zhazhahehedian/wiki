package registry

import (
	"context"
	"errors"
	"testing"
)

type skillReadRepo struct {
	Repository
	reads, downloads int
	change           string
}

func (r *skillReadRepo) Read(_ context.Context, _, slug string, publicOnly bool) (Detail, error) {
	if !publicOnly {
		panic("must use consumer projection")
	}
	r.reads++
	d := Detail{Capability: Capability{ID: "source", Type: "skill", Slug: slug, CurrentVersionID: "live"}, Versions: []Version{{ID: "live", HasBundle: true, BundleKey: "live.zip"}}}
	if r.reads > 1 {
		switch r.change {
		case "offline":
			return Detail{}, ErrNotFound
		case "replaced":
			d.CurrentVersionID = "next"
		}
	}
	return d, nil
}

func (r *skillReadRepo) RecordDownload(_ context.Context, user, id, version string) error {
	if user != "reader" || id != "source" || version != "live" {
		panic("incorrect download identity")
	}
	r.downloads++
	if r.change == "no-audit" {
		return errors.New("unavailable")
	}
	return nil
}

func TestPublishedSkillReadChecksSnapshotAndDownloadAudit(t *testing.T) {
	packed, err := PackSkill("guide", []File{{Name: "SKILL.md", Data: []byte("---\nname: guide\ndescription: Guide\n---\n# Policy")}})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name      string
		err       error
		downloads int
	}{{"success", nil, 1}, {"offline", ErrNotFound, 0}, {"replaced", ErrConflict, 0}, {"no-audit", ErrAudit, 1}} {
		t.Run(tc.name, func(t *testing.T) {
			r := &skillReadRepo{change: tc.name}
			file, err := New(r, &zipStorage{data: packed}).ReadPublishedSkill(t.Context(), "reader", "guide", "")
			if !errors.Is(err, tc.err) || (file.Content != "") != (tc.err == nil) || r.downloads != tc.downloads {
				t.Fatal("snapshot or audit mismatch", file, err, r.downloads)
			}
		})
	}
}
