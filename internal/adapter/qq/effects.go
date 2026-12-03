package qq

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/sethvargo/go-retry"

	qqstore "github.com/TundraWork/Ex-Otogi/internal/adapter/qq/store"
	"github.com/TundraWork/Ex-Otogi/pkg/markdown"
	"github.com/TundraWork/Ex-Otogi/pkg/otogi"
)

// Passive reply windows, with a margin for the clock difference between QQ
// and us: QQ allows 60 minutes and 4 replies in C2C, and 5 minutes and 5
// replies in groups.
var (
	c2cWindow   = qqstore.Window{For: 55 * time.Minute, Replies: 4}
	groupWindow = qqstore.Window{For: 4*time.Minute + 30*time.Second, Replies: 5}
)

// maxText is the most characters one message carries; longer text is split
// into more messages. QQ does not document its limit; Tencent's own plugins
// split at 4500.
const maxText = 4000

// Message types.
const (
	msgText     = 0
	msgMarkdown = 2
	msgMedia    = 7
)

// QQ codes for a passive reply QQ no longer accepts: the message is too old,
// or has had its replies. The send goes out as a proactive one instead.
var passiveRefused = []int{40034005, 304103, 40034024, 40034025, 40034026, 40034128}

// QQ codes for a refusal that retrying does not change: no permission to
// send proactively, the user rejects the bot, the bot is muted or not in
// the group, or the message is not allowed.
var refused = []int{40034100, 40034102, 40034105, 40034122, 40054013, 40054002, 40054003, 40034101, 40054010, 40064004, 304023, 304024}

// codeContentRefused is QQ's moderation refusing a message for what it
// shows or says (消息内容违规).
const codeContentRefused = 40034006

// QQ codes for a failure QQ asks to retry.
var transient = []int{11242, 11252, 11263, 11281, 50055001, 50055002, 40034004}

// duplicateSeq is QQ refusing a msg_id and msg_seq it has seen: the message
// was sent before.
const duplicateSeq = 40054005

// effects sends and recalls messages.
type effects struct {
	api     *api
	store   *qqstore.Store
	account otogi.AccountID
	wake    chan<- struct{}
	log     *slog.Logger
	now     func() time.Time
	// self returns the bot's own user ID and name.
	self func() (string, string)
	// retries is how often a transient failure is retried.
	retries uint64
	backoff time.Duration
}

// Apply performs an effect; see otogi.Effector.
func (x *effects) Apply(ctx context.Context, e otogi.Effect) (otogi.EventRef, error) {
	switch e.Kind {
	case otogi.EffectSend:
		refs, err := x.send(ctx, string(e.Key), e.Origin, e.To.Conversation, e.Message)
		if len(refs) == 0 {
			return otogi.EventRef{}, err
		}
		return refs[0], err
	case otogi.EffectDelete:
		return e.Ref, x.recall(ctx, e.Ref)
	default:
		return otogi.EventRef{}, fmt.Errorf("qq: %s: %w", e.Kind, otogi.ErrUnsupported)
	}
}

// outgoing is one QQ message to send.
type outgoing struct {
	body  map[string]any
	media *otogi.Media // uploaded first, then sent as msg_type 7
	// segments are a Markdown message's text and pictures in reading order;
	// the pictures go to the media library first.
	segments []segment
	text     string // what the message says, for the event it becomes
}

// segment is a Markdown message's text, escaped, or one of its pictures.
type segment struct {
	markdown string
	picture  *picture
}

// send sends msg to conversation as one or more QQ messages, each at most
// once per key, and returns them in order.
func (x *effects) send(ctx context.Context, key, origin string, conversation otogi.ConversationID, msg otogi.Message) ([]otogi.EventRef, error) {
	parts, err := x.encode(ctx, msg)
	if err != nil {
		return nil, err
	}
	var refs []otogi.EventRef
	for i, out := range parts {
		partKey := key
		if i > 0 {
			partKey = fmt.Sprintf("%s#%d", key, i)
		}
		ref, err := x.sendOne(ctx, partKey, origin, conversation, out)
		if err != nil {
			return refs, err
		}
		refs = append(refs, ref)
	}
	return refs, nil
}

