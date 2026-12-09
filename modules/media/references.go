package media

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"time"

	contract "github.com/TundraWork/Ex-Otogi/pkg/media"
	"github.com/TundraWork/Ex-Otogi/pkg/otogi"
)

// maxReferenceBytes bounds a reference picture: a 4K screenshot saved as
// PNG takes some 10 to 15 MiB.
const maxReferenceBytes = 20 << 20

// referenceAdmin is the service through which the management plane manages
// the reference pictures.
type referenceAdmin struct{ m *Module }

// References returns every reference picture by number.
func (r referenceAdmin) References(ctx context.Context) ([]contract.Reference, error) {
	return r.m.store.references(ctx)
}

// Picture returns reference picture id itself.
func (r referenceAdmin) Picture(ctx context.Context, id int) (otogi.Media, error) {
	ref, data, err := r.m.store.referencePicture(ctx, id)
	if err != nil {
		return otogi.Media{}, err
	}
	return otogi.Media{Role: otogi.MediaImage, MediaType: ref.MediaType, ByteSize: ref.Size, Filename: "reference-" + strconv.Itoa(id),
		Hashes: []otogi.MediaHash{{Algorithm: "sha256", Value: ref.SHA256}},
		Source: otogi.MediaSource{Kind: otogi.MediaSourceInline, Inline: data}}, nil
}

// Add keeps data with description, recorded either way.
func (r referenceAdmin) Add(ctx context.Context, data []byte, description, by string) (contract.Reference, error) {
	payload := map[string]any{"action": "add", "by": by, "bytes": len(data)}
	refuse := func(x *contract.ReferenceRefusal) (contract.Reference, error) {
		payload["reason"] = x.Reason
		if x.ID != 0 {
			payload["id"] = x.ID
		}
		r.m.recordReference(ctx, "skipped", payload)
		return contract.Reference{}, x
	}
	if len(data) > maxReferenceBytes {
		return refuse(&contract.ReferenceRefusal{Reason: "too large",
			Message: fmt.Sprintf("That picture is %.1f MiB; a reference picture can be at most %d MiB.", float64(len(data))/(1<<20), maxReferenceBytes>>20)})
	}
	mediaType := http.DetectContentType(data)
	payload["media_type"] = mediaType
	if !slices.Contains(stickerTypes, mediaType) {
		return refuse(&contract.ReferenceRefusal{Reason: "not png, jpeg, gif, or webp", Message: "Only PNG, JPEG, GIF, and WebP pictures can be kept."})
	}
	sum := sha256.Sum256(data)
	payload["sha256"] = hex.EncodeToString(sum[:])
	ref, added, err := r.m.store.addReference(ctx, contract.Reference{Description: description, MediaType: mediaType, SHA256: sum[:], AddedBy: by, AddedAt: r.m.now()}, data)
	if err != nil {
		return contract.Reference{}, err
	}
	if !added {
		return refuse(&contract.ReferenceRefusal{Reason: "already kept", Message: fmt.Sprintf("Already kept as reference picture %d.", ref.ID), ID: ref.ID})
	}
	payload["id"], payload["description"] = ref.ID, description
	r.m.recordReference(ctx, "ok", payload)
	return ref, nil
}

// Describe sets reference picture id's description.
func (r referenceAdmin) Describe(ctx context.Context, id int, description, by string) (contract.Reference, error) {
	ref, err := r.m.store.describeReference(ctx, id, description)
	if err != nil {
		return contract.Reference{}, err
	}
	r.m.recordReference(ctx, "ok", map[string]any{"action": "describe", "id": id, "description": description, "by": by})
	return ref, nil
}

// Remove removes reference picture id.
func (r referenceAdmin) Remove(ctx context.Context, id int, by string) error {
	if err := r.m.store.removeReference(ctx, id); err != nil {
		return err
	}
	r.m.recordReference(ctx, "ok", map[string]any{"action": "remove", "id": id, "by": by})
	return nil
}

// recordReference records a change to the reference pictures, made through
// the management plane and so on no event.
func (m *Module) recordReference(ctx context.Context, outcome string, payload map[string]any) {
	m.host.Record(ctx, otogi.Record{Kind: "media.reference", Outcome: outcome, Payload: payload})
}

// referenceColumns are what scanReference reads, in its order.
const referenceColumns = `id, description, media_type, length(bytes), sha256, added_by, added_at`

// scanReference reads a row of referenceColumns.
func scanReference(row interface{ Scan(...any) error }) (contract.Reference, error) {
	var ref contract.Reference
	var at int64
	err := row.Scan(&ref.ID, &ref.Description, &ref.MediaType, &ref.Size, &ref.SHA256, &ref.AddedBy, &at)
	ref.AddedAt = time.UnixMilli(at).UTC()
	return ref, err
}

