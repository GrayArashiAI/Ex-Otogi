package chat

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/TundraWork/Ex-Otogi/pkg/llm"
	"github.com/TundraWork/Ex-Otogi/pkg/markdown"
	"github.com/TundraWork/Ex-Otogi/pkg/otogi"
)

// Escaping for what people wrote: element text, and attribute values.
var (
	xmlText = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;")
	xmlAttr = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;")
)

// escapedText is annotated text as element text: written as Markdown
// first, as the adapters would write it, then escaped whole, so what a
// mark's target holds (a code block's language, a link's address) is
// escaped too. The part it returns carries no annotations.
func escapedText(text string, annotations []otogi.Annotation) string {
	return xmlText.Replace(markdown.Format(text, annotations))
}

// xmlMsg is one chat message as a model reads it. Only the bot fills its
// fields; body is already escaped.
type xmlMsg struct {
	id       int // its number in the request; 0 writes none
	at       time.Time
	from     string
	by       string // "", "agent", or "bot"
	operator bool
	role     string   // "", "owner", or "admin"
	to       []string // whom the judgment found it talks to
	tag      string   // a memory request's person tag, such as "p1"
	replyTo  int      // the id of the message it replies to; 0 writes none
	answer   bool
	source   string       // its source ID, to number replies; not written
	replied  string       // the source ID it replies to, "" for none; not written
	quote    *xmlMsg      // the message it replies to, when not in the request
	shown    []shownMedia // for a quote, its media as the model got them
	body     otogi.Message
}

// render writes x as <tag …>quote body</tag>; tag is "msg" or "quote".
// dated writes the date even for today; withIDs writes id, reply_to and
// answer, and leaves out the quote of a message that has a reply_to.
func (x xmlMsg) render(tag string, now time.Time, dated, withIDs bool) otogi.Message {
	var b strings.Builder
	b.WriteString("<" + tag)
	attr := func(name, value string) { b.WriteString(" " + name + `="` + xmlAttr.Replace(value) + `"`) }
	isMsg := tag == "msg"
	if withIDs && isMsg && x.id != 0 {
		attr("id", strconv.Itoa(x.id))
	}
	attr("time", xmlTime(x.at, now, dated))
	attr("from", x.from)
	if x.by != "" {
		attr("by", x.by)
	}
	if x.operator {
		attr("operator", "yes")
	}
	if x.role != "" {
		attr("role", x.role)
	}
	if isMsg && len(x.to) > 0 {
		attr("to", strings.Join(x.to, ", "))
	}
	if isMsg && x.tag != "" {
		attr("tag", x.tag)
	}
	if withIDs && isMsg && x.replyTo != 0 {
		attr("reply_to", strconv.Itoa(x.replyTo))
	}
	if withIDs && isMsg && x.answer {
		attr("answer", "yes")
	}
	b.WriteString(">")
	parts := []otogi.Message{otogi.TextMessage(b.String())}
	if x.quote != nil && (!withIDs || x.replyTo == 0) {
		parts = append(parts, x.quote.render("quote", now, dated, false))
	}
	parts = append(parts, x.body, otogi.TextMessage("</"+tag+">"))
	return concat(parts)
}

// concat joins messages end to end: adjacent text parts merge without a
// separator, so the markup around a body reads as written.
func concat(msgs []otogi.Message) otogi.Message {
	var out otogi.Message
	for _, m := range msgs {
		for _, p := range m.Parts {
			if n := len(out.Parts); n > 0 && p.Kind == otogi.PartText && out.Parts[n-1].Kind == otogi.PartText {
				last := &out.Parts[n-1]
				base := len(last.Text)
				last.Text += p.Text
				for _, an := range p.Annotations {
					an.Offset += base
					last.Annotations = append(last.Annotations, an)
				}
				continue
			}
			p.ID = otogi.PartID("p" + strconv.Itoa(len(out.Parts)))
			p.Annotations = append([]otogi.Annotation(nil), p.Annotations...)
			out.Parts = append(out.Parts, p)
			out.Roots = append(out.Roots, p.ID)
		}
		out.Relations = append(out.Relations, m.Relations...)
	}
	return out
}

// xmlTime is when as a message's time attribute: "15:04" on now's local
// date, "2006-01-02 15:04" otherwise or when dated.
func xmlTime(when, now time.Time, dated bool) string {
	when, now = when.In(time.Local), now.In(time.Local)
	if !dated && when.YearDay() == now.YearDay() && when.Year() == now.Year() {
		return when.Format("15:04")
	}
	return when.Format("2006-01-02 15:04")
}

// renderStored writes the messages of the user turn a thread keeps: each with
// its date, none numbered, as the chat they came with is not kept.
func renderStored(msgs []xmlMsg) otogi.Message {
	var parts []otogi.Message
	for i, x := range msgs {
		if i > 0 {
			parts = append(parts, otogi.TextMessage("\n"))
		}
		parts = append(parts, x.render("msg", time.Time{}, true, false))
	}
	return concat(parts)
}

// chatXML is the chat a reply's request shows: the recent messages
// before those to answer, those to answer with the messages between
// them, and those sent after.
type chatXML struct{ before, answer, after []xmlMsg }

// number gives every message its id, before, answer, then after, from 1,
// and each reply its reply_to when the message it replies to is among them.
func (c *chatXML) number() {
	lists := [][]xmlMsg{c.before, c.answer, c.after}
	ids := map[string]int{}
	n := 0
	for _, list := range lists {
		for i := range list {
			n++
			list[i].id = n
			ids[list[i].source] = n
		}
	}
	for _, list := range lists {
		for i := range list {
			if list[i].replied != "" {
				list[i].replyTo = ids[list[i].replied]
			}
		}
	}
}

// render writes <chat>, <after> and <answer>, leaving out empty ones;
// answer="yes" marks the messages to answer when <answer> holds others too.
func (c chatXML) render(now time.Time) otogi.Message {
	answer := slices.Clone(c.answer)
	if !slices.ContainsFunc(answer, func(x xmlMsg) bool { return !x.answer }) {
		for i := range answer {
			answer[i].answer = false
		}
	}
	var parts []otogi.Message
	section := func(tag string, msgs []xmlMsg) {
		if len(msgs) == 0 {
			return
		}
		if len(parts) > 0 {
			parts = append(parts, otogi.TextMessage("\n"))
		}
		parts = append(parts, otogi.TextMessage("<"+tag+">"))
		for _, x := range msgs {
			parts = append(parts, otogi.TextMessage("\n"), x.render("msg", now, false, true))
		}
		parts = append(parts, otogi.TextMessage("\n</"+tag+">"))
	}
	section("chat", c.before)
	section("after", c.after)
	section("answer", answer)
	return concat(parts)
}

// roles reports whether any message or quote shows a role.
func (c chatXML) roles() bool {
	for _, list := range [][]xmlMsg{c.before, c.answer, c.after} {
		if slices.ContainsFunc(list, func(x xmlMsg) bool { return x.role != "" || x.quote != nil && x.quote.role != "" }) {
			return true
		}
	}
	return false
}

// roleAttr is a role attribute in an element of the bot's. What people
// wrote is escaped, so every < in a user turn opens one of the bot's
// elements, and no attribute value holds a ".
var roleAttr = regexp.MustCompile(`<[a-z]+[^<>]* role="`)

// showsRole reports whether a stored turn of the thread shows a role. Only
// user turns are the bot's XML: the agent's own turns are what it wrote.
func showsRole(t llm.Turn) bool {
	return t.Role == llm.RoleUser && roleAttr.MatchString(t.Content.PlainText())
}
