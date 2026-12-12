package chat

import (
	"strconv"
	"strings"
	"time"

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
	source   string  // its source ID, to number replies; not written
	replied  string  // the source ID it replies to, "" for none; not written
	quote    *xmlMsg // the message it replies to, when not in the request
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
