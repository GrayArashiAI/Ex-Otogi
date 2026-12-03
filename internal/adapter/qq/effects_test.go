package qq

import (
	"bytes"
	"context"
	"crypto/md5"  //nolint:gosec // the fake answers as QQ's storage does
	"crypto/sha1" //nolint:gosec // as QQ asks for
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"io"
	"net"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	qqstore "github.com/TundraWork/Ex-Otogi/internal/adapter/qq/store"
	"github.com/TundraWork/Ex-Otogi/pkg/markdown"
	"github.com/TundraWork/Ex-Otogi/pkg/otogi"
)

// sendServer answers message and file posts, numbering the messages, and
// lets a test script failures by request.
type sendServer struct {
	mu      sync.Mutex
	posts   []map[string]any // bodies of message posts, in order
	streams []map[string]any // bodies of stream chunks, in order
	paths   []string
	library []map[string]any // bodies of media library prepare and complete calls, in order
	put     http.Header      // headers of the last upload to a presigned address
	uploads int
	fail    func(path string, body map[string]any) (status int, response string, ok bool)
	nextID  int
}

func newEffects(t *testing.T) (*effects, *sendServer, *qqstore.Store) {
	t.Helper()
	f := newFakeQQ(t)
	srv := &sendServer{}
	f.handle = func(w http.ResponseWriter, r *http.Request, body string) bool {
		if !strings.HasPrefix(r.URL.Path, "/v2/") && !strings.HasPrefix(r.URL.Path, "/presigned/") {
			return false
		}
		var in map[string]any
		_ = json.Unmarshal([]byte(body), &in)
		srv.mu.Lock()
		defer srv.mu.Unlock()
		srv.paths = append(srv.paths, r.Method+" "+r.URL.Path)
		if srv.fail != nil {
			if status, resp, ok := srv.fail(r.URL.Path, in); ok {
				w.WriteHeader(status)
				_, _ = w.Write([]byte(resp))
				return true
			}
		}
		switch {
		case strings.HasSuffix(r.URL.Path, "/stream_messages"):
			srv.streams = append(srv.streams, in)
			_, _ = w.Write([]byte(`{"id":"st1","timestamp":"2026-11-06T10:00:00+08:00"}`))
		case strings.HasSuffix(r.URL.Path, "/files"):
			_, _ = w.Write([]byte(`{"file_uuid":"u","file_info":"INFO","ttl":3600}`))
		case r.URL.Path == "/v2/media-images/prepare":
			srv.library = append(srv.library, in)
			srv.uploads++
			n := srv.uploads
			_, _ = fmt.Fprintf(w, `{"upload_id":"up%d","presigned_url":"%s/presigned/up%d?sig=x","expires_in":600}`, n, f.srv.URL, n)
		case strings.HasPrefix(r.URL.Path, "/presigned/"):
			srv.put = r.Header.Clone()
			sum := md5.Sum([]byte(body)) //nolint:gosec // as QQ's storage answers
			w.Header().Set("ETag", `"`+hex.EncodeToString(sum[:])+`"`)
		case r.URL.Path == "/v2/media-images/complete":
			srv.library = append(srv.library, in)
			id := strings.TrimPrefix(in["upload_id"].(string), "up")
			_, _ = fmt.Fprintf(w, `{"image_id":"img%s","url":"qqbot-media://image/v1/T%s","ttl":7776000}`, id, id)
		case r.Method == http.MethodDelete:
			w.WriteHeader(http.StatusOK)
		default:
			srv.posts = append(srv.posts, in)
			srv.nextID++
			_, _ = fmt.Fprintf(w, `{"id":"s%d","timestamp":"2026-11-06T10:00:00+08:00","ext_info":{"ref_idx":"REFIDX_s%d"}}`, srv.nextID, srv.nextID)
		}
		return true
	}
	s, err := qqstore.Open(context.Background(), filepath.Join(t.TempDir(), "state.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	x := &effects{
		api:   &api{base: f.srv.URL, appID: "1001", secret: "secret", http: http.DefaultClient, now: time.Now},
		store: s, account: "bot", wake: make(chan struct{}, 1), log: quiet, now: time.Now,
		self: func() (string, string) { return "B1", "Otogi" }, retries: 2, backoff: time.Millisecond,
	}
	return x, srv, s
}

func sendText(x *effects, key, origin, conversation string, msg otogi.Message) (otogi.EventRef, error) {
	return x.Apply(context.Background(), otogi.Effect{Kind: otogi.EffectSend, Key: otogi.IdempotencyKey(key), Origin: origin, To: otogi.Destination{Platform: Platform, Account: "bot", Conversation: otogi.ConversationID(conversation)}, Message: msg})
}

func (s *sendServer) post(i int) map[string]any {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.posts[i]
}

func (s *sendServer) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.posts)
}