// sendOne sends one message at most once per key. A passive reply that QQ
// already has (the same msg_id and msg_seq) is not sent twice; a proactive
// send interrupted before QQ answered is not repeated, because QQ could not
// tell a repeat from a new message.
func (x *effects) sendOne(ctx context.Context, key, origin string, conversation otogi.ConversationID, out outgoing) (otogi.EventRef, error) {
	window := c2cWindow
	if strings.HasPrefix(string(conversation), "group:") {
		window = groupWindow
	}
	send, existed, err := x.store.ClaimSend(ctx, key, string(conversation), origin, window, x.now())
	if err != nil {
		return otogi.EventRef{}, err
	}
	ref := otogi.EventRef{Platform: Platform, Account: x.account, Conversation: conversation}
	switch {
	case existed && send.Sent:
		ref.SourceEvent = otogi.SourceEventID(send.MessageID)
		return ref, nil
	case existed && send.MsgID == "":
		return ref, fmt.Errorf("qq: send %s was interrupted before QQ answered and may have been delivered; not sending it again: %w", key, otogi.ErrUnavailable)
	}
	base, err := basePath(conversation)
	if err != nil {
		return otogi.EventRef{}, err
	}
	if out.media != nil {
		info, err := x.upload(ctx, base, *out.media)
		if err != nil {
			return x.release(ctx, key, ref, err)
		}
		out.body["media"] = map[string]string{"file_info": info}
	}
	// The message's pictures are deleted from the media library once QQ has
	// answered it, but not when QQ gave no answer: QQ may still be sending
	// it, and needs them.
	library, err := x.markdownWithPictures(ctx, out)
	if err != nil {
		x.deleteLibrary(ctx, library)
		return x.release(ctx, key, ref, err)
	}
	var resp struct {
		ID        string `json:"id"`
		Timestamp any    `json:"timestamp"`
		ExtInfo   struct {
			RefIdx string `json:"ref_idx"`
		} `json:"ext_info"`
	}
	err = x.post(ctx, base+"/messages", send, out.body, &resp)
	var e *apiError
	if errors.As(err, &e) && slices.Contains(passiveRefused, e.Code) && send.MsgID != "" {
		x.log.Warn("qq: passive reply refused; sending proactively", "key", key, "code", e.Code, "message", e.Message)
		if err := x.store.MakeProactive(ctx, key); err != nil {
			return otogi.EventRef{}, err
		}
		send.MsgID, send.MsgSeq = "", 0
		err = x.post(ctx, base+"/messages", send, out.body, &resp)
	}
	switch {
	case errors.As(err, &e) && e.Code == duplicateSeq:
		// An earlier attempt was delivered; QQ does not say which message.
		x.deleteLibrary(ctx, library)
		return ref, nil
	case errors.As(err, &e), unsent(err):
		x.deleteLibrary(ctx, library)
		return x.release(ctx, key, ref, err)
	case err != nil:
		return ref, err // no answer from QQ: the send stays claimed
	}
	// The send is recorded first: deleting is cleanup, and the message is out.
	defer x.deleteLibrary(ctx, library)
	ref.SourceEvent = otogi.SourceEventID(resp.ID)
	if err := x.store.CompleteSend(ctx, key, resp.ID); err != nil {
		return ref, err
	}
	if resp.ExtInfo.RefIdx != "" {
		if err := x.store.PutRef(ctx, resp.ExtInfo.RefIdx, resp.ID, string(conversation), x.now()); err != nil {
			return ref, err
		}
	}
	// QQ pushes none of the bot's own messages, in groups or C2C; the driver
	// reports them itself, so modules see both sides.
	if err := x.echo(ctx, conversation, resp.ID, resp.ExtInfo.RefIdx, out.text, sentAt(resp.Timestamp, x.now())); err != nil {
		return ref, err
	}
	return ref, nil
}

// sentAt is when QQ says it created a message: its answer's timestamp, an
// RFC 3339 string or Unix seconds, or else, without one, sent.
func sentAt(timestamp any, sent time.Time) time.Time {
	switch v := timestamp.(type) {
	case string:
		if t, err := time.Parse(time.RFC3339, v); err == nil {
			return t
		}
	case float64:
		if v > 0 {
			return time.Unix(int64(v), 0)
		}
	}
	return sent
}

