package media

import (
	"bytes"
	"cmp"
	"context"
	"image"
	"image/color"
	"image/draw"
	"image/gif"
	"image/jpeg"
	"image/png"
	"testing"

	xdraw "golang.org/x/image/draw"

	"github.com/TundraWork/Ex-Otogi/pkg/otogi"
)

// face is a picture with something to see: a dark disc left of center on a
// gradient, each shading from left to right, mirrored with flip.
func face(flip bool) *image.RGBA {
	const w, h = 120, 100
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			px := x
			if flip {
				px = w - 1 - x
			}
			c := color.RGBA{uint8(40 + 200*px/w), uint8(100 + 100*y/h), 180, 255}
			if dx, dy := px-w/3, y-h/2; dx*dx+dy*dy < h*h/16 {
				c = color.RGBA{uint8(20 + 60*px/w), 20, 60, 255}
			}
			img.Set(x, y, c)
		}
	}
	return img
}

func encoded(t *testing.T, encode func(*bytes.Buffer) error) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := encode(&b); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func pngBytes(t *testing.T, img image.Image) []byte {
	return encoded(t, func(b *bytes.Buffer) error { return png.Encode(b, img) })
}

func jpegBytes(t *testing.T, img image.Image, quality int) []byte {
	return encoded(t, func(b *bytes.Buffer) error { return jpeg.Encode(b, img, &jpeg.Options{Quality: quality}) })
}

// withEXIF is a JPEG with an EXIF segment after its start, as a camera or
// an app writes one.
func withEXIF(data []byte) []byte {
	exif := append([]byte{0xFF, 0xE1, 0, 16}, "Exif\x00\x00MM\x00*\x00\x00\x00\x08"...)
	return append(append(append([]byte{}, data[:2]...), exif...), data[2:]...)
}

// animated is a GIF of two frames, first and then second, each reduced to
// a palette.
func animated(t *testing.T, first, second image.Image) []byte {
	g := &gif.GIF{Delay: []int{10, 10}}
	for _, img := range []image.Image{first, second} {
		p := image.NewPaletted(img.Bounds(), webColors())
		draw.FloydSteinberg.Draw(p, p.Bounds(), img, image.Point{})
		g.Image = append(g.Image, p)
	}
	return encoded(t, func(b *bytes.Buffer) error { return gif.EncodeAll(b, g) })
}

// webColors is the 216 web colors, enough for a gradient dithered.
func webColors() color.Palette {
	var p color.Palette
	for r := 0; r < 256; r += 51 {
		for g := 0; g < 256; g += 51 {
			for b := 0; b < 256; b += 51 {
				p = append(p, color.RGBA{uint8(r), uint8(g), uint8(b), 255})
			}
		}
	}
	return p
}

func lookFor(t *testing.T, data []byte) []byte {
	t.Helper()
	look, err := lookOf(data)
	if err != nil {
		t.Fatal(err)
	}
	return look
}