// A reply to a message is passive, numbered per message, and sent once per
// key; past the window or the replies QQ allows, sends are proactive.
func TestPassiveRepliesAndReplays(t *testing.T) {
	x, srv, s := newEffects(t)
	ctx := context.Background()
	if err := s.PutOrigin(ctx, "e1", "m1", "user:U1", time.Now()); err != nil {
		t.Fatal(err)
	}
	ref, err := sendText(x, "k1", "e1", "user:U1", otogi.TextMessage("hi *there*"))
	if err != nil || ref.SourceEvent != "s1" || ref.Conversation != "user:U1" {
		t.Fatalf("send = %+v, %v", ref, err)
	}
	if p := srv.post(0); p["msg_id"] != "m1" || p["msg_seq"] != 1.0 || p["msg_type"] != 0.0 || p["content"] != "hi *there*" {
		t.Fatalf("post = %v", p)
	}
	// A replay sends nothing and returns the same message.
	if ref, err := sendText(x, "k1", "e1", "user:U1", otogi.TextMessage("hi *there*")); err != nil || ref.SourceEvent != "s1" || srv.count() != 1 {
		t.Fatalf("replay = %+v, %v, %d posts", ref, err, srv.count())
	}
	// The C2C message is queued as the bot's own event.
	if rows, _ := s.PendingInbox(ctx, 0, 10); len(rows) != 1 || !strings.Contains(string(rows[0].Payload), sentType) {
		t.Fatalf("inbox = %v", rows)
	}
	for i := 2; i <= 5; i++ {
		if _, err := sendText(x, fmt.Sprintf("k%d", i), "e1", "user:U1", otogi.TextMessage("more")); err != nil {
			t.Fatal(err)
		}
	}
	// QQ allows 4 passive replies in C2C; the fifth is proactive.
	if p := srv.post(3); p["msg_seq"] != 4.0 {
		t.Fatalf("fourth = %v", p)
	}
	if p := srv.post(4); p["msg_id"] != nil {
		t.Fatalf("fifth = %v", p)
	}
	// A timer's send has no message to reply to.
	if _, err := sendText(x, "timer", "timer:reminders:x", "group:G1", otogi.TextMessage("tea")); err != nil || srv.post(5)["msg_id"] != nil {
		t.Fatalf("proactive = %v, %v", srv.post(5), err)
	}
	if srv.paths[5] != "POST /v2/groups/G1/messages" {
		t.Fatalf("path = %s", srv.paths[5])
	}
}

// QQ's answers that matter: a passive reply refused goes out proactively, a
// repeated msg_seq means it was delivered, a refusal is unavailable and can
// be tried again, moderation refusing the content says so, and a transient
// failure is retried.
func TestSendFailures(t *testing.T) {
	x, srv, s := newEffects(t)
	ctx := context.Background()
	_ = s.PutOrigin(ctx, "e1", "m1", "group:G1", time.Now())
	var calls int
	srv.fail = func(_ string, body map[string]any) (int, string, bool) {
		calls++
		switch {
		case body["content"] == "late" && body["msg_id"] != nil:
			return 400, `{"code":40034024,"message":"msg_id expired"}`, true
		case body["content"] == "again":
			return 400, `{"code":40054005,"message":"duplicate msg_seq"}`, true
		case body["content"] == "no" && calls < 10:
			return 400, `{"code":40034102,"message":"no proactive permission","trace_id":"T1"}`, true
		case body["content"] == "lewd":
			return 400, `{"code":40034006,"message":"消息内容违规","trace_id":"T2"}`, true
		case body["content"] == "busy" && calls%2 == 1:
			return 500, `{"code":50055001,"message":"busy"}`, true
		}
		return 0, "", false
	}
	if _, err := sendText(x, "late", "e1", "group:G1", otogi.TextMessage("late")); err != nil {
		t.Fatal(err)
	}
	if p := srv.post(0); p["msg_id"] != nil {
		t.Fatalf("fallback = %v", p)
	}
	if ref, err := sendText(x, "again", "e1", "group:G1", otogi.TextMessage("again")); err != nil || ref.SourceEvent != "" {
		t.Fatalf("duplicate = %+v, %v", ref, err)
	}
	_, err := sendText(x, "no", "", "group:G1", otogi.TextMessage("no"))
	if !errors.Is(err, otogi.ErrUnavailable) || !strings.Contains(err.Error(), "code 40034102: no proactive permission (trace T1)") {
		t.Fatalf("refusal = %v", err)
	}
	if _, err := sendText(x, "lewd", "", "group:G1", otogi.TextMessage("lewd")); !errors.Is(err, otogi.ErrRefused) || errors.Is(err, otogi.ErrUnavailable) || !strings.Contains(err.Error(), "code 40034006: 消息内容违规") {
		t.Fatalf("moderation = %v", err)
	}
	calls = 10 // QQ accepts it now; the refused send was released
	if _, err := sendText(x, "no", "", "group:G1", otogi.TextMessage("no")); err != nil {
		t.Fatalf("after refusal: %v", err)
	}
	calls = 0
	if _, err := sendText(x, "busy", "", "group:G1", otogi.TextMessage("busy")); err != nil || calls != 2 {
		t.Fatalf("transient = %v after %d calls", err, calls)
	}
}

