package media

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"image/draw"
	"image/gif"
	"image/jpeg"
	"image/png"
	"io"
	"math/bits"
	"net/http"
	"time"

	"golang.org/x/image/webp"

	contract "github.com/TundraWork/Ex-Otogi/pkg/media"
	"github.com/TundraWork/Ex-Otogi/pkg/otogi"
	"github.com/TundraWork/Ex-Otogi/pkg/webpanim"
)

// A look is what a picture looks like, so a kept sticker is known in
// another file: QQ hands a sticker posted through it back recompressed, as
// a still of its first frame, or with its EXIF rewritten. It is the first
// frame, on white, as a 64-bit difference hash, its 9x8 cells' brightness
// each against the next one's in its row, and the frame's mean color, which
// the hash leaves out: a picture recolored or of one color reads as another.
// On Eku's 32 stickers and the 896 pictures their chats kept, the copies of
// stickers were 0 bits from them, two stickers 7 bits apart at the least,
// and any other picture 14 bits from the nearest sticker of its color.
// Cells that are equal, as a flat background's are, tip either way in a
// lossy copy; a dead zone between neighbors would hide that, but at 2 of
// 255 it brought those two stickers 4 bits apart, so there is none.
const (
	lookCols, lookRows = 9, 8
	lookSize           = 8 + 3 // the hash, big-endian, then red, green, and blue
	// lookColors is how far apart two looks' mean colors may be, in any
	// channel, out of 255, for them to be the same picture: recompressing
	// and reducing to a palette move them a little.
	lookColors = 16
)

// stickerByLook returns the kept sticker whose look is nearest the look of
// the media under k, within sticker_distance; none while the media has no
// look.
func (m *Module) stickerByLook(ctx context.Context, k key) (sticker, int, bool, error) {
	look, ok, err := m.store.look(ctx, k)
	if err != nil || !ok {
		return sticker{}, 0, false, err
	}
	return m.store.stickerByLook(ctx, look, m.distance)
}

// lookFetched keeps the look of data, the media under k, seen in chat, and
// returns the kept sticker it is, recorded as knownSticker records it:
// fetched to be described, it then is not. Data with no look, a video
// among it, is left as it is.
func (m *Module) lookFetched(ctx context.Context, chat string, k key, data []byte) (contract.Description, bool, error) {
	look, err := lookOf(data)
	if err != nil {
		m.host.Logger().DebugContext(ctx, "media: no look", "key", k.String(), "error", err)
		return contract.Description{}, false, nil
	}
	if err := m.store.putLook(ctx, k, look, m.now()); err != nil {
		return contract.Description{}, false, err
	}
	return m.knownSticker(ctx, chat, k)
}

// lookAgain gives md, under k, described before looks were kept and seen
// again in chat, its look, and returns the kept sticker it then is, and
// the bytes it fetched, for keeping the picture. The look is taken from
// data, md's bytes when they were fetched already, else from md's kept
// original, else from md fetched once more. Media with a look is left as
// it is; a fetch that fails leaves it without one until it comes back.
func (m *Module) lookAgain(ctx context.Context, inv otogi.Invocation, from otogi.Destination, chat string, k key, md otogi.Media, data []byte) (contract.Description, []byte, bool, error) {
	if _, ok, err := m.store.look(ctx, k); err != nil || ok {
		return contract.Description{}, nil, false, err
	}
	var fetched []byte
	if data == nil {
		var kept bool
		var err error
		if data, kept, err = m.store.originalBytes(ctx, k); err != nil {
			return contract.Description{}, nil, false, err
		}
		if !kept {
			fetched = md.Source.Inline
			if md.Source.Kind != otogi.MediaSourceInline {
				if fetched, err = inv.FetchMedia(ctx, from, md.Source); err != nil {
					m.host.Logger().WarnContext(ctx, "media: fetch for a look", "key", k.String(), "error", err)
					return contract.Description{}, nil, false, nil
				}
			}
			data = fetched
		}
	}
	d, ok, err := m.lookFetched(ctx, chat, k, data)
	return d, fetched, ok, err
}

// lookStickers gives each sticker kept without a look, as before looks
// were kept, its look. A picture that does not decode keeps none and is
// known by its file alone; only storage errors are returned.
func (m *Module) lookStickers(ctx context.Context) error {
	ids, err := m.store.unlooked(ctx)
	if err != nil {
		return err
	}
	for _, id := range ids {
		st, ok, err := m.store.stickerPicture(ctx, id)
		if err != nil || !ok {
			return err
		}
		look, err := lookOf(st.Bytes)
		if err != nil {
			m.host.Logger().WarnContext(ctx, "media: a sticker without a look", "sticker", id, "error", err)
			continue
		}
		if err := m.store.setStickerLook(ctx, id, look); err != nil {
			return err
		}
	}
	return nil
}

// lookOf is data's look; it fails on content that is not a picture or an
// animation, or is too large to decode, as describing it would.
func lookOf(data []byte) ([]byte, error) {
	switch detected := http.DetectContentType(data); detected {
	case "image/gif":
		return gifLook(data)
	case "image/webp":
		if animated, _ := webpanim.Animated(data); animated {
			return webpLook(data)
		}
		return stillLook(data, webp.DecodeConfig, webp.Decode)
	case "image/png":
		return stillLook(data, png.DecodeConfig, png.Decode)
	case "image/jpeg":
		return stillLook(data, jpeg.DecodeConfig, jpeg.Decode)
	default:
		return nil, fmt.Errorf("look: content is %s", detected)
	}
}