// What QQ makes of a sticker posted through it, recompressed, smaller, as a
// still of its first frame, or with its EXIF rewritten, looks as the
// sticker does; another picture does not, mirrored, recolored, or of
// another color.
func TestLookKnowsCopies(t *testing.T) {
	base := face(false)
	want := lookFor(t, pngBytes(t, base))
	smaller := image.NewRGBA(image.Rect(0, 0, 72, 60))
	xdraw.CatmullRom.Scale(smaller, smaller.Bounds(), base, base.Bounds(), draw.Src, nil)
	for name, data := range map[string][]byte{
		"recompressed": jpegBytes(t, base, 60),
		"with EXIF":    withEXIF(jpegBytes(t, base, 90)),
		"smaller":      jpegBytes(t, smaller, 80),
		"its first frame, as a still GIF": encoded(t, func(b *bytes.Buffer) error {
			return gif.Encode(b, base, &gif.Options{NumColors: 256})
		}),
		"animated": animated(t, base, face(true)),
	} {
		if d, alike := lookDistance(want, lookFor(t, data)); !alike || d > defaultStickerDistance {
			t.Errorf("%s: %d bits, alike %v; want it known", name, d, alike)
		}
	}
	recolored := image.NewRGBA(base.Bounds())
	for i := 0; i < len(base.Pix); i += 4 {
		copy(recolored.Pix[i:], []byte{base.Pix[i+2], base.Pix[i+1], base.Pix[i], base.Pix[i+3]})
	}
	for name, data := range map[string][]byte{
		"mirrored":  pngBytes(t, face(true)),
		"recolored": pngBytes(t, recolored),
	} {
		if d, alike := lookDistance(want, lookFor(t, data)); alike && d <= defaultStickerDistance {
			t.Errorf("%s: %d bits, alike; want it another picture", name, d)
		}
	}
	if _, alike := lookDistance(lookFor(t, pngOf(t, color.Black)), lookFor(t, pngOf(t, color.White))); alike {
		t.Error("black and white read as one picture")
	}
	if _, err := lookOf([]byte("not a picture")); err == nil {
		t.Error("text has a look")
	}
}

// A copy of a kept sticker in another file is known as the sticker by its
// look, with no model asked; another picture is described as any is.
func TestStickerKnownByItsLook(t *testing.T) {
	h := newHarness(t, 1)
	h.steps[0].answers = []answer{says(picture)}
	wantPrefix(t, h.sticker(stickerCall{args: "add 发呆", media: []otogi.Media{h.image("https://qq/kept", pngBytes(t, face(false)))}}), "Kept as sticker 1: 发呆")

	copied := h.image("https://qq/copy", jpegBytes(t, face(false), 60))
	if err := h.post("m1", copied); err != nil {
		t.Fatal(err)
	}
	if h.steps[0].calls() != 1 {
		t.Fatalf("model calls = %d, want 1: the copy is known, not described", h.steps[0].calls())
	}
	if d, ok := h.lookup(copied); !ok || d.Sticker != 1 || d.Summary != "发呆" {
		t.Fatalf("Lookup = %+v, %v; want sticker 1", d, ok)
	}
	if p := h.host.last("media.described"); p["sticker"] != 1 || p["look_distance"] == nil {
		t.Fatalf("media.described = %v", p)
	}

	h.steps[0].answers = []answer{says(picture)}
	other := h.image("https://qq/other", pngBytes(t, face(true)))
	if err := h.post("m2", other); err != nil {
		t.Fatal(err)
	}
	if d, ok := h.lookup(other); !ok || d.Sticker != 0 || h.steps[0].calls() != 2 {
		t.Fatalf("Lookup = %+v, %v after %d calls; want it described", d, ok, h.steps[0].calls())
	}
}

// A copy described before its sticker was kept is the sticker from then
// on, by the look taken when it was described. One described before looks
// were kept is once it comes back: its look is taken from its kept
// original, or else from it fetched once more.
func TestCopyDescribedBeforeItsSticker(t *testing.T) {
	for _, pictures := range []bool{false, true} {
		h := newHarness(t, 1)
		if pictures {
			h = keeping(t, 1, 10)
		}
		h.steps[0].answers = []answer{says(picture), says(picture)}
		copyBytes := jpegBytes(t, face(false), 60)
		copied := h.image("https://qq/copy", copyBytes)
		if err := h.post("m1", copied); err != nil {
			t.Fatal(err)
		}
		if d, ok := h.lookup(copied); !ok || d.Sticker != 0 {
			t.Fatalf("pictures %v: Lookup = %+v, %v; want a description", pictures, d, ok)
		}
		h.sticker(stickerCall{args: "add 发呆", media: []otogi.Media{h.image("https://qq/kept", pngBytes(t, face(false)))}})
		if d, ok := h.lookup(copied); !ok || d.Sticker != 1 {
			t.Fatalf("pictures %v: Lookup = %+v, %v; want sticker 1", pictures, d, ok)
		}

		if _, err := h.m.store.db.Exec(`DELETE FROM looks`); err != nil {
			t.Fatal(err)
		}
		if d, _ := h.lookup(copied); d.Sticker != 0 {
			t.Fatalf("pictures %v: Lookup = %+v; without a look, the copy reads as described", pictures, d)
		}
		fetches := h.inv.fetches()
		if err := h.post("m2", h.image("https://qq/copy-again", copyBytes)); err != nil {
			t.Fatal(err)
		}
		if d, ok := h.lookup(copied); !ok || d.Sticker != 1 || h.steps[0].calls() != 2 {
			t.Fatalf("pictures %v: Lookup = %+v, %v after %d calls; want sticker 1, not described again", pictures, d, ok, h.steps[0].calls())
		}
		if want := map[bool]int{false: 1, true: 0}[pictures]; h.inv.fetches()-fetches != want {
			t.Fatalf("pictures %v: fetched %d times for the look, want %d", pictures, h.inv.fetches()-fetches, want)
		}
	}
}