// A proactive send that QQ never answered is not sent again: QQ could not
// tell the repeat from a new message.
func TestInterruptedProactiveSendIsNotRepeated(t *testing.T) {
	x, srv, _ := newEffects(t)
	srv.fail = func(string, map[string]any) (int, string, bool) { return 0, "", false }
	x.api.http = &http.Client{Transport: failing{}}
	if _, err := sendText(x, "k", "", "group:G1", otogi.TextMessage("hi")); err == nil {
		t.Fatal("no error")
	}
	x.api.http = http.DefaultClient
	_, err := sendText(x, "k", "", "group:G1", otogi.TextMessage("hi"))
	if !errors.Is(err, otogi.ErrUnavailable) || !strings.Contains(err.Error(), "may have been delivered") || srv.count() != 0 {
		t.Fatalf("replay = %v, %d posts", err, srv.count())
	}
}

type failing struct{}

func (failing) RoundTrip(r *http.Request) (*http.Response, error) {
	if strings.HasSuffix(r.URL.Path, "/messages") {
		return nil, errors.New("connection reset")
	}
	return http.DefaultTransport.RoundTrip(r)
}

// A send whose request never left the host, its name not resolving, is
// retried; one that never gets out is released and goes out when sent again.
func TestUnsentSendIsRetried(t *testing.T) {
	x, srv, _ := newEffects(t)
	x.api.http = &http.Client{Transport: &unresolved{times: 1}}
	if _, err := sendText(x, "k1", "", "group:G1", otogi.TextMessage("hi")); err != nil || srv.count() != 1 {
		t.Fatalf("after one unresolved try = %v, %d posts", err, srv.count())
	}
	x.api.http = &http.Client{Transport: &unresolved{times: 10}}
	if _, err := sendText(x, "k2", "", "group:G1", otogi.TextMessage("hi")); err == nil {
		t.Fatal("no error")
	}
	x.api.http = http.DefaultClient
	if _, err := sendText(x, "k2", "", "group:G1", otogi.TextMessage("hi")); err != nil || srv.count() != 2 {
		t.Fatalf("sent again = %v, %d posts", err, srv.count())
	}
}

// unresolved fails the first times message posts the way a failed DNS
// lookup does.
type unresolved struct{ times int }

func (u *unresolved) RoundTrip(r *http.Request) (*http.Response, error) {
	if strings.HasSuffix(r.URL.Path, "/messages") && u.times > 0 {
		u.times--
		return nil, &net.OpError{Op: "dial", Net: "tcp", Err: &net.DNSError{Err: "no such host", Name: r.URL.Hostname(), IsNotFound: true}}
	}
	return http.DefaultTransport.RoundTrip(r)
}

// queued maps the inbox's pending rows to events, as the dispatcher does.
func queued(t *testing.T, s *qqstore.Store) []otogi.Event {
	t.Helper()
	rows, err := s.PendingInbox(context.Background(), 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	m := testMapper(t)
	var out []otogi.Event
	for _, row := range rows {
		var f frame
		if err := json.Unmarshal(row.Payload, &f); err != nil {
			t.Fatal(err)
		}
		e, err := m.mapFrame(context.Background(), f, row.ReceivedAt)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, e)
	}
	return out
}

