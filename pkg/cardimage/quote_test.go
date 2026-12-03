package cardimage

import (
	"testing"

	"github.com/TundraWork/Ex-Otogi/pkg/otogi"
)

// quotesHost has the chats on a module's Quotes list.
type quotesHost struct {
	otogi.Host
	quotes map[string]bool
}

func (h quotesHost) Allowed(list, chat string) bool { return list == QuoteList && h.quotes[chat] }

func TestCardRelations(t *testing.T) {
	h := quotesHost{quotes: map[string]bool{"qq:group:G1": true}}
	event := func(chat string) otogi.Event {
		return otogi.Event{Platform: "qq", Account: "bot", Conversation: otogi.Conversation{ID: otogi.ConversationID(chat)}, SourceID: "m1"}
	}
	for _, c := range []struct {
		quote, chat string
		quotes      bool
	}{
		{"", "group:G2", true},
		{"always", "group:G2", true},
		{"never", "group:G1", false},
		{"listed", "group:G1", true},
		{"listed", "group:G2", false},
	} {
		e := event(c.chat)
		rel := CardRelations(h, c.quote, e)
		switch {
		case !c.quotes && rel != nil:
			t.Errorf("quote %q in %s: relations %+v, want none", c.quote, c.chat, rel)
		case c.quotes && (len(rel) != 1 || rel[0].Kind != otogi.RelationReply || rel[0].Target.SourceEvent != "m1" || rel[0].Target.Conversation != e.Conversation.ID):
			t.Errorf("quote %q in %s: relations %+v, want a reply to %+v", c.quote, c.chat, rel, e.Ref())
		}
	}
}

func TestQuoteAllowlists(t *testing.T) {
	for _, quote := range []string{"", "always", "never"} {
		if lists := QuoteAllowlists(quote, "Bilibili"); lists != nil {
			t.Errorf("quote %q: lists %+v, want none", quote, lists)
		}
	}
	lists := QuoteAllowlists("listed", "Bilibili")
	if len(lists) != 1 || lists[0].Name != QuoteList || lists[0].Title != "Bilibili quotes" || lists[0].Description == "" {
		t.Fatalf("listed: lists %+v, want the Bilibili quotes list", lists)
	}
}
