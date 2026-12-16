package chat

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"time"

	"github.com/TundraWork/Ex-Otogi/pkg/llm"
	mediasvc "github.com/TundraWork/Ex-Otogi/pkg/media"
	"github.com/TundraWork/Ex-Otogi/pkg/otogi"
)

// examineTool is the function every agent looks again at a piece of media
// with, which the chat shows by the id of its element. It does not end the
// reply: what it sees comes back for the agent to write its reply with.
// An agent that reads the chat as text (media.as_text) is answered by the
// media module's models; any other is handed the media itself, to see with
// its own model.
const examineTool = "examine_media"

// examineTimeout bounds one look, fetching the original and every model
// tried included. On Eku, Gemini Flash-Lite took up to 33 seconds to
// describe a picture, and its two looks took 9.7 and 23.6 seconds.
const examineTimeout = time.Minute

var (
	mediaID       = regexp.MustCompile(`^#?([0-9a-f]{6})$`)
	stickerNumber = regexp.MustCompile(`^sticker ([1-9][0-9]{0,8})$`)
)

// looker is examine_media in one reply: what it needs to find the media an
// ID names among what the reply was shown.
type looker struct {
	m     *Module
	a     ask
	inv   otogi.Invocation
	path  []storedTurn // the thread's earlier turns
	until time.Time    // when the reply started, which the recent chat it was shown runs to
}

// asText reports whether the agent reads media as the media module's text, so
// the media module's models look for it.
func (l *looker) asText() bool { return l.a.p.Media != nil && l.a.p.Media.AsText }

func (l *looker) tool() llm.Tool {
	naming := `Name it by the id in its element, as "2ce7ad"`
	idDoc := `the id of the media's element, six letters and digits such as 2ce7ad`
	if l.m.stickers != nil {
		naming += `, or a kept sticker by its number, as "sticker 3"`
		idDoc += `, or \"sticker N\" for a kept sticker`
	}
	description := `Look again at a picture, animation, or video in this chat, to see what you cannot tell from how the chat shows it: what exactly something is, a detail, a size, small text. ` + naming + `. `
	params := `{"type":"object","properties":{"id":{"type":"string","description":"` + idDoc + `"}`
	required := `["id"]`
	if l.asText() {
		description += "You get back what the media model sees; then write your reply."
		params += `,"question":{"type":"string","description":"what to look for, in full"}`
		required = `["id","question"]`
	} else {
		description += "You get the media itself back; then write your reply."
	}
	return llm.NewTool(llm.Function{
		Name:        examineTool,
		Description: description,
		Parameters:  json.RawMessage(params + `},"required":` + required + `}`),
	}, func(ctx context.Context, _ otogi.Event, args json.RawMessage) (any, error) {
		var in struct {
			ID       string `json:"id"`
			Question string `json:"question"`
		}
		if err := json.Unmarshal(args, &in); err != nil {
			return nil, fmt.Errorf(`want {"id": ...}: %w`, err)
		}
		ctx, cancel := context.WithTimeout(ctx, examineTimeout)
		defer cancel()
		md, err := l.pick(ctx, in.ID)
		if err != nil {
			return nil, err
		}
		if !l.asText() {
			return l.show(ctx, in.ID, md)
		}
		if in.Question == "" {
			return nil, errors.New("the question is empty")
		}
		answer, err := l.examine(ctx, in.ID, md, in.Question)
		if err != nil {
			return nil, err
		}
		return map[string]string{"answer": answer}, nil
	})
}

// pick finds the media id names, telling the model, when it cannot, what to
// do instead. A kept sticker comes as its picture.
func (l *looker) pick(ctx context.Context, id string) (otogi.Media, error) {
	if n := stickerNumber.FindStringSubmatch(id); n != nil {
		number, _ := strconv.Atoi(n[1])
		if l.m.stickers == nil {
			return otogi.Media{}, fmt.Errorf("there is no sticker %d", number)
		}
		md, _, err := l.m.stickers.Picture(ctx, number)
		if errors.Is(err, mediasvc.ErrNoSticker) {
			return otogi.Media{}, fmt.Errorf("there is no sticker %d", number)
		} else if err != nil {
			return otogi.Media{}, lookFailed(err)
		}
		return md, nil
	}
	h := mediaID.FindStringSubmatch(id)
	if h == nil {
		want := fmt.Sprintf(`%q: want the id in the media's element, as "2ce7ad"`, id)
		if l.m.stickers != nil {
			want += `, or "sticker 3"`
		}
		return otogi.Media{}, errors.New(want)
	}
	md, ok, err := l.find(ctx, h[1])
	if err != nil {
		return otogi.Media{}, lookFailed(err)
	}
	if !ok {
		return otogi.Media{}, fmt.Errorf("no media %s in this chat's recent messages", id)
	}
	return md, nil
}