// QQ pushes none of the bot's own messages, in groups as in C2C: each one
// the driver sends is queued as the bot's own event, once, at the time QQ
// gives, as Unix seconds too, or when QQ gives none, when it was sent.
func TestSentMessagesAreQueuedAsTheBotsOwn(t *testing.T) {
	x, srv, s := newEffects(t)
	ctx := context.Background()
	if err := s.PutOrigin(ctx, "e1", "m1", "group:G1", time.Now()); err != nil {
		t.Fatal(err)
	}
	reply := otogi.Message{Roots: []otogi.PartID{"t", "i"}, Parts: []otogi.Part{
		{ID: "t", Kind: otogi.PartText, Text: "a cat"},
		{ID: "i", Kind: otogi.PartMedia, Media: &otogi.Media{Role: otogi.MediaImage, MediaType: "image/png", Source: otogi.MediaSource{Kind: otogi.MediaSourceInline, Inline: []byte("png")}}},
	}}
	for range 2 { // the second is a replay: nothing is sent or queued again
		if _, err := sendText(x, "k1", "e1", "group:G1", reply); err != nil {
			t.Fatal(err)
		}
	}
	events := queued(t, s)
	if srv.count() != 2 || len(events) != 2 {
		t.Fatalf("%d posts, %d events queued", srv.count(), len(events))
	}
	at := time.Date(2026, 11, 6, 2, 0, 0, 0, time.UTC) // the fake's 10:00 +08:00
	for i, text := range []string{"a cat", "[image]"} {
		e := events[i]
		if e.Direction != otogi.DirectionOutgoing || e.Conversation.ID != "group:G1" || e.Conversation.Kind != otogi.ConversationGroup ||
			string(e.SourceID) != fmt.Sprintf("s%d", i+1) || e.Actor.ID != "user:B1" || e.Actor.Name != "Otogi" || e.Actor.Bot ||
			e.Message.PlainText() != text || !e.OccurredAt.Equal(at) {
			t.Fatalf("event %d = %+v", i, e)
		}
	}

	sent := time.Date(2026, 11, 25, 3, 0, 0, 0, time.UTC)
	x.now = func() time.Time { return sent }
	answers := map[string]string{"unix": `{"id":"u1","timestamp":1764039600}`, "none": `{"id":"n1"}`}
	srv.fail = func(_ string, body map[string]any) (int, string, bool) {
		r, ok := answers[fmt.Sprint(body["content"])]
		return http.StatusOK, r, ok
	}
	for _, text := range []string{"unix", "none"} {
		if _, err := sendText(x, "k-"+text, "", "user:U1", otogi.TextMessage(text)); err != nil {
			t.Fatal(err)
		}
	}
	events = queued(t, s)[2:]
	if len(events) != 2 || events[0].Conversation.ID != "user:U1" || !events[0].OccurredAt.Equal(time.Unix(1764039600, 0)) || !events[1].OccurredAt.Equal(sent) {
		t.Fatalf("events = %+v", events)
	}
}

// When QQ pushes a message the driver queued as sent, or pushed it first,
// it is queued once: both are keyed by the message's ID.
func TestASentMessageQQPushesIsQueuedOnce(t *testing.T) {
	x, _, s := newEffects(t)
	ctx := context.Background()
	push := func(id string) bool {
		t.Helper()
		f := frame{Op: opDispatch, T: "GROUP_MESSAGE_CREATE", ID: "ev-" + id, D: json.RawMessage(`{"id":"` + id + `","content":"hi","group_openid":"G1","author":{"id":"B1","bot":true,"member_openid":"B9"}}`)}
		raw, err := json.Marshal(f)
		if err != nil {
			t.Fatal(err)
		}
		inserted, err := s.Receive(ctx, dedupKey(f), raw, qqstore.Session{ID: "S1", Seq: 1, UpdatedAt: time.Now()})
		if err != nil {
			t.Fatal(err)
		}
		return inserted
	}
	if _, err := sendText(x, "k1", "", "group:G1", otogi.TextMessage("hi")); err != nil {
		t.Fatal(err)
	}
	if push("s1") {
		t.Fatal("a push of a message queued as sent was queued again")
	}
	if !push("s2") {
		t.Fatal("a push was not queued")
	}
	if _, err := sendText(x, "k2", "", "group:G1", otogi.TextMessage("hi")); err != nil { // QQ answers s2
		t.Fatal(err)
	}
	if events := queued(t, s); len(events) != 2 || events[0].SourceID != "s1" || events[1].SourceID != "s2" {
		t.Fatalf("events = %+v", events)
	}
}