// markdownWithPictures writes out's Markdown from its segments, putting
// its pictures in the media library, and returns their IDs there: the ones
// put so far when it fails.
func (x *effects) markdownWithPictures(ctx context.Context, out outgoing) ([]string, error) {
	if len(out.segments) == 0 {
		return nil, nil
	}
	var ids, lines []string
	for _, s := range out.segments {
		if s.picture == nil {
			lines = append(lines, s.markdown)
			continue
		}
		id, ref, err := x.putLibrary(ctx, *s.picture)
		if err != nil {
			return ids, err
		}
		ids = append(ids, id)
		lines = append(lines, fmt.Sprintf("![image #%dpx #%dpx](%s)", s.picture.width, s.picture.height, ref))
	}
	out.body["markdown"] = map[string]string{"content": strings.Join(lines, "\n")}
	return ids, nil
}

// release forgets a send QQ refused, so it is not mistaken for one that may
// have been delivered, and returns err classified.
func (x *effects) release(ctx context.Context, key string, ref otogi.EventRef, err error) (otogi.EventRef, error) {
	if releaseErr := x.store.ReleaseSend(ctx, key); releaseErr != nil {
		return ref, errors.Join(classify(err), releaseErr)
	}
	return ref, classify(err)
}

// post sends a message body as send's passive reply, or proactively,
// retrying what QQ asks to retry.
func (x *effects) post(ctx context.Context, path string, send qqstore.Send, body map[string]any, out any) error {
	b := make(map[string]any, len(body)+2)
	for k, v := range body {
		b[k] = v
	}
	if send.MsgID != "" {
		b["msg_id"], b["msg_seq"] = send.MsgID, send.MsgSeq
	}
	return x.retry(ctx, func(ctx context.Context) error { return x.api.call(ctx, http.MethodPost, path, b, out) })
}

// retry runs call, retrying failures QQ marks as transient, rate limits,
// and calls that never reached QQ.
func (x *effects) retry(ctx context.Context, call func(context.Context) error) error {
	attempt := 0
	return retry.Do(ctx, retry.WithMaxRetries(x.retries, retry.NewExponential(x.backoff)), func(ctx context.Context) error {
		attempt++
		err := call(ctx)
		var e *apiError
		if errors.As(err, &e) && (e.Status == http.StatusTooManyRequests || e.Status >= 500 && e.Code == 0 || slices.Contains(transient, e.Code)) || unsent(err) {
			x.log.Warn("qq: call failed; retrying", "attempt", attempt, "error", err)
			return retry.RetryableError(err)
		}
		return err
	})
}

// unsent reports a call that failed before its request left the host: the
// name did not resolve or no connection was made, as when the host's DNS
// blinks for a few seconds. Repeating it cannot deliver a message twice.
func unsent(err error) bool {
	var dns *net.DNSError
	var op *net.OpError
	return errors.As(err, &dns) || errors.As(err, &op) && op.Op == "dial"
}

// classify wraps QQ's refusals in otogi.ErrUnavailable, and its
// moderation's in otogi.ErrRefused, keeping QQ's code and message.
func classify(err error) error {
	var e *apiError
	switch {
	case errors.As(err, &e) && e.Code == codeContentRefused:
		return fmt.Errorf("%w: %w", err, otogi.ErrRefused)
	case errors.As(err, &e) && (slices.Contains(refused, e.Code) || slices.Contains(passiveRefused, e.Code)):
		return fmt.Errorf("%w: %w", err, otogi.ErrUnavailable)
	}
	return err
}

// echo queues the event for a message the bot sent at at. It is keyed as QQ
// would key the message, so were QQ to push it too, it would be kept once.
func (x *effects) echo(ctx context.Context, conversation otogi.ConversationID, id, refIdx, text string, at time.Time) error {
	self, name := x.self()
	s := sentMessage{ID: id, Content: text, Timestamp: at.UTC().Format(time.RFC3339), RefIdx: refIdx, Self: self, SelfName: name}
	if group, ok := strings.CutPrefix(string(conversation), "group:"); ok {
		s.Group = group
	} else {
		s.Peer = strings.TrimPrefix(string(conversation), "user:")
	}
	d, err := json.Marshal(s)
	if err != nil {
		return fmt.Errorf("qq: encode sent message: %w", err)
	}
	f, err := json.Marshal(frame{Op: opDispatch, T: sentType, D: d})
	if err != nil {
		return fmt.Errorf("qq: encode sent message: %w", err)
	}
	if err := x.store.InsertInbox(ctx, "message:"+id, f, x.now()); err != nil {
		return err
	}
	select {
	case x.wake <- struct{}{}:
	default:
	}
	return nil
}

