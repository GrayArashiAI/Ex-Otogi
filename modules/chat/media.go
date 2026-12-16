package chat

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	mediasvc "github.com/TundraWork/Ex-Otogi/pkg/media"
	"github.com/TundraWork/Ex-Otogi/pkg/otogi"
)

// describes reports whether any agent reads the media module's descriptions.
func (m *Module) describes() bool {
	for _, p := range m.profiles {
		if p.Media != nil {
			return true
		}
	}
	return false
}

// examines reports whether any agent has examine_media, which looks at
// kept stickers too.
func (m *Module) examines() bool {
	return slices.ContainsFunc(m.profiles, func(p *profile) bool { return p.examine > 0 })
}

// mediaText is how media reads in the transcript, a quote, and the
// judgment: as the media module described it, its text cut to
// described_text, when described is set and a description is kept, or else
// by its kind. It does not wait.
func (m *Module) mediaText(ctx context.Context, from otogi.Destination, media []otogi.Media, described bool) string {
	words := make([]string, 0, len(media))
	for _, md := range media {
		if t, ok := transcribed(md, m.cfg.DescribedText); ok {
			words = append(words, t)
			continue
		}
		if d, ok := m.keptDescription(ctx, from, md, described); ok {
			words = append(words, descriptionText(md, d, m.cfg.DescribedText))
			continue
		}
		words = append(words, "["+mediaWord(md)+"]")
	}
	return strings.Join(words, " ")
}

// keptDescription is the description the media module kept of md, when
// described is set and there is one; a failed read is logged and reads as none.
func (m *Module) keptDescription(ctx context.Context, from otogi.Destination, md otogi.Media, described bool) (mediasvc.Description, bool) {
	if !described || m.describer == nil {
		return mediasvc.Description{}, false
	}
	d, ok, err := m.describer.Lookup(ctx, from, md)
	if err != nil {
		m.host.Logger().WarnContext(ctx, "chat: reading a media description", "error", err)
	}
	return d, ok
}

// awaitDescriptions waits, until until at most, for the media module to
// describe the media of msg, seen at from, so mediaText finds them.
func (m *Module) awaitDescriptions(ctx context.Context, from otogi.Destination, msg otogi.Message, until time.Time) {
	for _, part := range msg.Parts {
		if part.Media != nil && part.Media.Transcript == "" {
			_, _ = m.awaitDescription(ctx, from, *part.Media, until)
		}
	}
}

// awaitDescription returns the description of md, seen at from: one kept
// already, however late it is asked for, or else the one the media module
// finishes until until at most. A batch waiting for its senders to finish
// can reply after until, when the description has long been kept.
func (m *Module) awaitDescription(ctx context.Context, from otogi.Destination, md otogi.Media, until time.Time) (mediasvc.Description, error) {
	d, ok, err := m.describer.Lookup(ctx, from, md)
	switch {
	case err != nil:
		return mediasvc.Description{}, err
	case ok:
		return d, nil
	}
	ctx, cancel := context.WithDeadline(ctx, until)
	defer cancel()
	return m.describer.Describe(ctx, from, md)
}

// describedPart is media given to the model as its description element, waiting
// until until at most; the media itself is not sent. Without a description,
// it is named by its kind, and why is recorded as chat.media_skipped. The
// element carries id.
func (m *Module) describedPart(ctx context.Context, from otogi.Destination, md otogi.Media, until time.Time, id string) otogi.Message {
	if md.Transcript != "" {
		return otogi.TextMessage(mediaElement(md, nil, 0, id, ""))
	}
	d, err := m.awaitDescription(ctx, from, md, until)
	if err != nil {
		return m.undescribed(ctx, from, md, id, err)
	}
	return otogi.TextMessage(mediaElement(md, &d, 0, id, ""))
}

// keptPart is an older message's media given to the model as its kept
// description, without waiting: the media module describes media as it
// arrives and does not come back to it, so a wait would only run out. Without
// a description, it is named by its kind, and why is recorded. The element
// carries id.
func (m *Module) keptPart(ctx context.Context, from otogi.Destination, md otogi.Media, id string) otogi.Message {
	if md.Transcript != "" {
		return otogi.TextMessage(mediaElement(md, nil, 0, id, ""))
	}
	d, ok, err := m.describer.Lookup(ctx, from, md)
	switch {
	case err != nil:
		return m.undescribed(ctx, from, md, id, err)
	case !ok:
		return m.undescribed(ctx, from, md, id, errNotKept)
	}
	return otogi.TextMessage(mediaElement(md, &d, 0, id, ""))
}

// errNotKept reports quoted media the media module has no description of.
var errNotKept = errors.New("no description kept")

// undescribed gives media as an empty element named by its kind, recording why it went without a
// description as chat.media_skipped.
func (m *Module) undescribed(ctx context.Context, from otogi.Destination, md otogi.Media, id string, err error) otogi.Message {
	m.host.Logger().WarnContext(ctx, "chat: media not described", "media", mediaWord(md), "error", err)
	m.host.Record(ctx, otogi.Record{Kind: "chat.media_skipped", Outcome: "skipped", Payload: map[string]any{
		"reason": "not described", "from": from, "source": md.Source.Kind, "url": md.Source.URL, "locator": md.Source.Locator,
		"bytes": md.ByteSize, "error": err.Error()}})
	return otogi.TextMessage(mediaElement(md, nil, 0, id, ""))
}