// show gives the agent's own model the media md, as the chat gives it to a
// model that sees: the media module's original when it keeps one, else
// fetched again, while the platform's link to it lasts. Media the platform
// transcribed comes as its transcript.
func (l *looker) show(ctx context.Context, id string, md otogi.Media) (any, error) {
	to := l.a.msgs[0].Destination()
	if md.Transcript == "" && md.Source.Kind != otogi.MediaSourceInline && l.m.describer != nil {
		kept, err := l.m.describer.Original(ctx, to, md)
		switch {
		case err == nil:
			md = kept
		case errors.Is(err, mediasvc.ErrNotKept), errors.Is(err, mediasvc.ErrNotAllowed):
		default:
			return nil, lookFailed(err)
		}
	}
	sh := l.m.loadMedia(ctx, l.inv, to, md)
	switch {
	case sh.part != nil:
		return llm.Shown{Output: map[string]string{"id": id}, Media: []otogi.Media{*sh.part.Parts[0].Media}}, nil
	case sh.note == "":
		return map[string]string{"id": id, "said": md.Transcript}, nil
	case ctx.Err() != nil:
		return nil, lookFailed(ctx.Err())
	case sh.big:
		return nil, fmt.Errorf("it is over %d MB, too large to look at; answer from its description", l.m.cfg.MaxMediaMB)
	}
	return nil, errors.New("its original can no longer be fetched; answer from its description")
}

// examine has the media module's models answer question about md.
func (l *looker) examine(ctx context.Context, id string, md otogi.Media, question string) (string, error) {
	to := l.a.msgs[0].Destination()
	answer, err := l.m.describer.Examine(ctx, to, md, question)
	if errors.Is(err, mediasvc.ErrNotKept) {
		// Not kept by the media module: fetched again, while the platform's
		// link to it lasts.
		data, ferr := l.inv.FetchMedia(ctx, to, md.Source)
		if ferr != nil {
			l.m.host.Logger().WarnContext(ctx, "chat: fetching media to examine", "id", id, "error", ferr)
			if ctx.Err() != nil {
				return "", lookFailed(ctx.Err())
			}
			return "", errors.New("its original can no longer be fetched; answer from its description")
		}
		md.Source, md.ByteSize = otogi.MediaSource{Kind: otogi.MediaSourceInline, Inline: data}, int64(len(data))
		answer, err = l.m.describer.Examine(ctx, to, md, question)
	}
	if err != nil {
		return "", lookFailed(err)
	}
	return answer, nil
}

// lookFailed is what the model is told of a look that failed.
func lookFailed(err error) error {
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return errors.New("looking took too long; answer from its description")
	case errors.Is(err, otogi.ErrUnavailable):
		return errors.New("the media model is unavailable now; answer from its description")
	case errors.Is(err, mediasvc.ErrNotDescribed), errors.Is(err, mediasvc.ErrNotAllowed):
		return errors.New("this media cannot be looked at; answer from its description")
	}
	return fmt.Errorf("%w; answer from its description", err)
}

// find returns the media the reply was shown as id: in the messages it
// answers and what they quote, the recent chat, and the thread's earlier
// turns, which the recent chat leaves out. When two share the ID, the
// latest is taken.
func (l *looker) find(ctx context.Context, id string) (otogi.Media, bool, error) {
	to := l.a.msgs[0].Destination()
	type seen struct {
		at time.Time
		md otogi.Media
		id string
	}
	var all []seen
	add := func(ln line) {
		for i, md := range ln.Media {
			all = append(all, seen{ln.At, md, mediaIDOf(ln.SourceID, i)})
		}
	}
	message := func(source string) error {
		ln, found, err := l.m.store.message(ctx, to, source)
		if found {
			add(ln)
		}
		return err
	}
	until := l.until
	for _, e := range l.a.msgs {
		add(transcriptLine(e))
		if target, ok := replyTarget(e.Message); ok {
			if err := message(string(target.SourceEvent)); err != nil {
				return otogi.Media{}, false, err
			}
		}
		if e.OccurredAt.After(until) {
			until = e.OccurredAt
		}
	}
	lines, err := l.m.store.recent(ctx, to, until.Add(time.Millisecond), l.a.p.context+len(l.path)+len(l.a.msgs))
	if err != nil {
		return otogi.Media{}, false, err
	}
	for _, ln := range lines {
		add(ln)
	}
	for _, t := range l.path {
		if t.SourceID != "" {
			if err := message(t.SourceID); err != nil {
				return otogi.Media{}, false, err
			}
		}
	}
	slices.SortStableFunc(all, func(a, b seen) int { return b.at.Compare(a.at) })
	for _, s := range all {
		if s.id == id {
			return s.md, true, nil
		}
	}
	return otogi.Media{}, false, nil
}
