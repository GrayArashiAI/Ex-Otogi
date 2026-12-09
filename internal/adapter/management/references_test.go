package management

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/TundraWork/Ex-Otogi/pkg/media"
	"github.com/TundraWork/Ex-Otogi/pkg/otogi"
)

// fakeReferences keeps reference pictures in memory and notes who changed
// them.
type fakeReferences struct {
	kept []media.Reference
	by   []string
}

func (f *fakeReferences) References(context.Context) ([]media.Reference, error) { return f.kept, nil }

func (f *fakeReferences) Picture(_ context.Context, id int) (otogi.Media, error) {
	for _, r := range f.kept {
		if r.ID == id {
			return otogi.Media{MediaType: r.MediaType, Hashes: []otogi.MediaHash{{Algorithm: "sha256", Value: r.SHA256}},
				Source: otogi.MediaSource{Kind: otogi.MediaSourceInline, Inline: []byte("\x89PNG")}}, nil
		}
	}
	return otogi.Media{}, media.ErrNoReference
}

func (f *fakeReferences) Add(_ context.Context, data []byte, description, by string) (media.Reference, error) {
	f.by = append(f.by, "add "+by)
	switch string(data) {
	case "again":
		return media.Reference{}, &media.ReferenceRefusal{Reason: "already kept", Message: "Already kept as reference picture 1.", ID: 1}
	case "text":
		return media.Reference{}, &media.ReferenceRefusal{Reason: "not png, jpeg, gif, or webp", Message: "Only PNG, JPEG, GIF, and WebP pictures can be kept."}
	}
	r := media.Reference{ID: 2, Description: description, MediaType: "image/png", Size: int64(len(data)), AddedBy: by}
	f.kept = append(f.kept, r)
	return r, nil
}

func (f *fakeReferences) Describe(_ context.Context, id int, description, by string) (media.Reference, error) {
	f.by = append(f.by, "describe "+by)
	for i, r := range f.kept {
		if r.ID == id {
			f.kept[i].Description = description
			return f.kept[i], nil
		}
	}
	return media.Reference{}, media.ErrNoReference
}

func (f *fakeReferences) Remove(_ context.Context, id int, by string) error {
	f.by = append(f.by, "remove "+by)
	for i, r := range f.kept {
		if r.ID == id {
			f.kept = append(f.kept[:i], f.kept[i+1:]...)
			return nil
		}
	}
	return media.ErrNoReference
}

// The reference picture routes manage the media module's reference
// pictures by the caller, and answer 503 while it is not running.
func TestReferenceRoutes(t *testing.T) {
	fake := &fakeReferences{kept: []media.Reference{{ID: 1, Description: "艾可的正面立绘", MediaType: "image/png", Size: 4, SHA256: []byte{0xab, 0xcd},
		AddedBy: "management API", AddedAt: time.Unix(1000, 0).UTC()}}}
	running := true
	handler, err := newHandler(ServerConfig{Token: "secret", Events: openLog(t), Status: func(context.Context) Status { return Status{} },
		Ready: func() bool { return true }, Shutdown: func() {},
		References: func() (media.ReferenceAdmin, bool) { return fake, running }})
	if err != nil {
		t.Fatal(err)
	}
	do := func(method, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer secret")
		if method == http.MethodPost {
			req.Header.Set("Content-Type", "application/octet-stream")
		} else if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec
	}
	for _, c := range []struct {
		method, path, body string
		code               int
		contains           string
	}{
		{"GET", "/api/modules/media/references", "", 200, `{"references":[{"id":1,"description":"艾可的正面立绘","media_type":"image/png","bytes":4,"sha256":"abcd","added_by":"management API","added_at":"1970-01-01T00:16:40Z"}]}`},
		{"GET", "/api/modules/media/references/9/picture", "", 404, "there is no reference picture 9"},
		{"POST", "/api/modules/media/references", "again", 409, `"detail":"Already kept as reference picture 1."`},
		{"POST", "/api/modules/media/references", "again", 409, `"message":"already kept","location":"body","value":1`},
		{"POST", "/api/modules/media/references", "text", 422, `"message":"not png, jpeg, gif, or webp"`},
		{"POST", "/api/modules/media/references", "\x89PNG", 201, `"id":2`},
		{"PATCH", "/api/modules/media/references/2", `{"description":"Q 版艾可"}`, 200, `"description":"Q 版艾可"`},
		{"PATCH", "/api/modules/media/references/9", `{"description":"x"}`, 404, "there is no reference picture 9"},
		{"DELETE", "/api/modules/media/references/2", "", 204, ""},
		{"DELETE", "/api/modules/media/references/2", "", 404, "there is no reference picture 2"},
	} {
		rec := do(c.method, c.path, c.body)
		if rec.Code != c.code || !strings.Contains(rec.Body.String(), c.contains) {
			t.Errorf("%s %s: %d %s, want %d with %s", c.method, c.path, rec.Code, rec.Body, c.code, c.contains)
		}
	}
	want := "add management API, add management API, add management API, add management API, describe management API, describe management API, remove management API, remove management API"
	if got := strings.Join(fake.by, ", "); got != want {
		t.Errorf("by:\n%s\nwant\n%s", got, want)
	}

	rec := do("GET", "/api/modules/media/references/1/picture", "")
	if rec.Code != 200 || rec.Body.String() != "\x89PNG" || rec.Header().Get("Content-Type") != "image/png" || rec.Header().Get("ETag") != `"abcd"` ||
		rec.Header().Get("Cache-Control") != "private, max-age=31536000, immutable" {
		t.Errorf("picture: %d %q %v", rec.Code, rec.Body, rec.Header())
	}
	// A reference picture may be 20 MiB, past huma's 1 MiB default; the
	// route takes up to 21 MiB and leaves what is too large to the module.
	if rec := do("POST", "/api/modules/media/references", string(bytes.Repeat([]byte{0}, 20<<20))); rec.Code != http.StatusCreated {
		t.Errorf("an upload of 20 MiB: %d", rec.Code)
	}
	if rec := do("POST", "/api/modules/media/references", string(bytes.Repeat([]byte{0}, maxReferenceUpload+1))); rec.Code != http.StatusRequestEntityTooLarge {
		t.Errorf("an upload over 21 MiB: %d", rec.Code)
	}

	running = false
	for _, path := range []string{"/api/modules/media/references", "/api/modules/media/references/1/picture"} {
		if rec := do("GET", path, ""); rec.Code != http.StatusServiceUnavailable {
			t.Errorf("GET %s while media is not running: %d", path, rec.Code)
		}
	}
}