// mediaXML is mediaText's XML form: each media of a transcript line as an
// element, joined; with ids, each carries the ID its place in the message
// of source gives it.
func (m *Module) mediaXML(ctx context.Context, from otogi.Destination, source string, media []otogi.Media, described, ids bool, limit int) string {
	elements := make([]string, 0, len(media))
	for i, md := range media {
		id := ""
		if ids {
			id = mediaIDOf(source, i)
		}
		elements = append(elements, m.describedElement(ctx, from, md, described, id, limit, ""))
	}
	return strings.Join(elements, " ")
}

// describedElement is one media of a transcript line as an element, with its
// kept description when described, and note if it has one.
func (m *Module) describedElement(ctx context.Context, from otogi.Destination, md otogi.Media, described bool, id string, limit int, note string) string {
	var d *mediasvc.Description
	if md.Transcript == "" {
		if kept, ok := m.keptDescription(ctx, from, md, described); ok {
			d = &kept
		}
	}
	return mediaElement(md, d, limit, id, note)
}

// mediaIDOf is the ID an agent names a piece of media by: the first six hex
// digits of the SHA-256 of the message's source ID, "/", and the media's place
// among the message's media parts, from 0. Six digits are enough as a reply
// can name only a few dozen pictures: among 100, two share an ID with
// probability about 100²/(2×16⁶), 0.03%, and find then takes the latest.
func mediaIDOf(source string, index int) string {
	sum := sha256.Sum256([]byte(source + "/" + strconv.Itoa(index)))
	return hex.EncodeToString(sum[:3])
}

// mediaElement is media as an element: <photo id="2ce7ad" kind="screenshot">
// summary<text>…</text></photo>, named as mediaWord names it without the
// length, which is an attribute, m:ss. d is nil for media not described,
// id is "" for media no tool can name, and note is "" unless it is too large
// to show or could not be loaded. A kept sticker is <sticker number="3">. A kind is written when it differs
// from the element's name, as the element alone would lose it. Text is cut
// as clip cuts it, to limit.
func mediaElement(md otogi.Media, d *mediasvc.Description, limit int, id, note string) string {
	name := mediaName(md)
	if d != nil && d.Sticker != 0 {
		name = "sticker"
	}
	var attrs, body strings.Builder
	attr := func(k, v string) { attrs.WriteString(" " + k + `="` + xmlAttr.Replace(v) + `"`) }
	child := func(tag, text string) {
		body.WriteString("<" + tag + ">" + xmlText.Replace(clip(text, limit)) + "</" + tag + ">")
	}
	if d != nil && d.Sticker != 0 {
		attr("number", strconv.Itoa(d.Sticker))
	}
	if id != "" {
		attr("id", id)
	}
	switch {
	case md.Transcript != "":
		child("said", md.Transcript)
	case d != nil && d.Sticker != 0:
		body.WriteString(xmlText.Replace(d.Summary))
		if d.Text != "" {
			child("text", d.Text)
		}
	case d != nil:
		if d.Kind != "" && d.Kind != mediasvc.KindOther && string(d.Kind) != name {
			attr("kind", string(d.Kind))
		}
		body.WriteString(xmlText.Replace(d.Summary))
		if d.Text != "" {
			tag := "text"
			if d.Kind == mediasvc.KindVideo {
				tag = "said"
			}
			child(tag, d.Text)
		}
	}
	if md.Duration > 0 {
		attr("length", mmss(md.Duration))
	}
	if note != "" {
		attr("note", note)
	}
	if body.Len() == 0 {
		return "<" + name + attrs.String() + "/>"
	}
	return "<" + name + attrs.String() + ">" + body.String() + "</" + name + ">"
}

// stickerElement is a sticker an agent sent, as what it shows.
func stickerElement(shown string) string {
	return "<sticker>" + xmlText.Replace(shown) + "</sticker>"
}

// descriptionText writes a description in brackets: [sticker: a cat eating
// watermelon], [screenshot: a post Text: "..."], [video 0:12: a song Said:
// "..."]; a kept sticker as its number, [sticker 3: ...], whatever its kind,
// so an agent can send it back. With limit above 0, the text goes on one
// line, cut to limit characters.
func descriptionText(md otogi.Media, d mediasvc.Description, limit int) string {
	head, label := string(d.Kind), "Text"
	switch {
	case d.Sticker != 0:
		head = fmt.Sprintf("sticker %d", d.Sticker)
	case d.Kind == mediasvc.KindVideo:
		label = "Said"
		if md.Duration > 0 {
			head += " " + mmss(md.Duration)
		}
	}
	out := "[" + head + ": " + d.Summary
	if text := d.Text; text != "" {
		out += " " + label + ": \"" + clip(text, limit) + "\""
	}
	return out + "]"
}

// transcribed is media the platform transcribed, as its transcript reads:
// [voice: Said: "..."], cut as descriptionText cuts text; ok is false for
// media without a transcript, which goes on as before.
func transcribed(md otogi.Media, limit int) (string, bool) {
	if md.Transcript == "" {
		return "", false
	}
	return "[" + mediaWord(md) + ": Said: \"" + clip(md.Transcript, limit) + "\"]", true
}

// clip puts text on one line, cut to limit characters, when limit is above
// 0; it is text as it is otherwise.
func clip(text string, limit int) string {
	if limit <= 0 {
		return text
	}
	text = strings.Join(strings.Fields(text), " ")
	if r := []rune(text); len(r) > limit {
		text = string(r[:limit]) + "…"
	}
	return text
}