// Stickers kept before looks were get theirs when the module starts.
func TestStickersKeptBeforeLooksGetThem(t *testing.T) {
	h := newHarness(t, 1)
	h.steps[0].answers = []answer{says(picture)}
	kept := pngBytes(t, face(false))
	h.sticker(stickerCall{args: "add 发呆", media: []otogi.Media{h.image("https://qq/kept", kept)}})
	if _, err := h.m.store.db.Exec(`UPDATE stickers SET look = NULL`); err != nil {
		t.Fatal(err)
	}
	if err := h.m.Start(context.Background(), h.host); err != nil {
		t.Fatal(err)
	}
	var look []byte
	if err := h.m.store.db.QueryRow(`SELECT look FROM stickers WHERE id = 1`).Scan(&look); err != nil || !bytes.Equal(look, lookFor(t, kept)) {
		t.Fatalf("look = %x, %v; want the picture's", look, err)
	}
}

// A picture known by where it is, described before looks were kept, gets
// its look from the bytes fetched to learn its digest when it comes back,
// fetched no more than that.
func TestCopyKnownBySourceGetsItsLook(t *testing.T) {
	h := newHarness(t, 1)
	h.steps[0].answers = []answer{says(picture), says(picture)}
	copyBytes := jpegBytes(t, face(false), 60)
	if err := h.post("m1", h.telegramImage("https://tg/copy", copyBytes)); err != nil {
		t.Fatal(err)
	}
	if _, err := h.m.store.db.Exec(`DELETE FROM looks`); err != nil {
		t.Fatal(err)
	}
	h.sticker(stickerCall{args: "add 发呆", media: []otogi.Media{h.image("https://qq/kept", pngBytes(t, face(false)))}})

	fetches := h.inv.fetches()
	again := h.telegramImage("https://tg/copy-again", copyBytes)
	if err := h.post("m2", again); err != nil {
		t.Fatal(err)
	}
	if d, ok := h.lookup(again); !ok || d.Sticker != 1 || h.steps[0].calls() != 2 {
		t.Fatalf("Lookup = %+v, %v after %d calls; want sticker 1, not described again", d, ok, h.steps[0].calls())
	}
	if n := h.inv.fetches() - fetches; n != 1 {
		t.Fatalf("fetched %d times, want once, to learn its digest", n)
	}
}

// flipped is look with the bits of mask flipped in its hash's last byte.
func flipped(look []byte, mask byte) []byte {
	out := bytes.Clone(look)
	out[7] ^= mask
	return out
}

// lowest is a mask of the lowest n bits, n up to 7.
func lowest(n int) byte { return byte(1<<n - 1) }

// lookedAt is a QQ picture under name whose look, as kept, is look.
func (h *harness) lookedAt(name string, look []byte) otogi.Media {
	h.t.Helper()
	md := h.image("https://qq/"+name, []byte(name))
	if err := h.m.store.putLook(context.Background(), key{Algorithm: "md5", Digest: md.Hashes[0].Value}, look, h.m.now()); err != nil {
		h.t.Fatal(err)
	}
	return md
}