// Formatting becomes Markdown, mentions <qqbot-at-user>, long text more
// messages, a reply a quote, and media an upload then a media message.
func TestEncoding(t *testing.T) {
	x, srv, s := newEffects(t)
	ctx := context.Background()
	_ = s.PutRef(ctx, "REFIDX_m1", "m1", "group:G1", time.Now())

	var text otogi.RichText
	text.Mark(otogi.AnnotationBold, "", func() { text.Write("hi") })
	text.Write(" ")
	text.Mark(otogi.AnnotationMention, "user:M2", func() { text.Write("@Bob") })
	msg := text.Message()
	msg.Relations = []otogi.Relation{{Kind: otogi.RelationReply, Target: otogi.EventRef{SourceEvent: "m1"}}}
	if _, err := sendText(x, "fmt", "", "group:G1", msg); err != nil {
		t.Fatal(err)
	}
	p := srv.post(0)
	if p["msg_type"] != 2.0 || p["markdown"].(map[string]any)["content"] != `**hi** <qqbot-at-user id="M2" />` || p["message_reference"].(map[string]any)["message_id"] != "REFIDX_m1" {
		t.Fatalf("markdown = %v", p)
	}

	long := strings.Repeat("长", maxText+10)
	if _, err := sendText(x, "long", "", "group:G1", otogi.TextMessage(long)); err != nil || srv.count() != 3 {
		t.Fatalf("long: %v, %d posts", err, srv.count())
	}
	if a, b := srv.post(1)["content"].(string), srv.post(2)["content"].(string); a+b != long {
		t.Fatal("split text does not add up")
	}

	img := otogi.Message{Roots: []otogi.PartID{"t", "i"}, Parts: []otogi.Part{
		{ID: "t", Kind: otogi.PartText, Text: "a cat"},
		{ID: "i", Kind: otogi.PartMedia, Media: &otogi.Media{Role: otogi.MediaImage, MediaType: "image/png", Source: otogi.MediaSource{Kind: otogi.MediaSourceInline, Inline: []byte("png")}}},
	}}
	if _, err := sendText(x, "img", "", "user:U1", img); err != nil {
		t.Fatal(err)
	}
	if p := srv.post(4); p["msg_type"] != 7.0 || p["media"].(map[string]any)["file_info"] != "INFO" {
		t.Fatalf("media = %v", p)
	}
	if !strings.Contains(strings.Join(srv.paths, "\n"), "POST /v2/users/U1/files") {
		t.Fatalf("paths = %v", srv.paths)
	}

	if err := x.recall(ctx, otogi.EventRef{Conversation: "group:G1", SourceEvent: "s1"}); err != nil || srv.paths[len(srv.paths)-1] != "DELETE /v2/groups/G1/messages/s1" {
		t.Fatalf("recall: %v, %v", err, srv.paths)
	}
}

// A message that mentions a QQ user goes as Markdown, the mention a tag
// and the text escaped, in one pass so a quote stays whole; the transcript
// gets it readable. A message with neither goes as text, as it is.
func TestMentionsInGroups(t *testing.T) {
	x, srv, s := newEffects(t)
	mention := func(r *otogi.RichText) { r.Mark(otogi.AnnotationMention, "user:M2", func() { r.Write("@Bob") }) }

	var plain otogi.RichText
	mention(&plain)
	plain.Write(" 看 a*b\n- c")
	var quoted otogi.RichText
	quoted.Mark(otogi.AnnotationBlockQuote, "", func() {
		mention(&quoted)
		quoted.Write(" 确实")
	})
	cases := []struct {
		msg            otogi.Message
		kind           float64
		content, shown string
	}{
		{plain.Message(), 2, "<qqbot-at-user id=\"M2\" /> 看 a\\*b\n\\-\u00a0c", "@Bob 看 a*b\n- c"},
		{quoted.Message(), 2, "> <qqbot-at-user id=\"M2\" /> 确实", "> @Bob 确实"},
		{otogi.TextMessage("a*b @Bob"), 0, "a*b @Bob", "a*b @Bob"},
	}
	for i, c := range cases {
		if _, err := sendText(x, fmt.Sprint("m", i), "", "group:G1", c.msg); err != nil {
			t.Fatal(err)
		}
		p := srv.post(i)
		content, _ := p["content"].(string)
		if md, ok := p["markdown"].(map[string]any); ok {
			content, _ = md["content"].(string)
		}
		if p["msg_type"] != c.kind || content != c.content {
			t.Errorf("%d: msg_type %v, content %q; want %v, %q", i, p["msg_type"], content, c.kind, c.content)
		}
	}
	events := queued(t, s)
	if len(events) != len(cases) {
		t.Fatalf("%d events queued", len(events))
	}
	for i, c := range cases {
		if got := events[i].Message.PlainText(); got != c.shown {
			t.Errorf("%d: the transcript reads %q, want %q", i, got, c.shown)
		}
	}
}

