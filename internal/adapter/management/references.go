package management

import (
	"context"
	"encoding/hex"
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/TundraWork/Ex-Otogi/pkg/media"
)

// Reference is a reference picture, as the panel manages it.
type Reference struct {
	ID          int       `json:"id"`
	Description string    `json:"description" doc:"What the picture shows, as the operator wrote it: who or what, and how it is drawn."`
	MediaType   string    `json:"media_type" enum:"image/png,image/jpeg,image/gif,image/webp"`
	Bytes       int64     `json:"bytes"`
	SHA256      string    `json:"sha256" doc:"The picture's SHA-256, in hex."`
	AddedBy     string    `json:"added_by" doc:"Who kept it: the control panel's user."`
	AddedAt     time.Time `json:"added_at"`
}

func referenceOf(r media.Reference) Reference {
	return Reference{ID: r.ID, Description: r.Description, MediaType: r.MediaType, Bytes: r.Size,
		SHA256: hex.EncodeToString(r.SHA256), AddedBy: r.AddedBy, AddedAt: r.AddedAt}
}

// ReferencePath names a reference picture in a route.
type ReferencePath struct {
	ID int `path:"id" minimum:"1" doc:"The reference picture's number."`
}

// maxReferenceUpload bounds an uploaded reference picture's request: a
// reference picture is at most 20 MiB, and the media module says so for
// anything up to this.
const maxReferenceUpload = 21 << 20

// registerReferences serves the media module's reference pictures.
// references returns the running media module's service, or false when it
// is not running.
func registerReferences(api huma.API, references func() (media.ReferenceAdmin, bool)) {
	running := func() (media.ReferenceAdmin, error) {
		if r, ok := references(); ok {
			return r, nil
		}
		return nil, huma.Error503ServiceUnavailable("the media module is not running")
	}
	noReference := func(id int, err error) error {
		if errors.Is(err, media.ErrNoReference) {
			return huma.Error404NotFound("there is no reference picture " + strconv.Itoa(id))
		}
		return problem(err)
	}
	tags := []string{"Reference pictures"}
	huma.Register(api, huma.Operation{OperationID: "list-references", Method: http.MethodGet, Path: "/api/modules/media/references", Summary: "The reference pictures the media module keeps",
		Description: "Every reference picture by number, with what it shows. Answers 503 while the media module is not running.", Tags: tags},
		func(ctx context.Context, _ *struct{}) (*struct {
			Body struct {
				References []Reference `json:"references" nullable:"false"`
			}
		}, error,
		) {
			r, err := running()
			if err != nil {
				return nil, err
			}
			all, err := r.References(ctx)
			if err != nil {
				return nil, problem(err)
			}
			out := &struct {
				Body struct {
					References []Reference `json:"references" nullable:"false"`
				}
			}{}
			out.Body.References = make([]Reference, len(all))
			for i, ref := range all {
				out.Body.References[i] = referenceOf(ref)
			}
			return out, nil
		})
	huma.Register(api, huma.Operation{OperationID: "get-reference-picture", Method: http.MethodGet, Path: "/api/modules/media/references/{id}/picture", Summary: "A reference picture itself",
		Description: "The picture, with its type. A reference picture never changes, so it may be cached for good; its ETag is its SHA-256.", Tags: tags},
		func(ctx context.Context, in *ReferencePath) (*huma.StreamResponse, error) {
			r, err := running()
			if err != nil {
				return nil, err
			}
			md, err := r.Picture(ctx, in.ID)
			if err != nil {
				return nil, noReference(in.ID, err)
			}
			etag := ""
			for _, h := range md.Hashes {
				if h.Algorithm == "sha256" {
					etag = `"` + hex.EncodeToString(h.Value) + `"`
				}
			}
			return &huma.StreamResponse{Body: func(hc huma.Context) {
				hc.SetHeader("Content-Type", md.MediaType)
				hc.SetHeader("Cache-Control", "private, max-age=31536000, immutable")
				if etag != "" {
					hc.SetHeader("ETag", etag)
				}
				_, _ = hc.BodyWriter().Write(md.Source.Inline) // the client is gone if this fails
			}}, nil
		})
	huma.Register(api, huma.Operation{OperationID: "add-reference", Method: http.MethodPost, Path: "/api/modules/media/references", Summary: "Keep a reference picture",
		Description: "The body is the picture: PNG, JPEG, GIF, or WebP, at most 20 MiB. Answers 201 with it, numbered, its description empty until set. A picture kept already is 409, the error's value its number; any other refusal is 422, the errors naming the reason. Recorded as media.reference by the caller.", Tags: tags,
		DefaultStatus: http.StatusCreated, MaxBodyBytes: maxReferenceUpload},
		func(ctx context.Context, in *struct {
			RawBody []byte `contentType:"application/octet-stream"`
		},
		) (*struct{ Body Reference }, error) {
			r, err := running()
			if err != nil {
				return nil, err
			}
			ref, err := r.Add(ctx, in.RawBody, "", caller(ctx))
			var refusal *media.ReferenceRefusal
			switch {
			case errors.As(err, &refusal):
				detail := &huma.ErrorDetail{Message: refusal.Reason, Location: "body"}
				if refusal.ID != 0 {
					detail.Value = refusal.ID
				}
				if refusal.Reason == "already kept" {
					return nil, huma.Error409Conflict(refusal.Message, detail)
				}
				return nil, huma.Error422UnprocessableEntity(refusal.Message, detail)
			case err != nil:
				return nil, problem(err)
			}
			return &struct{ Body Reference }{referenceOf(ref)}, nil
		})
	huma.Register(api, huma.Operation{OperationID: "describe-reference", Method: http.MethodPatch, Path: "/api/modules/media/references/{id}", Summary: "Set what a reference picture shows",
		Description: "The description replaces the one it had. Recorded as media.reference by the caller.", Tags: tags},
		func(ctx context.Context, in *struct {
			ReferencePath
			Body struct {
				Description string `json:"description" doc:"What the picture shows: who or what, and how it is drawn."`
			}
		},
		) (*struct{ Body Reference }, error) {
			r, err := running()
			if err != nil {
				return nil, err
			}
			ref, err := r.Describe(ctx, in.ID, in.Body.Description, caller(ctx))
			if err != nil {
				return nil, noReference(in.ID, err)
			}
			return &struct{ Body Reference }{referenceOf(ref)}, nil
		})
	huma.Register(api, huma.Operation{OperationID: "remove-reference", Method: http.MethodDelete, Path: "/api/modules/media/references/{id}", Summary: "Remove a reference picture",
		Description: "Its number is not used again. Recorded as media.reference by the caller.", Tags: tags, DefaultStatus: http.StatusNoContent},
		func(ctx context.Context, in *ReferencePath) (*struct{}, error) {
			r, err := running()
			if err != nil {
				return nil, err
			}
			if err := r.Remove(ctx, in.ID, caller(ctx)); err != nil {
				return nil, noReference(in.ID, err)
			}
			return nil, nil
		})
}
