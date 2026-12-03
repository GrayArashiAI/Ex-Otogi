package qq

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	qqstore "github.com/TundraWork/Ex-Otogi/internal/adapter/qq/store"
	"github.com/TundraWork/Ex-Otogi/pkg/otogi"
)

// sendServer answers message and file posts, numbering the messages, and
// lets a test script failures by request.
type sendServer struct {
	mu      sync.Mutex
	posts   []map[string]any // bodies of message posts, in order
	streams []map[string]any // bodies of stream chunks, in order
	paths   []string
	fail    func(path string, body map[string]any) (status int, response string, ok bool)
	nextID  int
}

func newEffects(t *testing.T) (*effects, *sendServer, *qqstore.Store) {
	t.Helper()
	f := newFakeQQ(t)
	srv := &sendServer{}
	f.handle = func(w http.ResponseWriter, r *http.Request, body string) bool {
		if !strings.HasPrefix(r.URL.Path, "/v2/") {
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
	reply := otogi.Message{Roots: []otogi.PartID{"t", "v"}, Parts: []otogi.Part{
		{ID: "t", Kind: otogi.PartText, Text: "a cat"},
		{ID: "v", Kind: otogi.PartMedia, Media: &otogi.Media{Role: otogi.MediaVideo, MediaType: "video/mp4", Source: otogi.MediaSource{Kind: otogi.MediaSourceInline, Inline: []byte("mp4")}}},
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
	for i, text := range []string{"a cat", "[video]"} {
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

	img := otogi.Message{Roots: []otogi.PartID{"i"}, Parts: []otogi.Part{picture("i")}}
	if _, err := sendText(x, "img", "", "user:U1", img); err != nil {
		t.Fatal(err)
	}
	if p := srv.post(3); p["msg_type"] != 7.0 || p["media"].(map[string]any)["file_info"] != "INFO" {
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

// picture is a picture part.
func picture(id otogi.PartID) otogi.Part {
	return otogi.Part{ID: id, Kind: otogi.PartMedia, Media: &otogi.Media{Role: otogi.MediaImage, MediaType: "image/png", Source: otogi.MediaSource{Kind: otogi.MediaSourceInline, Inline: []byte("png")}}}
}

// textAndPicture is text with annotations then a picture, or the picture
// first when pictureFirst, with the parts listed in the other order.
func textAndPicture(text string, annotations []otogi.Annotation, pictureFirst bool) otogi.Message {
	parts := []otogi.Part{picture("i"), {ID: "t", Kind: otogi.PartText, Text: text, Annotations: annotations}}
	roots := []otogi.PartID{"t", "i"}
	if pictureFirst {
		roots = []otogi.PartID{"i", "t"}
		parts[0], parts[1] = parts[1], parts[0]
	}
	return otogi.Message{Roots: roots, Parts: parts}
}

func (s *sendServer) pathList() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.paths)
}

// Plain text with a picture is one rich-media message: the picture is
// uploaded, and the message carries it and the text as written, which QQ
// shows under the picture whatever the order of the parts. A reply quotes.
// The transcript gets the picture, then the text.
func TestSendTextAndImageAsOneRichMedia(t *testing.T) {
	const text = "看 a*b [x](y)"
	for _, pictureFirst := range []bool{false, true} {
		t.Run(fmt.Sprint("picture first ", pictureFirst), func(t *testing.T) {
			x, srv, s := newEffects(t)
			ctx := context.Background()
			_ = s.PutOrigin(ctx, "e1", "m1", "group:G1", time.Now())
			_ = s.PutRef(ctx, "REFIDX_m1", "m1", "group:G1", time.Now())
			msg := textAndPicture(text, nil, pictureFirst)
			msg.Relations = []otogi.Relation{{Kind: otogi.RelationReply, Target: otogi.EventRef{SourceEvent: "m1"}}}
			if _, err := sendText(x, "k1", "e1", "group:G1", msg); err != nil {
				t.Fatal(err)
			}
			if got, want := srv.pathList(), []string{"POST /v2/groups/G1/files", "POST /v2/groups/G1/messages"}; !slices.Equal(got, want) {
				t.Fatalf("calls = %v", got)
			}
			p := srv.post(0)
			media, _ := p["media"].(map[string]any)
			quote, _ := p["message_reference"].(map[string]any)
			if p["msg_type"] != 7.0 || p["content"] != text || media["file_info"] != "INFO" || p["msg_id"] != "m1" || quote["message_id"] != "REFIDX_m1" {
				t.Fatalf("post = %v", p)
			}
			if events := queued(t, s); len(events) != 1 || events[0].Message.PlainText() != "[image]\n"+text {
				t.Fatalf("events = %+v", events)
			}
		})
	}
}

// Only plain text with one picture goes as one message. Text with
// formatting, a link or an @ of a QQ user goes as before, text then the
// picture, so nothing it shows is dropped; so do a picture alone, two
// pictures, text with a video, and text too long for one message.
func TestEncodeKeepsSplitting(t *testing.T) {
	video := otogi.Part{ID: "v", Kind: otogi.PartMedia, Media: &otogi.Media{Role: otogi.MediaVideo, Source: otogi.MediaSource{Kind: otogi.MediaSourceInline, Inline: []byte("mp4")}}}
	annotated := func(kind otogi.AnnotationKind, target string) []otogi.Annotation {
		return []otogi.Annotation{{Offset: 0, Length: 4, Kind: kind, Target: target}}
	}
	plus := func(msg otogi.Message, p otogi.Part) otogi.Message {
		msg.Roots = append(msg.Roots, p.ID)
		msg.Parts = append(msg.Parts, p)
		return msg
	}
	cases := []struct {
		name  string
		msg   otogi.Message
		types []float64
	}{
		{"a picture alone", otogi.Message{Roots: []otogi.PartID{"i"}, Parts: []otogi.Part{picture("i")}}, []float64{7}},
		{"bold text", textAndPicture("look here", annotated(otogi.AnnotationBold, ""), false), []float64{2, 7}},
		{"a link", textAndPicture("look here", annotated(otogi.AnnotationLink, "https://example.com"), false), []float64{2, 7}},
		{"an @ of a QQ user", textAndPicture("@Bob here", annotated(otogi.AnnotationMention, "user:M2"), false), []float64{2, 7}},
		{"two pictures", plus(textAndPicture("look", nil, false), picture("j")), []float64{0, 7, 7}},
		{"text with a video", plus(otogi.Message{Roots: []otogi.PartID{"t"}, Parts: []otogi.Part{{ID: "t", Kind: otogi.PartText, Text: "look"}}}, video), []float64{0, 7}},
		{"text too long", textAndPicture(strings.Repeat("长", maxText+1), nil, false), []float64{0, 0, 7}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			x, srv, _ := newEffects(t)
			if _, err := sendText(x, "k", "", "group:G1", c.msg); err != nil {
				t.Fatal(err)
			}
			var types []float64
			for i := range srv.count() {
				p := srv.post(i)
				types = append(types, p["msg_type"].(float64))
				if p["msg_type"] == 7.0 && p["content"] != nil {
					t.Errorf("post %d carries text: %v", i, p)
				}
			}
			if !slices.Equal(types, c.types) {
				t.Errorf("msg_types %v, want %v", types, c.types)
			}
		})
	}
}

// The parts go in reading order, the order of the roots and then their
// children, not the order they are listed in.
func TestEncodeFollowsReadingOrder(t *testing.T) {
	x, srv, _ := newEffects(t)
	msg := otogi.Message{Roots: []otogi.PartID{"a"}, Parts: []otogi.Part{
		{ID: "b", Kind: otogi.PartText, Text: "b"},
		{ID: "a", Kind: otogi.PartText, Text: "a", Children: []otogi.PartID{"b"}},
	}}
	if _, err := sendText(x, "k1", "", "group:G1", msg); err != nil {
		t.Fatal(err)
	}
	if got := srv.post(0)["content"]; got != "ab" {
		t.Fatalf("content = %q", got)
	}
}