// references returns every reference picture by number.
func (s *store) references(ctx context.Context) ([]contract.Reference, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+referenceColumns+` FROM reference_pictures ORDER BY id`)
	if err != nil {
		return nil, fmt.Errorf("media store: list reference pictures: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []contract.Reference
	for rows.Next() {
		ref, err := scanReference(rows)
		if err != nil {
			return nil, fmt.Errorf("media store: list reference pictures: %w", err)
		}
		out = append(out, ref)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("media store: list reference pictures: %w", err)
	}
	return out, nil
}

// reference returns reference picture id, contract.ErrNoReference when
// there is none.
func (s *store) reference(ctx context.Context, id int) (contract.Reference, error) {
	ref, err := scanReference(s.db.QueryRowContext(ctx, `SELECT `+referenceColumns+` FROM reference_pictures WHERE id = ?`, id))
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return contract.Reference{}, contract.ErrNoReference
	case err != nil:
		return contract.Reference{}, fmt.Errorf("media store: read reference picture: %w", err)
	}
	return ref, nil
}

// referencePicture returns reference picture id and its bytes.
func (s *store) referencePicture(ctx context.Context, id int) (contract.Reference, []byte, error) {
	var ref contract.Reference
	var data []byte
	var at int64
	err := s.db.QueryRowContext(ctx, `SELECT id, description, media_type, sha256, added_by, added_at, bytes FROM reference_pictures WHERE id = ?`, id).
		Scan(&ref.ID, &ref.Description, &ref.MediaType, &ref.SHA256, &ref.AddedBy, &at, &data)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return contract.Reference{}, nil, contract.ErrNoReference
	case err != nil:
		return contract.Reference{}, nil, fmt.Errorf("media store: read reference picture: %w", err)
	}
	ref.Size, ref.AddedAt = int64(len(data)), time.UnixMilli(at).UTC()
	return ref, data, nil
}

// addReference keeps ref, its picture data, and returns it numbered; added
// is false when its picture is kept already, which is returned instead.
// It looks for the picture before inserting it: an insert that conflicts
// still takes a number.
func (s *store) addReference(ctx context.Context, ref contract.Reference, data []byte) (out contract.Reference, added bool, err error) {
	kept := func() (contract.Reference, bool, error) {
		var id int
		switch err := s.db.QueryRowContext(ctx, `SELECT id FROM reference_pictures WHERE sha256 = ?`, ref.SHA256).Scan(&id); {
		case errors.Is(err, sql.ErrNoRows):
			return contract.Reference{}, false, nil
		case err != nil:
			return contract.Reference{}, false, fmt.Errorf("media store: keep reference picture: %w", err)
		}
		out, err := s.reference(ctx, id)
		return out, err == nil, err
	}
	if out, ok, err := kept(); err != nil || ok {
		return out, false, err
	}
	var id int
	err = s.db.QueryRowContext(ctx, `INSERT INTO reference_pictures (sha256, media_type, bytes, description, added_by, added_at)
		VALUES (?, ?, ?, ?, ?, ?) ON CONFLICT (sha256) DO NOTHING RETURNING id`,
		ref.SHA256, ref.MediaType, data, ref.Description, ref.AddedBy, ref.AddedAt.UnixMilli()).Scan(&id)
	switch {
	case errors.Is(err, sql.ErrNoRows): // kept meanwhile
		out, _, err := kept()
		return out, false, err
	case err != nil:
		return contract.Reference{}, false, fmt.Errorf("media store: keep reference picture: %w", err)
	}
	ref.ID, ref.Size, ref.AddedAt = id, int64(len(data)), time.UnixMilli(ref.AddedAt.UnixMilli()).UTC()
	return ref, true, nil
}

// describeReference sets reference picture id's description and returns
// it.
func (s *store) describeReference(ctx context.Context, id int, description string) (contract.Reference, error) {
	res, err := s.db.ExecContext(ctx, `UPDATE reference_pictures SET description = ? WHERE id = ?`, description, id)
	if err != nil {
		return contract.Reference{}, fmt.Errorf("media store: describe reference picture: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return contract.Reference{}, contract.ErrNoReference
	}
	return s.reference(ctx, id)
}

// removeReference removes reference picture id.
func (s *store) removeReference(ctx context.Context, id int) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM reference_pictures WHERE id = ?`, id)
	if err != nil {
		return fmt.Errorf("media store: remove reference picture: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return contract.ErrNoReference
	}
	return nil
}