// recall withdraws one of the bot's messages; QQ allows it for 2 minutes.
func (x *effects) recall(ctx context.Context, ref otogi.EventRef) error {
	base, err := basePath(ref.Conversation)
	if err != nil {
		return err
	}
	if ref.SourceEvent == "" {
		return fmt.Errorf("qq: recall: no message ID: %w", otogi.ErrInvalid)
	}
	err = x.retry(ctx, func(ctx context.Context) error {
		return x.api.call(ctx, http.MethodDelete, base+"/messages/"+string(ref.SourceEvent), nil, nil)
	})
	return classify(err)
}

// upload uploads media for a message to the conversation and returns its
// file_info. An animated WebP, which QQ refuses, goes as a GIF (sendable).
func (x *effects) upload(ctx context.Context, base string, media otogi.Media) (string, error) {
	media, err := sendable(media)
	if err != nil {
		return "", err
	}
	body := map[string]any{"file_type": fileType(media), "srv_send_msg": false}
	switch {
	case media.Source.Kind == otogi.MediaSourceInline:
		body["file_data"] = base64.StdEncoding.EncodeToString(media.Source.Inline)
	case media.Source.Kind == otogi.MediaSourceExternal && media.Source.URL != "":
		body["url"] = media.Source.URL
	default:
		return "", fmt.Errorf("qq: send %s media: %w", media.Source.Kind, otogi.ErrUnsupported)
	}
	if media.Filename != "" {
		body["file_name"] = media.Filename
	}
	var out struct {
		FileInfo string `json:"file_info"`
	}
	if err := x.retry(ctx, func(ctx context.Context) error { return x.api.call(ctx, http.MethodPost, base+"/files", body, &out) }); err != nil {
		return "", err
	}
	return out.FileInfo, nil
}

func fileType(m otogi.Media) int {
	switch m.Role {
	case otogi.MediaImage, otogi.MediaAnimation, otogi.MediaSticker:
		return 1
	case otogi.MediaVideo:
		return 2
	case otogi.MediaVoice:
		return 3
	}
	return 4
}

// encode turns a message into QQ messages. Text with pictures goes as one
// Markdown message in reading order (markdownMessage); other messages go as
// their text, split where it is too long, then each media part. A reply
// quotes the message it answers.
func (x *effects) encode(ctx context.Context, msg otogi.Message) ([]outgoing, error) {
	if err := msg.Validate(); err != nil {
		return nil, err
	}
	var quote map[string]string
	for _, r := range msg.Relations {
		if r.Kind != otogi.RelationReply || r.Target.SourceEvent == "" {
			continue
		}
		idx, ok, err := x.store.FindRefIdx(ctx, string(r.Target.SourceEvent))
		if err != nil {
			return nil, err
		}
		if ok {
			quote = map[string]string{"message_id": idx}
		}
	}
	parts := inOrder(msg)
	out, ok := markdownMessage(parts)
	if !ok {
		out = split(parts)
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("qq: nothing to send: %w", otogi.ErrInvalid)
	}
	if quote != nil {
		out[0].body["message_reference"] = quote
	}
	return out, nil
}

// markdownMessage is text with pictures as one Markdown message, its parts
// in reading order, or false when the message is not text with pictures,
// its text is too long for one message, or one of its media cannot go
// through the media library. Text the parts run together is one segment.
// The transcript gets the text as written and each picture as its role.
func markdownMessage(parts []otogi.Part) ([]outgoing, bool) {
	var segments []segment
	var echo []string
	var run otogi.RichText
	text, pictures := 0, 0
	flush := func() {
		if strings.TrimSpace(run.String()) != "" {
			_, content, shown := encodeText(&run, true)
			segments = append(segments, segment{markdown: content})
			echo = append(echo, shown)
		}
		run = otogi.RichText{}
	}
	for _, p := range parts {
		switch {
		case p.Kind == otogi.PartText:
			run.Append(p.Text, p.Annotations)
			text += utf8.RuneCountInString(p.Text)
		case p.Media != nil:
			pic, ok := pictureOf(*p.Media)
			if !ok {
				return nil, false
			}
			flush()
			segments = append(segments, segment{picture: &pic})
			echo = append(echo, "["+string(pic.role)+"]")
			pictures++
		}
	}
	flush()
	if pictures == 0 || len(segments) == pictures || text > maxText {
		return nil, false
	}
	body := map[string]any{"msg_type": msgMarkdown, "force_verify_image_resource": true}
	return []outgoing{{body: body, segments: segments, text: strings.Join(echo, "\n")}}, true
}