// pictureBytes is a w by h picture encoded by encode.
func pictureBytes(t *testing.T, w, h int, encode func(io.Writer, image.Image) error) []byte {
	t.Helper()
	img := image.NewPaletted(image.Rect(0, 0, w, h), color.Palette{color.White, color.Black})
	var b bytes.Buffer
	if err := encode(&b, img); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func pngOf(w io.Writer, img image.Image) error  { return png.Encode(w, img) }
func jpegOf(w io.Writer, img image.Image) error { return jpeg.Encode(w, img, nil) }
func gifOfImage(w io.Writer, img image.Image) error {
	return gif.Encode(w, img, nil)
}

// textAndPicture is text then a picture, or the picture first when
// pictureFirst, with the parts listed in the other order.
func textAndPicture(text string, data []byte, pictureFirst bool) otogi.Message {
	parts := []otogi.Part{
		{ID: "t", Kind: otogi.PartText, Text: text},
		{ID: "i", Kind: otogi.PartMedia, Media: &otogi.Media{Role: otogi.MediaImage, Source: otogi.MediaSource{Kind: otogi.MediaSourceInline, Inline: data}}},
	}
	roots := []otogi.PartID{"t", "i"}
	if pictureFirst {
		roots = []otogi.PartID{"i", "t"}
	} else {
		parts[0], parts[1] = parts[1], parts[0]
	}
	return otogi.Message{Roots: roots, Parts: parts}
}

func (s *sendServer) pathList() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.paths)
}

func markdownOf(p map[string]any) string {
	md, _ := p["markdown"].(map[string]any)
	content, _ := md["content"].(string)
	return content
}

// Text with a picture is one Markdown message: the picture goes to the
// media library (prepare, a put without QQ's token and with the type
// declared, complete), the message shows it under the text with its size,
// asks QQ to fail rather than drop it, and the library's copy is deleted
// once QQ has sent it. The transcript gets the text and [image].
func TestSendTextAndImageAsOneMarkdown(t *testing.T) {
	x, srv, s := newEffects(t)
	ctx := context.Background()
	_ = s.PutOrigin(ctx, "e1", "m1", "group:G1", time.Now())
	data := pictureBytes(t, 6, 4, pngOf)
	if _, err := sendText(x, "k1", "e1", "group:G1", textAndPicture("a cat", data, false)); err != nil {
		t.Fatal(err)
	}
	if srv.count() != 1 {
		t.Fatalf("%d messages sent", srv.count())
	}
	p := srv.post(0)
	if p["msg_type"] != 2.0 || markdownOf(p) != "a cat\n![image #6px #4px](qqbot-media://image/v1/T1)" || p["force_verify_image_resource"] != true || p["msg_id"] != "m1" {
		t.Fatalf("post = %v", p)
	}
	want := []string{"POST /v2/media-images/prepare", "PUT /presigned/up1", "POST /v2/media-images/complete", "POST /v2/groups/G1/messages", "DELETE /v2/media-images/img1/delete"}
	if got := srv.pathList(); !slices.Equal(got, want) {
		t.Fatalf("calls = %v", got)
	}
	sum, sha := md5.Sum(data), sha1.Sum(data) //nolint:gosec // what QQ asks for
	prepare, complete := srv.library[0], srv.library[1]
	if prepare["content_type"] != "image/png" || prepare["file_size"] != float64(len(data)) || prepare["file_name"] != "image.png" ||
		prepare["md5"] != hex.EncodeToString(sum[:]) || prepare["sha1"] != hex.EncodeToString(sha[:]) {
		t.Fatalf("prepare = %v", prepare)
	}
	if complete["upload_id"] != "up1" || complete["md5"] != hex.EncodeToString(sum[:]) {
		t.Fatalf("complete = %v", complete)
	}
	if srv.put.Get("Authorization") != "" || srv.put.Get("Content-Type") != "image/png" {
		t.Fatalf("put headers = %v", srv.put)
	}
	if events := queued(t, s); len(events) != 1 || events[0].Message.PlainText() != "a cat\n[image]" {
		t.Fatalf("events = %+v", events)
	}
}

// QQ's phone app shows a picture only with its size: each kind the media
// library takes gets its own.
func TestImageLineSize(t *testing.T) {
	x, srv, _ := newEffects(t)
	cases := []struct {
		encode      func(io.Writer, image.Image) error
		w, h        int
		contentType string
	}{{pngOf, 30, 20, "image/png"}, {jpegOf, 17, 9, "image/jpeg"}, {gifOfImage, 5, 8, "image/gif"}}
	for i, c := range cases {
		if _, err := sendText(x, fmt.Sprint("k", i), "", "group:G1", textAndPicture("hi", pictureBytes(t, c.w, c.h, c.encode), false)); err != nil {
			t.Fatal(err)
		}
		if got, want := markdownOf(srv.post(i)), fmt.Sprintf("hi\n![image #%dpx #%dpx](qqbot-media://image/v1/T%d)", c.w, c.h, i+1); got != want {
			t.Errorf("%s: content %q, want %q", c.contentType, got, want)
		}
		if got := srv.library[2*i]["content_type"]; got != c.contentType {
			t.Errorf("%s: declared %v", c.contentType, got)
		}
	}
}