// gifLook is the look of a GIF's first frame, decoded alone and drawn on
// the canvas its screen gives, as gifFrames draws it; a GIF too large to
// describe has none.
func gifLook(data []byte) ([]byte, error) {
	size, err := gifDecoded(data)
	if err != nil {
		return nil, fmt.Errorf("look: %w", err)
	}
	if size > maxDecoded {
		return nil, fmt.Errorf("look: %d MiB: %w", size>>20, errTooLarge)
	}
	c, err := gif.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("look: %w", err)
	}
	first, err := gif.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("look: %w", err)
	}
	bounds := image.Rect(0, 0, c.Width, c.Height)
	if bounds.Empty() {
		bounds = first.Bounds()
	}
	canvas := image.NewRGBA(bounds)
	draw.Draw(canvas, first.Bounds(), first, first.Bounds().Min, draw.Over)
	return lookFrame(canvas)
}

// errFirstFrame stops compositing an animated WebP after its first frame.
var errFirstFrame = errors.New("look: the first frame is enough")

// webpLook is the look of an animated WebP's first frame, composited as
// webpFrames composites it, the frames after it not decoded; one whose
// canvas and largest frame take more than maxDecoded has none.
func webpLook(data []byte) ([]byte, error) {
	a, err := webpanim.Read(data)
	if err != nil {
		return nil, fmt.Errorf("look: %w", err)
	}
	if size := 4 * (int64(a.Canvas.Dx())*int64(a.Canvas.Dy()) + a.Largest()); size > maxDecoded {
		return nil, fmt.Errorf("look: %d MiB: %w", size>>20, errTooLarge)
	}
	var look []byte
	err = a.Composite(func(_ int, canvas *image.RGBA, _ time.Duration) error {
		var err error
		if look, err = lookFrame(canvas); err != nil {
			return err
		}
		return errFirstFrame
	})
	if !errors.Is(err, errFirstFrame) {
		return nil, fmt.Errorf("look: %w", err)
	}
	return look, nil
}

// stillLook decodes a still picture and takes its look; one that would take
// more than maxDecoded is not decoded.
func stillLook(data []byte, config func(io.Reader) (image.Config, error), decode func(io.Reader) (image.Image, error)) ([]byte, error) {
	c, err := config(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("look: %w", err)
	}
	if size := 4 * int64(c.Width) * int64(c.Height); size > maxDecoded {
		return nil, fmt.Errorf("look: %d MiB: %w", size>>20, errTooLarge)
	}
	img, err := decode(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("look: %w", err)
	}
	canvas := image.NewRGBA(image.Rectangle{Max: img.Bounds().Size()})
	draw.Draw(canvas, canvas.Bounds(), img, img.Bounds().Min, draw.Src)
	return lookFrame(canvas)
}

// lookFrame is a frame's look, a frameEncoder: each cell's brightness is
// the mean of the pixels it covers, at least one, on white.
func lookFrame(canvas *image.RGBA) ([]byte, error) {
	w, h := canvas.Bounds().Dx(), canvas.Bounds().Dy()
	if w == 0 || h == 0 {
		return nil, errors.New("look: an empty frame")
	}
	var cells [lookRows][lookCols]float64
	for row := range lookRows {
		y0 := row * h / lookRows
		y1 := max((row+1)*h/lookRows, y0+1)
		for col := range lookCols {
			x0 := col * w / lookCols
			x1 := max((col+1)*w/lookCols, x0+1)
			var sum float64
			for y := y0; y < y1; y++ {
				p := canvas.Pix[y*canvas.Stride:]
				for x := x0; x < x1; x++ {
					r, g, b, a := p[4*x], p[4*x+1], p[4*x+2], p[4*x+3]
					// Premultiplied: on white, each channel gains what alpha leaves.
					sum += 0.299*float64(r) + 0.587*float64(g) + 0.114*float64(b) + float64(255-a)
				}
			}
			cells[row][col] = sum / float64((y1-y0)*(x1-x0))
		}
	}
	var hash uint64
	for row := range lookRows {
		for col := range lookCols - 1 {
			hash <<= 1
			if cells[row][col] < cells[row][col+1] {
				hash |= 1
			}
		}
	}
	var mean [3]uint64
	for y := range h {
		p := canvas.Pix[y*canvas.Stride:]
		for x := range w {
			white := 255 - uint64(p[4*x+3])
			for c := range 3 {
				mean[c] += uint64(p[4*x+c]) + white
			}
		}
	}
	out := binary.BigEndian.AppendUint64(make([]byte, 0, lookSize), hash)
	for c := range 3 {
		out = append(out, byte(mean[c]/uint64(w*h)))
	}
	return out, nil
}

// lookDistance is how many bits apart two looks' hashes are; alike is
// false when their mean colors are too far apart for them to be one
// picture.
func lookDistance(a, b []byte) (distance int, alike bool) {
	for c := 8; c < lookSize; c++ {
		if d := int(a[c]) - int(b[c]); d > lookColors || d < -lookColors {
			return 0, false
		}
	}
	return bits.OnesCount64(binary.BigEndian.Uint64(a) ^ binary.BigEndian.Uint64(b)), true
}