// split is a message as its text, split where it is too long, then each
// media part.
func split(parts []otogi.Part) []outgoing {
	var text otogi.RichText
	var media []otogi.Media
	for _, p := range parts {
		switch {
		case p.Kind == otogi.PartText:
			text.Append(p.Text, p.Annotations)
		case p.Media != nil:
			media = append(media, *p.Media)
		}
	}
	var out []outgoing
	rest := &text
	for rest.Len() > 0 {
		var first *otogi.RichText
		first, rest = rest.Split(func(prefix string, _ int) bool { return utf8.RuneCountInString(prefix) <= maxText })
		body, content, echo := encodeText(first, false)
		if strings.TrimSpace(content) == "" {
			continue
		}
		out = append(out, outgoing{body: body, text: echo})
	}
	for i := range media {
		out = append(out, outgoing{body: map[string]any{"msg_type": msgMedia}, media: &media[i], text: "[" + string(media[i].Role) + "]"})
	}
	return out
}

// inOrder is a message's parts in reading order: each root, then its
// children, depth first, a part under two parents where it is first
// reached. The message is valid: every part is reached, and no cycle.
func inOrder(msg otogi.Message) []otogi.Part {
	index := make(map[otogi.PartID]int, len(msg.Parts))
	for i, p := range msg.Parts {
		index[p.ID] = i
	}
	out := make([]otogi.Part, 0, len(msg.Parts))
	seen := make(map[otogi.PartID]bool, len(msg.Parts))
	var visit func(otogi.PartID)
	visit = func(id otogi.PartID) {
		if seen[id] {
			return
		}
		seen[id] = true
		p := msg.Parts[index[id]]
		out = append(out, p)
		for _, child := range p.Children {
			visit(child)
		}
	}
	for _, root := range msg.Roots {
		visit(root)
	}
	return out
}

// encodeText renders text as QQ content: plain text when it has no
// formatting and mentions no QQ user, Markdown otherwise, or always when
// asMarkdown, as a stream shows it. In Markdown the text is escaped so it
// shows as written, and a mention of a QQ user becomes the tag QQ makes an
// @ of: in a group only Markdown does (EXO-78). It returns the request's
// body and content, and the text the message becomes in the transcript
// (echo): Markdown neither escaped nor with tags, mentions as their text.
func encodeText(r *otogi.RichText, asMarkdown bool) (body map[string]any, content, echo string) {
	text, annotations := r.String(), r.Annotations()
	formatted := slices.ContainsFunc(annotations, func(a otogi.Annotation) bool { return a.Kind != otogi.AnnotationMention })
	mentions := slices.ContainsFunc(annotations, func(a otogi.Annotation) bool {
		_, ok := userMention(a)
		return ok
	})
	echo = text
	if formatted {
		echo = markdown.Format(text, annotations)
	}
	if !formatted && !mentions && !asMarkdown {
		return map[string]any{"msg_type": msgText, "content": text}, text, echo
	}
	content = markdown.FormatEscaped(text, annotations, userMention)
	return map[string]any{"msg_type": msgMarkdown, "markdown": map[string]string{"content": content}}, content, echo
}

// userMention is the tag of a mention of a QQ user in Markdown.
func userMention(a otogi.Annotation) (string, bool) {
	id, ok := strings.CutPrefix(a.Target, "user:")
	if a.Kind != otogi.AnnotationMention || !ok || id == "" {
		return "", false
	}
	return `<qqbot-at-user id="` + id + `" />`, true
}

// basePath is the API path of a conversation.
func basePath(conversation otogi.ConversationID) (string, error) {
	kind, id, ok := strings.Cut(string(conversation), ":")
	switch {
	case ok && kind == "user" && id != "":
		return "/v2/users/" + id, nil
	case ok && kind == "group" && id != "":
		return "/v2/groups/" + id, nil
	}
	return "", fmt.Errorf("qq: conversation %q: %w", conversation, otogi.ErrInvalid)
}
