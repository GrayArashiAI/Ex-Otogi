package chat

import (
	"context"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/TundraWork/Ex-Otogi/pkg/decision"
	"github.com/TundraWork/Ex-Otogi/pkg/llm"
	mediasvc "github.com/TundraWork/Ex-Otogi/pkg/media"
	"github.com/TundraWork/Ex-Otogi/pkg/otogi"
)

// describer is a fake media service: it keeps descriptions by the media's
// locator, and Describe fails with err, or waits for its context to end
// when block is set, for media it has none of.
type describer struct {
	mu    sync.Mutex
	kept  map[string]mediasvc.Description
	err   error
	block bool
	asked []string
	// late, when set, is described at lateAt: Describe waits for it until
	// then, or until its context ends.
	late   map[string]mediasvc.Description
	lateAt time.Time
	// originals names the media whose originals the module keeps, which
	// Examine takes without bytes; examineErr fails Examine, and
	// originalData, when set, is what Original gives back. Each call is kept
	// in examined.
	originals    map[string]bool
	originalErr  error // fails Original with it, kept or not
	examineErr   error
	originalData []byte
	examined     []examineCall
}

// examineCall is a call to the fake Examine: the media's name, whether it
// came with its bytes, and the question.
type examineCall struct {
	name     string
	inline   bool
	question string
}

// Examine answers "<name>: <question>" about media with its bytes (named by
// them, as the harness fetches "bytes of <name>"), or about media whose
// original is kept.
func (d *describer) Examine(_ context.Context, _ otogi.Destination, md otogi.Media, question string) (string, error) {
	d.mu.Lock()
	inline := md.Source.Kind == otogi.MediaSourceInline
	name := string(md.Source.Locator.Data)
	if inline {
		name = strings.TrimPrefix(string(md.Source.Inline), "bytes of ")
	}
	d.examined = append(d.examined, examineCall{name: name, inline: inline, question: question})
	kept, err := d.originals[name], d.examineErr
	d.mu.Unlock()
	switch {
	case !inline && !kept:
		return "", mediasvc.ErrNotKept
	case err != nil:
		return "", err
	}
	return name + ": " + question, nil
}

// Original gives back media whose original is kept, as "kept bytes of
// <name>"; the rest is not kept.
func (d *describer) Original(_ context.Context, _ otogi.Destination, md otogi.Media) (otogi.Media, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.originalErr != nil {
		return otogi.Media{}, d.originalErr
	}
	name := string(md.Source.Locator.Data)
	if !d.originals[name] {
		return otogi.Media{}, mediasvc.ErrNotKept
	}
	data := []byte("kept bytes of " + name)
	if d.originalData != nil {
		data = d.originalData
	}
	md.Source = otogi.MediaSource{Kind: otogi.MediaSourceInline, Inline: data}
	return md, nil
}

// Describe fails at once when ctx has ended, kept description or not: the
// media module looks the description up first, and that fails.
func (d *describer) Describe(ctx context.Context, _ otogi.Destination, md otogi.Media) (mediasvc.Description, error) {
	if err := ctx.Err(); err != nil {
		return mediasvc.Description{}, err
	}
	d.mu.Lock()
	name := string(md.Source.Locator.Data)
	d.asked = append(d.asked, name)
	desc, ok := d.kept[name]
	block, err := d.block, d.err
	late, isLate := d.late[name]
	d.mu.Unlock()
	switch {
	case ok:
		return desc, nil
	case isLate:
		timer := time.NewTimer(time.Until(d.lateAt))
		defer timer.Stop()
		select {
		case <-timer.C:
			return late, nil
		case <-ctx.Done():
			return mediasvc.Description{}, ctx.Err()
		}
	case block:
		<-ctx.Done()
		return mediasvc.Description{}, ctx.Err()
	}
	return mediasvc.Description{}, err
}