// The parts go in reading order, the order of the roots: a picture before
// its text is above it.
func TestEncodeFollowsReadingOrder(t *testing.T) {
	x, srv, _ := newEffects(t)
	if _, err := sendText(x, "k1", "", "group:G1", textAndPicture("a cat", pictureBytes(t, 6, 4, pngOf), true)); err != nil {
		t.Fatal(err)
	}
	if got := markdownOf(srv.post(0)); got != "![image #6px #4px](qqbot-media://image/v1/T1)\na cat" {
		t.Fatalf("content = %q", got)
	}
}

// Only text with pictures the media library takes goes as one message; a
// picture alone, text with a video, text too long for one message, and a
// picture that is no picture or not in the message go as before, text then
// each media part, and the media library is not used.
func TestEncodeKeepsSplitting(t *testing.T) {
	data := pictureBytes(t, 6, 4, pngOf)
	media := func(m otogi.Media) otogi.Message {
		return otogi.Message{Roots: []otogi.PartID{"i"}, Parts: []otogi.Part{{ID: "i", Kind: otogi.PartMedia, Media: &m}}}
	}
	withText := func(text string, m otogi.Media) otogi.Message {
		msg := media(m)
		msg.Roots = append([]otogi.PartID{"t"}, msg.Roots...)
		msg.Parts = append(msg.Parts, otogi.Part{ID: "t", Kind: otogi.PartText, Text: text})
		return msg
	}
	inline := func(role otogi.MediaRole, b []byte) otogi.Media {
		return otogi.Media{Role: role, Source: otogi.MediaSource{Kind: otogi.MediaSourceInline, Inline: b}}
	}
	cases := []struct {
		name  string
		msg   otogi.Message
		types []float64
	}{
		{"a picture alone", media(inline(otogi.MediaImage, data)), []float64{7}},
		{"text with a video", withText("look", inline(otogi.MediaVideo, []byte("mp4"))), []float64{0, 7}},
		{"text too long", withText(strings.Repeat("长", maxText+1), inline(otogi.MediaImage, data)), []float64{0, 0, 7}},
		{"a picture that is not one", withText("look", inline(otogi.MediaImage, []byte("png"))), []float64{0, 7}},
		{"a picture at an address", withText("look", otogi.Media{Role: otogi.MediaImage, Source: otogi.MediaSource{Kind: otogi.MediaSourceExternal, URL: "https://example.com/a.png"}}), []float64{0, 7}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			x, srv, _ := newEffects(t)
			if _, err := sendText(x, "k", "", "group:G1", c.msg); err != nil {
				t.Fatal(err)
			}
			var types []float64
			for i := range srv.count() {
				types = append(types, srv.post(i)["msg_type"].(float64))
			}
			if !slices.Equal(types, c.types) {
				t.Errorf("msg_types %v, want %v", types, c.types)
			}
			if paths := strings.Join(srv.pathList(), "\n"); strings.Contains(paths, "media-images") {
				t.Errorf("media library used: %s", paths)
			}
		})
	}
}

// Text from outside, such as a video's title, is escaped as Markdown is
// elsewhere, so what looks like a picture or a line break in it is text:
// the message has the one picture, where the parts put it.
func TestMarkdownSegmentsKeepTextAsWritten(t *testing.T) {
	x, srv, _ := newEffects(t)
	title := "看 ![x](y) [a](b)\n第二行"
	msg := otogi.Message{Roots: []otogi.PartID{"t", "i", "u"}, Parts: []otogi.Part{
		{ID: "t", Kind: otogi.PartText, Text: title},
		{ID: "i", Kind: otogi.PartMedia, Media: &otogi.Media{Role: otogi.MediaImage, Source: otogi.MediaSource{Kind: otogi.MediaSourceInline, Inline: pictureBytes(t, 6, 4, pngOf)}}},
		{ID: "u", Kind: otogi.PartText, Text: "end"},
	}}
	if _, err := sendText(x, "k", "", "group:G1", msg); err != nil {
		t.Fatal(err)
	}
	want := markdown.FormatEscaped(title, nil, userMention) + "\n![image #6px #4px](qqbot-media://image/v1/T1)\nend"
	if got := markdownOf(srv.post(0)); got != want || strings.Count(got, "](qqbot-media://") != 1 || strings.Contains(got, "![x](y)") {
		t.Fatalf("content = %q, want %q", got, want)
	}
}

