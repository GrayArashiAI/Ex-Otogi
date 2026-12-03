package cardimage

import "github.com/TundraWork/Ex-Otogi/pkg/otogi"

// QuoteList is the allowlist of the chats where a card module's cards
// quote the message they answer, declared when its quote setting is
// "listed".
const QuoteList = "quotes"

// QuoteAllowlists is the allowlist a card module declares for its quote
// setting: QuoteList when it is "listed", titled after the module, and none
// otherwise.
func QuoteAllowlists(quote, title string) []otogi.AllowlistSpec {
	if quote != "listed" {
		return nil
	}
	return []otogi.AllowlistSpec{{Name: QuoteList, Title: title + " quotes", Description: "Cards quote the message they answer here."}}
}

// CardRelations are the relations of a card answering e: a reply, which
// quotes e, unless the quote setting says the card does not quote there.
// Without one the card is still sent in answer to e, which the effect's
// origin carries.
func CardRelations(host otogi.Host, quote string, e otogi.Event) []otogi.Relation {
	switch quote {
	case "never":
		return nil
	case "listed":
		if !host.Allowed(QuoteList, e.ChatKey()) {
			return nil
		}
	}
	return []otogi.Relation{{Kind: otogi.RelationReply, Target: e.Ref()}}
}
