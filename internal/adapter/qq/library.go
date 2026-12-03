package qq

import (
	"bytes"
	"context"
	"crypto/md5"  //nolint:gosec // QQ's media library asks for the file's MD5 and SHA-1; they name the file, they protect nothing
	"crypto/sha1" //nolint:gosec // as above
	"encoding/hex"
	"fmt"
	"image"
	_ "image/gif" // image.DecodeConfig reads the size of each picture QQ takes
	_ "image/jpeg"
	_ "image/png"
	"io"
	"net/http"
	"path"
	"slices"
	"strings"

	_ "golang.org/x/image/webp"

	"github.com/TundraWork/Ex-Otogi/pkg/otogi"
	"github.com/TundraWork/Ex-Otogi/pkg/webpanim"
)

// QQ shows a picture inside a Markdown message when it comes from the bot's
// media library (素材管理): the picture is uploaded there first, and the
// message names it by a qqbot-media:// reference. QQ copies the picture
// when the message goes out, so the library's copy is deleted once QQ has
// answered. A library holds 100 pictures of at most 10 MB, PNG, JPEG, GIF
// or WebP, and drops one 90 days after its last use.

// maxLibraryBytes is the largest picture the media library takes.
const maxLibraryBytes = 10 << 20

// libraryTypes are the pictures the media library takes.
var libraryTypes = []string{"image/png", "image/jpeg", "image/gif", "image/webp"}

// picture is an image to send through the media library: its bytes, its
// type, and its size, which QQ's phone app needs to show it (without it
// the phone app shows "[image]"; seen in a group on 2026-12-03).
type picture struct {
	data          []byte
	contentType   string
	name          string
	role          otogi.MediaRole
	width, height int
}

// pictureOf is media as a picture for the media library, or false when the
// library cannot take it or its size cannot be read: such media goes as an
// upload of its own. An animated WebP goes as a GIF, as uploads do.
func pictureOf(media otogi.Media) (picture, bool) {
	if fileType(media) != 1 || media.Source.Kind != otogi.MediaSourceInline {
		return picture{}, false
	}
	media, err := sendable(media)
	if err != nil {
		return picture{}, false
	}
	p := picture{data: media.Source.Inline, contentType: http.DetectContentType(media.Source.Inline), name: media.Filename, role: media.Role}
	if len(p.data) > maxLibraryBytes || !slices.Contains(libraryTypes, p.contentType) {
		return picture{}, false
	}
	config, _, err := image.DecodeConfig(bytes.NewReader(p.data))
	if err != nil || config.Width == 0 || config.Height == 0 {
		return picture{}, false
	}
	p.width, p.height = config.Width, config.Height
	if p.name == "" {
		p.name = "image." + strings.TrimPrefix(p.contentType, "image/")
	}
	return p, true
}

// sendable is media as QQ takes it: an animated WebP, which QQ refuses, as
// a GIF (gifOf).
func sendable(media otogi.Media) (otogi.Media, error) {
	if media.Source.Kind != otogi.MediaSourceInline || http.DetectContentType(media.Source.Inline) != "image/webp" {
		return media, nil
	}
	if animated, _ := webpanim.Animated(media.Source.Inline); !animated {
		return media, nil
	}
	data, err := gifOf(media.Source.Inline)
	if err != nil {
		return media, fmt.Errorf("qq: an animated webp as a gif: %w: %w", err, otogi.ErrInvalid)
	}
	media.Source.Inline, media.MediaType = data, "image/gif"
	if media.Filename != "" {
		media.Filename = strings.TrimSuffix(media.Filename, path.Ext(media.Filename)) + ".gif"
	}
	return media, nil
}

// putLibrary uploads p to the media library and returns its ID and the
// reference a Markdown message shows it by.
func (x *effects) putLibrary(ctx context.Context, p picture) (imageID, ref string, err error) {
	sum, sha := md5.Sum(p.data), sha1.Sum(p.data) //nolint:gosec // see the imports
	var prepared struct {
		UploadID     string `json:"upload_id"`
		PresignedURL string `json:"presigned_url"`
	}
	in := map[string]any{"file_name": p.name, "file_size": len(p.data), "content_type": p.contentType, "md5": hex.EncodeToString(sum[:]), "sha1": hex.EncodeToString(sha[:])}
	if err := x.retry(ctx, func(ctx context.Context) error {
		return x.api.call(ctx, http.MethodPost, "/v2/media-images/prepare", in, &prepared)
	}); err != nil {
		return "", "", err
	}
	var etag string
	if err := x.retry(ctx, func(ctx context.Context) error {
		var putErr error
		etag, putErr = x.putPresigned(ctx, prepared.PresignedURL, p)
		return putErr
	}); err != nil {
		return "", "", err
	}
	var done struct {
		ImageID string `json:"image_id"`
		URL     string `json:"url"`
	}
	if err := x.retry(ctx, func(ctx context.Context) error {
		return x.api.call(ctx, http.MethodPost, "/v2/media-images/complete", map[string]string{"upload_id": prepared.UploadID, "md5": etag}, &done)
	}); err != nil {
		return "", "", err
	}
	return done.ImageID, done.URL, nil
}

// putPresigned puts p's bytes at the address prepare gave, which is signed
// for them: it carries no QQ token, and the type must be the one declared.
// It returns the ETag, the bytes' MD5, which complete asks for. Errors name
// no address: it carries a signature.
func (x *effects) putPresigned(ctx context.Context, url string, p picture) (string, error) {
	const what = "media library upload"
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, url, bytes.NewReader(p.data))
	if err != nil {
		return "", fmt.Errorf("qq PUT %s: %w", what, err)
	}
	req.Header.Set("Content-Type", p.contentType)
	resp, err := x.api.http.Do(req)
	if err != nil {
		return "", fmt.Errorf("qq PUT %s: %w", what, err)
	}
	defer func() { _ = resp.Body.Close() }()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", fmt.Errorf("qq PUT %s: read response: %w", what, err)
	}
	if resp.StatusCode >= 300 {
		return "", decodeError(http.MethodPut, what, resp.StatusCode, "", data)
	}
	return strings.Trim(resp.Header.Get("ETag"), `"`), nil
}

// deleteLibrary deletes pictures from the media library. A failure is
// logged: the picture drops out of the library 90 days after its last use.
func (x *effects) deleteLibrary(ctx context.Context, imageIDs []string) {
	for _, id := range imageIDs {
		err := x.retry(ctx, func(ctx context.Context) error {
			return x.api.call(ctx, http.MethodDelete, "/v2/media-images/"+id+"/delete", nil, nil)
		})
		if err != nil {
			x.log.Warn("qq: could not delete a picture from the media library", "image_id", id, "error", err)
		}
	}
}
