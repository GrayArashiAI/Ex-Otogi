package media

import (
	"bytes"
	"context"
	"errors"
	"image/color"
	"testing"

	contract "github.com/TundraWork/Ex-Otogi/pkg/media"
)

// Reference pictures are kept once each, described, read back, and
// removed, each change recorded; numbers are not used again.
func TestReferences(t *testing.T) {
	h := newHarness(t, 1)
	admin := h.host.services[contract.ReferenceAdminService].(contract.ReferenceAdmin)
	ctx := context.Background()
	refusal := func(_ contract.Reference, err error) *contract.ReferenceRefusal {
		t.Helper()
		var r *contract.ReferenceRefusal
		if !errors.As(err, &r) {
			t.Fatalf("err = %v, want a refusal", err)
		}
		return r
	}

	picture := pngOf(t, color.White)
	ref, err := admin.Add(ctx, picture, "", "op")
	if err != nil || ref.ID != 1 || ref.MediaType != "image/png" || ref.Size != int64(len(picture)) || ref.AddedBy != "op" || ref.Description != "" {
		t.Fatalf("Add = %+v, %v", ref, err)
	}
	if p := h.host.last("media.reference"); p["action"] != "add" || p["id"] != 1 || p["by"] != "op" {
		t.Fatalf("media.reference = %v", p)
	}
	if r := refusal(admin.Add(ctx, picture, "", "op")); r.Reason != "already kept" || r.ID != 1 {
		t.Fatalf("again: %+v", r)
	}
	if r := refusal(admin.Add(ctx, []byte("not a picture"), "", "op")); r.Reason != "not png, jpeg, gif, or webp" {
		t.Fatalf("text: %+v", r)
	}
	if r := refusal(admin.Add(ctx, append([]byte("\x89PNG\r\n\x1a\n"), make([]byte, maxReferenceBytes)...), "", "op")); r.Reason != "too large" {
		t.Fatalf("too large: %+v", r)
	}
	if p := h.host.last("media.reference"); p["reason"] != "too large" {
		t.Fatalf("media.reference = %v", p)
	}

	if ref, err := admin.Describe(ctx, 1, "艾可的正面立绘", "op"); err != nil || ref.Description != "艾可的正面立绘" || ref.Size != int64(len(picture)) {
		t.Fatalf("Describe = %+v, %v", ref, err)
	}
	if _, err := admin.Describe(ctx, 9, "x", "op"); !errors.Is(err, contract.ErrNoReference) {
		t.Fatalf("Describe 9: %v", err)
	}
	md, err := admin.Picture(ctx, 1)
	if err != nil || !bytes.Equal(md.Source.Inline, picture) || md.MediaType != "image/png" {
		t.Fatalf("Picture = %+v, %v", md, err)
	}

	if err := admin.Remove(ctx, 1, "op"); err != nil {
		t.Fatal(err)
	}
	if err := admin.Remove(ctx, 1, "op"); !errors.Is(err, contract.ErrNoReference) {
		t.Fatalf("Remove again: %v", err)
	}
	if _, err := admin.Picture(ctx, 1); !errors.Is(err, contract.ErrNoReference) {
		t.Fatalf("Picture of a removed one: %v", err)
	}
	if ref, err := admin.Add(ctx, pngOf(t, color.Black), "Q 版艾可", "op"); err != nil || ref.ID != 2 || ref.Description != "Q 版艾可" {
		t.Fatalf("Add after a removal = %+v, %v", ref, err)
	}
	all, err := admin.References(ctx)
	if err != nil || len(all) != 1 || all[0].ID != 2 || all[0].Description != "Q 版艾可" {
		t.Fatalf("References = %+v, %v", all, err)
	}
}