// Lookup fails once ctx has ended, as the media module's store does.
func (d *describer) Lookup(ctx context.Context, _ otogi.Destination, md otogi.Media) (mediasvc.Description, bool, error) {
	if err := ctx.Err(); err != nil {
		return mediasvc.Description{}, false, err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	desc, ok := d.kept[string(md.Source.Locator.Data)]
	return desc, ok, nil
}

var cat = mediasvc.Description{Kind: mediasvc.KindSticker, Summary: "a cat eating watermelon, content"}

func newDescriber() *describer {
	return &describer{kept: map[string]mediasvc.Description{"cat": cat}, err: mediasvc.ErrNotAllowed}
}

// photo is an image part named name, which the fake describer keys on.
func photo(name string) otogi.Part {
	return otogi.Part{ID: otogi.PartID(name), Kind: otogi.PartMedia, Media: &otogi.Media{Role: otogi.MediaImage,
		Source: otogi.MediaSource{Kind: otogi.MediaSourceOpaque, Locator: otogi.ProviderLocator{Data: []byte(name)}}}}
}

// withParts makes a message of text, if any, and parts.
func withParts(text string, parts ...otogi.Part) func(*otogi.Event) {
	return func(e *otogi.Event) {
		var msg otogi.Message
		if text != "" {
			msg = otogi.TextMessage(text)
		}
		for _, p := range parts {
			msg = llm.Join(msg, otogi.Message{Roots: []otogi.PartID{p.ID}, Parts: []otogi.Part{p}})
		}
		e.Message = msg
	}
}

func mediaProfile(asText bool) ProfileConfig {
	return ProfileConfig{Name: "otogi", Keywords: []string{"otogi"}, Provider: "otogi", Model: "m", Media: &MediaConfig{AsText: asText}}
}

// mediaParts counts the media parts the model got in the request's last turn.
func mediaParts(req llm.Request) int {
	n := 0
	for _, p := range req.Turns[len(req.Turns)-1].Content.Parts {
		if p.Kind == otogi.PartMedia {
			n++
		}
	}
	return n
}

func TestDescriptionsInTheTranscript(t *testing.T) {
	h := newHarnessWith(t, map[string]any{mediasvc.Service: newDescriber()}, mediaProfile(false))
	h.mustHandle(h.message("Bob", "", withParts("", photo("cat"))))
	h.mustHandle(h.message("Bob", "", withParts("and this", photo("dog"))))
	h.mustHandle(h.message("Alice", "otogi, what are these?", replyingTo("m1")))

	req := h.llm["otogi"].requests[0]
	// The picture replied to, which the recent chat shows, is described like
	// any line, and given as itself once, right after its element.
	want := "<chat>\n" +
		`<msg id="1" time="` + at(1) + `" from="Bob"><photo kind="sticker">a cat eating watermelon, content</photo>{bytes of cat}</msg>` + "\n" +
		`<msg id="2" time="` + at(2) + `" from="Bob">and this <photo/></msg>` + "\n</chat>\n<answer>\n" +
		`<msg id="3" time="` + at(3) + `" from="Alice" reply_to="1">otogi, what are these?</msg>` + "\n</answer>"
	if got := shapeNoIDs(req); got != want || mediaParts(req) != 1 {
		t.Fatalf("%d media parts; request:\n%s\nwant:\n%s", mediaParts(req), got, want)
	}

	// With as_text it is the description.
	h = newHarnessWith(t, map[string]any{mediasvc.Service: newDescriber()}, mediaProfile(true))
	h.mustHandle(h.message("Bob", "", withParts("", photo("cat"))))
	h.mustHandle(h.message("Alice", "otogi, what is this?", replyingTo("m1")))
	req = h.llm["otogi"].requests[0]
	if want := `from="Bob"><photo kind="sticker">a cat eating watermelon, content</photo></msg>`; mediaParts(req) != 0 || !strings.Contains(lastUserTextNoIDs(req), want) {
		t.Fatalf("as_text: %d media parts, want %q:\n%s", mediaParts(req), want, lastUserTextNoIDs(req))
	}
}

// Without as_text, a reply to a picture the request does not show has it
// given as itself, in the quote.
func TestQuotedPictureIsGivenAsItself(t *testing.T) {
	p := mediaProfile(false)
	p.Context = ptr(1)
	h := newHarnessWith(t, map[string]any{mediasvc.Service: newDescriber()}, p)
	h.mustHandle(h.message("Bob", "", withParts("", photo("cat"))))
	h.mustHandle(h.message("Bob", "so"))
	h.mustHandle(h.message("Alice", "otogi, what is this?", replyingTo("m1")))
	req := h.llm["otogi"].requests[0]
	if n := mediaParts(req); n != 1 || !strings.Contains(lastUserTextNoIDs(req), `from="Bob"><photo></photo></quote>otogi, what is this?`) {
		t.Fatalf("%d media parts, want the quoted picture:\n%s", n, lastUserTextNoIDs(req))
	}
}

// A kept sticker reads as its number in the recent messages, so the agent
// can send it back.
func TestKeptStickerInTheChat(t *testing.T) {
	d := newDescriber()
	d.kept["eku"] = mediasvc.Description{Kind: mediasvc.KindMeme, Summary: "Eku喵喵叫", Sticker: 3}
	h := newHarnessWith(t, map[string]any{mediasvc.Service: d}, mediaProfile(false))
	h.mustHandle(h.message("Bob", "", withParts("", photo("eku"))))
	h.mustHandle(h.message("Alice", "otogi, what is that?"))
	if text := lastUserTextNoIDs(h.llm["otogi"].requests[0]); !strings.Contains(text, `from="Bob"><sticker number="3">Eku喵喵叫</sticker></msg>`) {
		t.Fatalf("request:\n%s", text)
	}
}

// A kept sticker is a sticker whatever role it arrived with, and its text
// comes after its summary.
func TestKeptStickerWithTextInTheChat(t *testing.T) {
	d := newDescriber()
	d.kept["eku"] = mediasvc.Description{Kind: mediasvc.KindMeme, Summary: "summary", Text: "喵喵叫", Sticker: 3}
	h := newHarnessWith(t, map[string]any{mediasvc.Service: d}, mediaProfile(false))
	h.mustHandle(h.message("Bob", "", withParts("", photo("eku")))) // photo is an image
	h.mustHandle(h.message("Alice", "otogi, what is that?"))
	if text := lastUserTextNoIDs(h.llm["otogi"].requests[0]); !strings.Contains(text, `from="Bob"><sticker number="3">summary<text>喵喵叫</text></sticker></msg>`) {
		t.Fatalf("request:\n%s", text)
	}
}

func TestWithoutMediaNoDescriptions(t *testing.T) {
	d := newDescriber()
	h := newHarnessWith(t, map[string]any{mediasvc.Service: d}, ProfileConfig{Name: "otogi", Keywords: []string{"otogi"}, Provider: "otogi", Model: "m"})
	h.mustHandle(h.message("Bob", "", withParts("", photo("cat"))))
	h.mustHandle(h.message("Alice", "otogi, what is that?"))
	if text := lastUserTextNoIDs(h.llm["otogi"].requests[0]); !strings.Contains(text, `from="Bob"><photo/></msg>`) {
		t.Fatalf("an agent without media read a description:\n%s", text)
	}
	if len(d.asked) != 0 {
		t.Fatalf("the media service was asked about %v", d.asked)
	}
	if req := h.m.Descriptor().Requires; len(req) != 0 {
		t.Fatalf("requires %v", req)
	}
}

func TestAsText(t *testing.T) {
	h := newHarnessWith(t, map[string]any{mediasvc.Service: newDescriber()}, mediaProfile(true))
	if req := h.m.Descriptor().Requires; strings.Join(req, ",") != mediasvc.Service+","+mediasvc.StickersService {
		t.Fatalf("requires %v, want the media services", req)
	}
	h.mustHandle(h.message("Alice", "", withParts("otogi, what is this?", photo("cat"))))
	req := h.llm["otogi"].requests[0]
	if mediaParts(req) != 0 || !strings.Contains(lastUserTextNoIDs(req), `<photo kind="sticker">a cat eating watermelon, content</photo>`) {
		t.Fatalf("as_text sent %d media parts:\n%s", mediaParts(req), lastUserTextNoIDs(req))
	}

	h.mustHandle(h.message("Alice", "", withParts("otogi, and this?", photo("dog"))))
	req = h.llm["otogi"].requests[1]
	if mediaParts(req) != 0 || !strings.Contains(lastUserTextNoIDs(req), "and this?\n\n<photo/>") {
		t.Fatalf("undescribed media under as_text: %d media parts:\n%s", mediaParts(req), lastUserTextNoIDs(req))
	}
	var skipped map[string]any
	for _, r := range h.host.records {
		if r.Kind == "chat.media_skipped" {
			skipped = r.Payload.(map[string]any)
		}
	}
	if skipped["reason"] != "not described" || !strings.Contains(skipped["error"].(string), "describe list") {
		t.Fatalf("chat.media_skipped = %v", skipped)
	}
}

// The quoted message's media is only looked up: the media module never comes
// back to an older message's media, so waiting for it would only run out.
func TestAsTextQuoteDoesNotWait(t *testing.T) {
	d := newDescriber()
	d.block = true
	p := mediaProfile(true)
	p.Context = ptr(1)
	h := newHarnessWith(t, map[string]any{mediasvc.Service: d}, p)
	h.mustHandle(h.message("Bob", "", withParts("", photo("dog"))))
	h.mustHandle(h.message("Bob", "", withParts("", photo("cat"))))
	h.mustHandle(h.message("Bob", "so"))
	d.asked = nil

	start := time.Now()
	h.mustHandle(h.message("Alice", "otogi, what is this?", replyingTo("m1")))
	h.mustHandle(h.message("Alice", "otogi, and this?", replyingTo("m2")))
	if took := time.Since(start); took > time.Duration(h.m.cfg.DescribeWait.Judge)/2 {
		t.Fatalf("replies quoting older media took %v", took)
	}
	if len(d.asked) != 0 {
		t.Fatalf("waited on quoted media %v", d.asked)
	}
	first, second := h.llm["otogi"].requests[0], h.llm["otogi"].requests[1]
	if mediaParts(first) != 0 || !strings.Contains(lastUserTextNoIDs(first), `from="Bob"><photo/></quote>otogi, what is this?`) {
		t.Fatalf("an undescribed quoted picture: %d media parts:\n%q", mediaParts(first), lastUserTextNoIDs(first))
	}
	if !strings.Contains(lastUserTextNoIDs(second), `from="Bob"><photo kind="sticker">a cat eating watermelon, content</photo></quote>`) {
		t.Fatalf("a described quoted picture:\n%s", lastUserTextNoIDs(second))
	}
	var skipped map[string]any
	for _, r := range h.host.records {
		if r.Kind == "chat.media_skipped" {
			skipped = r.Payload.(map[string]any)
		}
	}
	if skipped["reason"] != "not described" || skipped["error"] != errNotKept.Error() {
		t.Fatalf("chat.media_skipped = %v", skipped)
	}
}

// The same holds when the quoted message is in the recent chat: only looked
// up, and read as its description, with no quote.
func TestAsTextRepliedToInTheChatDoesNotWait(t *testing.T) {
	d := newDescriber()
	d.block = true
	h := newHarnessWith(t, map[string]any{mediasvc.Service: d}, mediaProfile(true))
	h.mustHandle(h.message("Bob", "", withParts("", photo("dog"))))
	h.mustHandle(h.message("Bob", "", withParts("", photo("cat"))))
	d.asked = nil

	start := time.Now()
	h.mustHandle(h.message("Alice", "otogi, what is this?", replyingTo("m1")))
	h.mustHandle(h.message("Alice", "otogi, and this?", replyingTo("m2")))
	if took := time.Since(start); took > time.Duration(h.m.cfg.DescribeWait.Judge)/2 {
		t.Fatalf("replies to recent media took %v", took)
	}
	if len(d.asked) != 0 {
		t.Fatalf("waited on the replied-to media %v", d.asked)
	}
	first, second := h.llm["otogi"].requests[0], h.llm["otogi"].requests[1]
	if want := `<msg id="1" time="` + at(1) + `" from="Bob"><photo/></msg>`; mediaParts(first) != 0 || !strings.Contains(lastUserTextNoIDs(first), want) || strings.Contains(lastUserTextNoIDs(first), "<quote") {
		t.Fatalf("an undescribed picture replied to: %d media parts, want %q and no quote:\n%s", mediaParts(first), want, lastUserTextNoIDs(first))
	}
	if want := `<msg id="2" time="` + at(2) + `" from="Bob"><photo kind="sticker">a cat eating watermelon, content</photo></msg>`; mediaParts(second) != 0 || !strings.Contains(lastUserTextNoIDs(second), want) {
		t.Fatalf("a described picture replied to: %d media parts, want %q:\n%s", mediaParts(second), want, lastUserTextNoIDs(second))
	}
}

// The media of one message wait for their descriptions until one deadline
// together, not each in turn.
func TestOneWaitPerMessage(t *testing.T) {
	d := newDescriber()
	d.block = true
	h := newHarnessWith(t, map[string]any{mediasvc.Service: d}, mediaProfile(true))
	e := h.message("Alice", "", withParts("otogi, look", photo("a"), photo("b"), photo("c")))
	const wait = 100 * time.Millisecond
	start := time.Now()
	x, _ := h.m.userContent(context.Background(), e, invocation{h: h}, h.m.byName["otogi"], true, start.Add(wait))
	took := time.Since(start)
	if took < wait || took > 2*wait {
		t.Fatalf("three pieces of media waited %v, want about %v in all", took, wait)
	}
	if text := x.body.PlainText(); strings.Count(noIDs(text), "<photo/>") != 3 {
		t.Fatalf("content %q", text)
	}
}

// A description kept already is used when the reply comes after its
// deadline, as a batch waiting for its senders to finish can.
func TestKeptDescriptionPastTheDeadline(t *testing.T) {
	d := newDescriber()
	h := newHarnessWith(t, map[string]any{mediasvc.Service: d}, mediaProfile(true))
	e := h.message("Alice", "", withParts("otogi, look", photo("cat"), photo("dog")))
	x, _ := h.m.userContent(context.Background(), e, invocation{h: h}, h.m.byName["otogi"], true, time.Now().Add(-time.Second))
	text := noIDs(x.body.PlainText())
	if !strings.Contains(text, `<photo kind="sticker">a cat eating watermelon, content</photo>`) || !strings.Contains(text, "<photo/>") {
		t.Fatalf("content %q, want the kept description and the other picture by its kind", text)
	}
}

func TestJudgmentSeesDescriptions(t *testing.T) {
	media := newDescriber()
	dec := &decider{scores: map[string]float64{"a1": 0.1}}
	p := judgedProfile("luna", 0.7)
	p.Media = &MediaConfig{}
	h := newHarnessWith(t, map[string]any{decision.Service: dec, mediasvc.Service: media}, p)
	h.mustHandle(h.message("Bob", "", withParts("", photo("cat"))))

	state := dec.requests[0].State.(judgeState)
	if got := state.History[len(state.History)-1].Text; got != "[sticker: a cat eating watermelon, content]" {
		t.Fatalf("the judgment saw %q", got)
	}
	if len(media.asked) != 0 {
		t.Fatalf("the judgment waited on %v, which were kept already", media.asked)
	}
}

func TestJudgmentWithoutMedia(t *testing.T) {
	media := newDescriber()
	dec := &decider{scores: map[string]float64{"a1": 0.1}}
	h := newHarnessWith(t, map[string]any{decision.Service: dec, mediasvc.Service: media}, judgedProfile("luna", 0.7))
	h.mustHandle(h.message("Bob", "", withParts("", photo("cat"))))
	if got := dec.requests[0].State.(judgeState).History[0].Text; got != "[photo]" || len(media.asked) != 0 {
		t.Fatalf("the judgment saw %q and asked %v", got, media.asked)
	}
}

func TestDescriptionText(t *testing.T) {
	long := strings.Repeat("字", 301)
	for _, c := range []struct {
		md    otogi.Media
		d     mediasvc.Description
		limit int
		want  string
	}{
		{d: cat, limit: 300, want: "[sticker: a cat eating watermelon, content]"},
		{d: mediasvc.Description{Kind: mediasvc.KindScreenshot, Summary: "a post", Text: "line one\nline  two"}, limit: 300, want: `[screenshot: a post Text: "line one line two"]`},
		{d: mediasvc.Description{Kind: mediasvc.KindScreenshot, Summary: "a post", Text: "line one\nline  two"}, want: "[screenshot: a post Text: \"line one\nline  two\"]"},
		{d: mediasvc.Description{Kind: mediasvc.KindMeme, Summary: "s", Text: long}, limit: 300, want: `[meme: s Text: "` + strings.Repeat("字", 300) + `…"]`},
		{md: otogi.Media{Duration: 72 * time.Second}, d: mediasvc.Description{Kind: mediasvc.KindVideo, Summary: "a song", Text: "la la"}, limit: 300, want: `[video 1:12: a song Said: "la la"]`},
		{d: mediasvc.Description{Kind: mediasvc.KindVideo, Summary: "a song"}, want: "[video: a song]"},
		// A kept sticker reads as its number, whatever its kind.
		{d: mediasvc.Description{Kind: mediasvc.KindMeme, Summary: "Eku喵喵叫", Sticker: 3}, limit: 300, want: "[sticker 3: Eku喵喵叫]"},
		{d: mediasvc.Description{Kind: mediasvc.KindScreenshot, Summary: "s", Text: "哈哈", Sticker: 3}, limit: 300, want: `[sticker 3: s Text: "哈哈"]`},
	} {
		if got := descriptionText(c.md, c.d, c.limit); got != c.want {
			t.Errorf("descriptionText = %q, want %q", got, c.want)
		}
	}
}

// A message waits for its media's descriptions until describe_wait.judge
// before it is judged, and until describe_wait.reply, both from its
// arrival, before the agent answers it, alone or in a batch: a picture
// described in between is judged unseen and answered seen.
func TestJudgmentAndReplyWaitUntilTheirOwnDeadlines(t *testing.T) {
	for _, batched := range []bool{false, true} {
		t.Run(map[bool]string{false: "alone", true: "batch"}[batched], func(t *testing.T) { judgedThenAnswered(t, batched) })
	}
}

func judgedThenAnswered(t *testing.T, batched bool) {
	synctest.Test(t, func(t *testing.T) {
		d := newDescriber()
		var judgedAt time.Time
		judge := &decider{scores: map[string]float64{"a1": 0.9}, answer: finished(), before: func(decision.Request) {
			if judgedAt.IsZero() {
				judgedAt = time.Now()
			}
		}}
		p := mediaProfile(true)
		p.Judge = &JudgeConfig{Wake: &WakeConfig{}}
		if batched {
			p.Judge.Wait = &WaitConfig{}
		}
		h := newHarnessWith(t, map[string]any{mediasvc.Service: d, decision.Service: judge}, p)
		start := time.Now()
		d.late = map[string]mediasvc.Description{"chart": {Kind: mediasvc.KindScreenshot, Summary: "a chart of sales by month"}}
		d.lateAt = start.Add(20 * time.Second)
		h.mustHandle(h.message("Alice", "", withParts("what do you make of this", photo("chart"))))
		if took := time.Since(start); took != 20*time.Second {
			t.Fatalf("answered after %v, want the 20s the description took", took)
		}
		if waited := judgedAt.Sub(start); waited != 15*time.Second {
			t.Fatalf("judged after %v, want describe_wait.judge's 15s", waited)
		}
		history := judge.requests[0].State.(judgeState).History
		if judged := history[len(history)-1].Text; strings.Contains(judged, "sales") {
			t.Fatalf("judged with the description %q, which came after 15s", judged)
		}
		if got := lastUserText(h.llm["otogi"].requests[0]); !strings.Contains(got, "a chart of sales by month") {
			t.Fatalf("answered without the description:\n%s", got)
		}
	})
}

// The recent chat keeps described_text characters of a picture's text:
// 1000 unless set.
func TestDescribedTextInTheRecentChat(t *testing.T) {
	text := strings.Repeat("字", 1200)
	for _, c := range []struct{ set, kept int }{{0, 1000}, {50, 50}} {
		d := newDescriber()
		d.kept["shot"] = mediasvc.Description{Kind: mediasvc.KindScreenshot, Summary: "a long post", Text: text}
		h := newHarnessConfig(t, map[string]any{mediasvc.Service: d}, Config{DescribedText: c.set, Profiles: []ProfileConfig{mediaProfile(false)}})
		h.mustHandle(h.message("Bob", "", withParts("", photo("shot"))))
		h.mustHandle(h.message("Alice", "otogi what did it say"))
		want := `<photo kind="screenshot">a long post<text>` + strings.Repeat("字", c.kept) + `…</text></photo>`
		if got := lastUserTextNoIDs(h.llm["otogi"].requests[0]); !strings.Contains(got, want) || strings.Contains(got, strings.Repeat("字", c.kept+1)) {
			t.Errorf("described_text %d: the recent chat reads %d characters of it, want %d", c.set, strings.Count(got, "字"), c.kept)
		}
	}
}

// voice is a voice message part named name, which the fake describer keys
// on, with the platform's transcript, if any.
func voice(name, transcript string) otogi.Part {
	return otogi.Part{ID: otogi.PartID(name), Kind: otogi.PartMedia, Media: &otogi.Media{Role: otogi.MediaVoice, MediaType: "audio/silk", Transcript: transcript,
		Source: otogi.MediaSource{Kind: otogi.MediaSourceOpaque, Locator: otogi.ProviderLocator{Data: []byte(name)}}}}
}

// A voice message the platform transcribed reads as its transcript, in the
// recent chat (cut to described_text) and in the message answered, with
// as_text or without, and is neither waited on nor fetched; one without a
// transcript is [voice], as before.
func TestVoiceTranscript(t *testing.T) {
	for _, asText := range []bool{true, false} {
		d := newDescriber()
		h := newHarnessConfig(t, map[string]any{mediasvc.Service: d}, Config{DescribedText: 6, Profiles: []ProfileConfig{mediaProfile(asText)}})
		h.mustHandle(h.message("Bob", "", withParts("", voice("v1", "今天去打 VRChat 吗"))))
		h.mustHandle(h.message("Bob", "", withParts("", voice("v2", ""))))
		h.mustHandle(h.message("Alice", "", withParts("otogi", voice("v3", "这是什么意思"))))
		req := h.llm["otogi"].requests[0]
		text := lastUserTextNoIDs(req)
		for _, want := range []string{`from="Bob"><voice><said>今天去打 V…</said></voice>`, `from="Bob"><voice/>`, "otogi\n\n<voice><said>这是什么意思</said></voice>"} {
			if !strings.Contains(text, want) {
				t.Errorf("as_text %v: request lacks %q:\n%s", asText, want, text)
			}
		}
		if n := mediaParts(req); n != 0 {
			t.Errorf("as_text %v: %d media parts, want the transcript alone", asText, n)
		}
		if slices.Contains(d.asked, "v3") || slices.Contains(d.asked, "v1") {
			t.Errorf("as_text %v: waited on a transcribed voice message: %v", asText, d.asked)
		}
		for _, r := range h.host.records {
			if r.Kind == "chat.media_skipped" {
				t.Errorf("as_text %v: chat.media_skipped %v", asText, r.Payload)
			}
		}
	}
}

// The judgment reads a transcribed voice message as its transcript, whether
// or not the agent reads descriptions, and does not wait for a description
// of it.
func TestJudgmentSeesTranscripts(t *testing.T) {
	for _, described := range []bool{false, true} {
		dec := &decider{scores: map[string]float64{"a1": 0.1}}
		media := newDescriber()
		p := judgedProfile("luna", 0.7)
		if described {
			p.Media = &MediaConfig{}
		}
		h := newHarnessWith(t, map[string]any{decision.Service: dec, mediasvc.Service: media}, p)
		h.mustHandle(h.message("Bob", "", withParts("", voice("v1", "有人在吗"))))
		state := dec.requests[0].State.(judgeState)
		if got := state.History[len(state.History)-1].Text; got != `[voice: Said: "有人在吗"]` {
			t.Fatalf("described %v: the judgment saw %q", described, got)
		}
		if len(media.asked) != 0 {
			t.Fatalf("described %v: the judgment waited on %v", described, media.asked)
		}
	}
}

// shape is the request's last turn as the model reads it: its text, with each
// media part as {bytes}, so where a picture sits among the words shows.
// noIDs is text with the id attributes of its media left out, for tests of
// what the media read as, not how they are named.
func noIDs(text string) string { return mediaIDAttr.ReplaceAllString(text, "") }

var mediaIDAttr = regexp.MustCompile(` id="[0-9a-f]{6}"`)

func lastUserTextNoIDs(req llm.Request) string { return noIDs(lastUserText(req)) }

func shapeNoIDs(req llm.Request) string { return noIDs(shape(req)) }

func shape(req llm.Request) string {
	var b strings.Builder
	for _, p := range req.Turns[len(req.Turns)-1].Content.Parts {
		switch p.Kind {
		case otogi.PartMedia:
			b.WriteString("{" + string(p.Media.Source.Inline) + "}")
		case otogi.PartText:
			b.WriteString(p.Text)
		}
	}
	return b.String()
}

// A reply to a described picture the recent chat shows: the line keeps the
// description, and the ID for an agent that can use it, and the picture
// follows its element once, as itself. A kept sticker keeps its number.
func TestRepliedToDescribedPicture(t *testing.T) {
	d := newDescriber()
	d.kept["cat"] = mediasvc.Description{Kind: mediasvc.KindPhoto, Summary: "a cat"}
	d.kept["eku"] = mediasvc.Description{Kind: mediasvc.KindMeme, Summary: "Eku喵喵叫", Sticker: 3}
	tail := "\n" + `<msg id="2" time="` + at(2) + `" from="Bob">so</msg>` + "\n</chat>\n<answer>\n" +
		`<msg id="3" time="` + at(3) + `" from="Alice" reply_to="1">otogi, what is this?</msg>` + "\n</answer>"
	id := mediaIDOf("m1", 0)
	line := func(body string) string {
		return "<chat>\n" + `<msg id="1" time="` + at(1) + `" from="Bob">` + body + "</msg>" + tail
	}
	for _, c := range []struct {
		name    string
		profile ProfileConfig
		pic     string
		want    string
	}{
		{"examine", seeing(examiner("otogi")), "cat", line(`<photo id="` + id + `">a cat</photo>{bytes of cat}`)},
		{"resend", seeing(resenderProfile("otogi")), "cat", line(`<photo id="` + id + `">a cat</photo>{bytes of cat}`)},
		{"no tools", mediaProfile(false), "cat", line(`<photo id="` + id + `">a cat</photo>{bytes of cat}`)},
		{"kept sticker", seeing(examiner("otogi")), "eku", line(`<sticker number="3" id="` + id + `">Eku喵喵叫</sticker>{bytes of eku}`)},
	} {
		h := newHarnessWith(t, map[string]any{mediasvc.Service: d, mediasvc.StickersService: newStickerBox()}, c.profile)
		h.mustHandle(h.message("Bob", "", withParts("", photo(c.pic))))
		h.mustHandle(h.message("Bob", "so"))
		h.mustHandle(h.message("Alice", "otogi, what is this?", replyingTo("m1")))
		req := h.llm["otogi"].requests[0]
		if got := shape(req); got != c.want || mediaParts(req) != 1 {
			t.Errorf("%s: %d media parts; request:\n%s\nwant:\n%s", c.name, mediaParts(req), got, c.want)
		}
	}
}

// A replied-to picture that cannot be given has one element, with its
// description and why, and no picture.
func TestRepliedToPictureNotGiven(t *testing.T) {
	big := photo("cat")
	big.Media.ByteSize = 1 << 40
	for _, c := range []struct {
		name     string
		pic      otogi.Part
		fetchErr error
		note     string
	}{
		{"fetch fails", photo("cat"), context.Canceled, "could not be loaded"},
		{"too large", big, nil, "too large to show"},
	} {
		d := newDescriber()
		d.kept["cat"] = mediasvc.Description{Kind: mediasvc.KindPhoto, Summary: "a cat"}
		h := newHarnessWith(t, map[string]any{mediasvc.Service: d, mediasvc.StickersService: newStickerBox()}, seeing(examiner("otogi")))
		h.fetchErr = c.fetchErr
		h.mustHandle(h.message("Bob", "", withParts("", c.pic)))
		h.mustHandle(h.message("Alice", "otogi, what is this?", replyingTo("m1")))
		req := h.llm["otogi"].requests[0]
		want := "<chat>\n" + `<msg id="1" time="` + at(1) + `" from="Bob"><photo id="` + mediaIDOf("m1", 0) + `" note="` + c.note + `">a cat</photo></msg>` + "\n</chat>\n<answer>\n" +
			`<msg id="2" time="` + at(2) + `" from="Alice" reply_to="1">otogi, what is this?</msg>` + "\n</answer>"
		if got := shape(req); got != want || mediaParts(req) != 0 {
			t.Errorf("%s: %d media parts; request:\n%s\nwant:\n%s", c.name, mediaParts(req), got, want)
		}
	}
}

func seeing(p ProfileConfig) ProfileConfig {
	p.Media.AsText = false
	return p
}

func TestMediaIDOf(t *testing.T) {
	t.Parallel()
	id := mediaIDOf("m1", 0)
	if !regexp.MustCompile(`^[0-9a-f]{6}$`).MatchString(id) {
		t.Fatalf("id %q is not six hex digits", id)
	}
	if mediaIDOf("m1", 0) != id {
		t.Errorf("the same message and place gave two IDs")
	}
	if mediaIDOf("m1", 1) == id || mediaIDOf("m2", 0) == id {
		t.Errorf("another place or message gave the same ID %q", id)
	}
}

// The IDs a reply is shown for a message's media, wherever it shows the
// message, are the ones find takes back to the media, with no media module
// describing anything.
func TestMediaIDsMatchFind(t *testing.T) {
	for _, c := range []struct {
		name   string
		asText bool
		// quote shows the message as the quote of the one answered, with a
		// recent chat too short to hold it; chat as a line of the recent chat.
		quote, chat bool
	}{
		{name: "answered inline"},
		{name: "answered as text", asText: true},
		{name: "quoted inline", quote: true},
		{name: "quoted as text", asText: true, quote: true},
		{name: "recent chat", chat: true},
	} {
		p := mediaProfile(c.asText)
		p.Context = ptr(1)
		h := newHarnessWith(t, map[string]any{mediasvc.Service: &describer{kept: map[string]mediasvc.Description{}, err: mediasvc.ErrNotAllowed}}, p)
		text := "otogi look"
		if c.quote || c.chat {
			text = "look"
		}
		first := h.message("Alice", text, withParts(text, photo("a"), photo("b")))
		asked := first
		if c.quote || c.chat {
			h.mustHandle(first)
			if c.quote {
				h.mustHandle(h.message("Bob", "so"))
			}
			asked = h.message("Bob", "otogi which?", replyingTo(string(first.SourceID)))
		}
		h.mustHandle(asked)
		turn := lastUserText(h.llm["otogi"].requests[len(h.llm["otogi"].requests)-1])
		look := &looker{m: h.m, a: ask{p: h.m.byName["otogi"], msgs: []otogi.Event{asked}}, inv: invocation{h: h}, until: asked.OccurredAt}
		for i, want := range []string{"a", "b"} {
			id := mediaIDOf(string(first.SourceID), i)
			if !strings.Contains(turn, `<photo id="`+id+`"`) {
				t.Errorf("%s: no photo %s in\n%s", c.name, id, turn)
			}
			md, ok, err := look.find(context.Background(), id)
			if err != nil || !ok || string(md.Source.Locator.Data) != want {
				t.Errorf("%s: find(%s) = %q, %v, %v, want %q", c.name, id, md.Source.Locator.Data, ok, err, want)
			}
		}
	}
}

// A kept sticker shows its number and its ID.
func TestKeptStickerElementHasIDAndNumber(t *testing.T) {
	d := newDescriber()
	d.kept["eku"] = mediasvc.Description{Kind: mediasvc.KindMeme, Summary: "Eku喵喵叫", Sticker: 3}
	h := newHarnessWith(t, map[string]any{mediasvc.Service: d}, mediaProfile(false))
	bob := h.message("Bob", "", withParts("", photo("eku")))
	h.mustHandle(bob)
	h.mustHandle(h.message("Alice", "otogi, what is that?"))
	want := `<sticker number="3" id="` + mediaIDOf(string(bob.SourceID), 0) + `">Eku喵喵叫</sticker>`
	if text := lastUserText(h.llm["otogi"].requests[0]); !strings.Contains(text, want) {
		t.Fatalf("no %s in\n%s", want, text)
	}
}