func (h *harness) stickerLook(id int) []byte {
	h.t.Helper()
	var look []byte
	if err := h.m.store.db.QueryRow(`SELECT look FROM stickers WHERE id = ?`, id).Scan(&look); err != nil {
		h.t.Fatal(err)
	}
	return look
}

// A picture is a sticker when its look is within sticker_distance bits of
// the sticker's, and not when further.
func TestStickerDistance(t *testing.T) {
	for _, within := range []int{0, 2} {
		h := newHarnessWith(t, 1, func(c *Config) { c.StickerDistance = within })
		h.steps[0].answers = []answer{says(picture)}
		h.sticker(stickerCall{args: "add 发呆", media: []otogi.Media{h.image("https://qq/kept", pngBytes(t, face(false)))}})
		look := h.stickerLook(1)
		limit := cmp.Or(within, defaultStickerDistance)
		if d, _ := h.lookup(h.lookedAt("at the limit", flipped(look, lowest(limit)))); d.Sticker != 1 {
			t.Errorf("sticker_distance %d: %d bits away is sticker %d, want 1", within, limit, d.Sticker)
		}
		if d, _ := h.lookup(h.lookedAt("past it", flipped(look, lowest(limit+1)))); d.Sticker != 0 {
			t.Errorf("sticker_distance %d: %d bits away is sticker %d, want none", within, limit+1, d.Sticker)
		}
	}
}

// Of two stickers a picture looks like, it is the nearer, or the lower
// numbered when they are as near.
func TestNearestSticker(t *testing.T) {
	h := newHarness(t, 1)
	h.steps[0].answers = []answer{says(picture), says(picture)}
	h.sticker(stickerCall{args: "add 发呆", media: []otogi.Media{h.image("https://qq/one", pngBytes(t, face(false)))}})
	h.sticker(stickerCall{args: "add 走神", media: []otogi.Media{h.image("https://qq/two", pngBytes(t, face(true)))}})
	look := h.stickerLook(1)
	set := func(id int, look []byte) {
		if err := h.m.store.setStickerLook(context.Background(), id, look); err != nil {
			t.Fatal(err)
		}
	}
	set(1, flipped(look, 1))
	set(2, flipped(look, 2))
	if d, _ := h.lookup(h.lookedAt("as near", look)); d.Sticker != 1 {
		t.Errorf("1 bit from each: sticker %d, want 1", d.Sticker)
	}
	set(2, look)
	if d, _ := h.lookup(h.lookedAt("nearer two", flipped(look, 4))); d.Sticker != 2 {
		t.Errorf("2 bits from sticker 1, 1 from sticker 2: sticker %d, want 2", d.Sticker)
	}
}

// A sticker with a transparent background, its edge half transparent, is
// known in a copy flattened on white.
func TestLookIsOnWhite(t *testing.T) {
	const w, h = 120, 100
	sticker := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			c := color.NRGBA{uint8(40 + 160*x/w), 60, uint8(200 - 100*y/h), 255}
			switch r := (x-w/2)*(x-w/2) + (y-h/2)*(y-h/2); {
			case r < h*h/9:
				sticker.Set(x, y, c)
			case r < h*h/6:
				c.A = 128
				sticker.Set(x, y, c)
			}
		}
	}
	flat := image.NewRGBA(sticker.Bounds())
	draw.Draw(flat, flat.Bounds(), image.White, image.Point{}, draw.Src)
	draw.Draw(flat, flat.Bounds(), sticker, image.Point{}, draw.Over)
	if d, alike := lookDistance(lookFor(t, pngBytes(t, sticker)), lookFor(t, pngBytes(t, flat))); !alike || d > defaultStickerDistance {
		t.Fatalf("%d bits, alike %v; want the copy on white known", d, alike)
	}
}