// When QQ refuses the message, its picture is deleted from the media
// library: the message will not need it.
func TestSendDeletesLibraryImageOnRefusal(t *testing.T) {
	x, srv, _ := newEffects(t)
	srv.fail = func(path string, _ map[string]any) (int, string, bool) {
		if strings.HasSuffix(path, "/messages") {
			return 400, `{"code":40034102,"message":"no proactive permission"}`, true
		}
		return 0, "", false
	}
	if _, err := sendText(x, "k", "", "group:G1", textAndPicture("a cat", pictureBytes(t, 6, 4, pngOf), false)); !errors.Is(err, otogi.ErrUnavailable) {
		t.Fatalf("err = %v", err)
	}
	if paths := srv.pathList(); paths[len(paths)-1] != "DELETE /v2/media-images/img1/delete" {
		t.Fatalf("calls = %v", paths)
	}
}

// When QQ gives no answer, the picture stays in the media library: QQ may
// still be sending the message.
func TestSendKeepsLibraryImageWithoutAnswer(t *testing.T) {
	x, srv, _ := newEffects(t)
	x.api.http = &http.Client{Transport: failing{}}
	if _, err := sendText(x, "k", "", "group:G1", textAndPicture("a cat", pictureBytes(t, 6, 4, pngOf), false)); err == nil {
		t.Fatal("no error")
	}
	if paths := strings.Join(srv.pathList(), "\n"); !strings.Contains(paths, "complete") || strings.Contains(paths, "DELETE") {
		t.Fatalf("calls = %s", paths)
	}
}

// A passive reply QQ refuses goes out proactively; the picture stays in the
// media library until the proactive send has its answer.
func TestSendKeepsLibraryImageUntilProactiveAnswer(t *testing.T) {
	x, srv, s := newEffects(t)
	_ = s.PutOrigin(context.Background(), "e1", "m1", "group:G1", time.Now())
	srv.fail = func(path string, body map[string]any) (int, string, bool) {
		if strings.HasSuffix(path, "/messages") && body["msg_id"] != nil {
			return 400, `{"code":40034024,"message":"msg_id expired"}`, true
		}
		return 0, "", false
	}
	if _, err := sendText(x, "k", "e1", "group:G1", textAndPicture("a cat", pictureBytes(t, 6, 4, pngOf), false)); err != nil {
		t.Fatal(err)
	}
	want := []string{"POST /v2/media-images/prepare", "PUT /presigned/up1", "POST /v2/media-images/complete",
		"POST /v2/groups/G1/messages", "POST /v2/groups/G1/messages", "DELETE /v2/media-images/img1/delete"}
	if got := srv.pathList(); !slices.Equal(got, want) {
		t.Fatalf("calls = %v", got)
	}
	if p := srv.post(0); p["msg_id"] != nil {
		t.Fatalf("sent = %v", p)
	}
}

// When a picture cannot go to the media library, the ones already put there
// are deleted, and nothing is sent.
func TestSendDeletesLibraryImagesPutBeforeAFailure(t *testing.T) {
	x, srv, _ := newEffects(t)
	srv.fail = func(path string, _ map[string]any) (int, string, bool) {
		if path == "/v2/media-images/prepare" && srv.uploads == 1 {
			return 400, `{"code":40035007,"message":"library full"}`, true
		}
		return 0, "", false
	}
	data := pictureBytes(t, 6, 4, pngOf)
	image := func(id otogi.PartID) otogi.Part {
		return otogi.Part{ID: id, Kind: otogi.PartMedia, Media: &otogi.Media{Role: otogi.MediaImage, Source: otogi.MediaSource{Kind: otogi.MediaSourceInline, Inline: data}}}
	}
	msg := otogi.Message{Roots: []otogi.PartID{"t", "a", "b"}, Parts: []otogi.Part{{ID: "t", Kind: otogi.PartText, Text: "two cats"}, image("a"), image("b")}}
	if _, err := sendText(x, "k", "", "group:G1", msg); err == nil {
		t.Fatal("no error")
	}
	paths := srv.pathList()
	if srv.count() != 0 || paths[len(paths)-1] != "DELETE /v2/media-images/img1/delete" {
		t.Fatalf("%d sent; calls = %v", srv.count(), paths)
	}
}
