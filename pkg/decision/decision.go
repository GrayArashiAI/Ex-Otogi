// Package decision is the contract between modules and the decision
// service: yes/no questions and scores about a state, answered with
// calibrated probabilities. The decision module provides it as Service; a
// module that asks lists Service in its descriptor's Requires and looks it
// up with otogi.Lookup[Decider]. The decision module asks a Provider, one the
// Models section sets, such as TypeSafe's Jev.
package decision

import (
	"context"
	"encoding/json"
	"strconv"

	"github.com/TundraWork/Ex-Otogi/pkg/llm"
)

// Service is the name the decision service is provided under.
const Service = "decision"

// Decider answers yes/no questions and scores about a state. It is safe for
// concurrent use and records every request in the event log.
type Decider interface {
	// Decide sends one request. Errors wrap otogi.ErrInvalid when the
	// request is malformed or rejected, and otogi.ErrUnavailable for
	// timeouts, rate limits, and outages; it does not retry. Callers treat
	// an error as "no decision", never as "no".
	Decide(ctx context.Context, req Request) (Answers, error)
}

// Request is the state and the questions asked about it.
type Request struct {
	// State is sent as JSON; questions refer to its fields.
	State any
	// Questions are keyed by IDs the caller chooses; at least one.
	Questions map[string]Question
}

// Question is a yes/no question, or, with Levels, a score: how far the
// state goes among situations. A score suits a question of degree, such as
// how much a message gives an agent to add; a yes/no question one with an
// answer, such as whether a message is talking to it. Asked of degree, a
// yes/no question is answered with how sure the model is, which differs
// from model to model: on Eku's chats, the chime thresholds passing as many
// messages for Jev and Gemini Decision were 0.34 apart asked yes/no, and
// about 0.05 asked as a score (EXO-86).
type Question struct {
	// Instructions is the whole question, as text. It names what in the
	// state it is about, such as which message to judge.
	Instructions string
	// Criteria, if set, says what counts as yes and as no, for a yes/no
	// question only.
	Criteria *Criteria
	// Levels, if set, make the question a score: the situations it rates
	// the state among, lowest first, at least two. The first is the
	// situation without what the question asks about, such as nothing to
	// add; the answer is how likely the state is past it, as Score reads it.
	Levels []string
}

// Criteria describes the two answers.
type Criteria struct {
	True  string
	False string
}

// Answers maps question IDs to their answers: for a yes/no question, the
// probability that the answer is yes; for a score, the probability that the
// state is past the first level, as Score reads it. A question the service
// did not answer is missing.
type Answers map[string]float64

// Score reads a score's answer from a provider's probabilities of its
// levels, keyed by their numbers from "0": how likely the state is past the
// first level. ok is false unless there is a probability between 0 and 1
// for each of the levels and no other, summing above 0: the question is
// then unanswered. The further levels tell the model what counts but are
// not weighed by their number: models put most of the probability on one
// level, so a weighted level gathers at the levels' own numbers. On Eku's
// 290 live chimes of 2026-12-01 and 12-02, from passing 30% to 15%, Gemini
// Decision's weighted level moved 0.045; past the first level, 0.073.
func Score(probabilities map[string]float64, levels int) (score float64, ok bool) {
	if len(probabilities) != levels {
		return 0, false
	}
	var total, past float64
	for level := range levels {
		p, found := probabilities[strconv.Itoa(level)]
		if !found || !(p >= 0 && p <= 1) {
			return 0, false
		}
		total += p
		if level > 0 {
			past += p
		}
	}
	if total <= 0 {
		return 0, false
	}
	return past / total, true
}

// Provider is a service that answers requests with the decision models it
// offers. The decision module asks one; other modules ask the module.
type Provider interface {
	// Decide sends one request to model. Errors wrap otogi.ErrInvalid or
	// otogi.ErrUnavailable as Decider's do; it does not retry. The
	// exchange is what was sent and received, for the record, on error as
	// on success, as far as the request got.
	Decide(ctx context.Context, model string, req Request) (Answers, Exchange, error)
	// ListDecisionModels lists the decision models the provider offers.
	ListDecisionModels(ctx context.Context) ([]llm.Model, error)
}

// Exchange is what a Provider sent and received, for the record.
type Exchange struct {
	// Model is the model that answered, as the provider names it (Jev
	// answers jev-latest with its version, such as jev-1.14.0), else the
	// one asked for.
	Model string
	// State is the state as sent.
	State json.RawMessage
	// Questions are the questions as sent, in the provider's shape, keyed
	// by the caller's IDs.
	Questions any
	// IDs is the ID each question was sent under, by the caller's ID; nil
	// when they were sent as they are.
	IDs map[string]string
	// Usage is what the request used, as the provider reports it.
	Usage Usage
	// RequestID is the provider's ID of the request, when it gives one.
	RequestID string
	// Reply is the provider's reply as it came, on success and on error.
	Reply []byte
	// Status is the HTTP status the provider answered.
	Status int
}

// Usage is what a request used.
type Usage struct {
	InputTokens  int `json:"input_tokens"`
	OutputTokens int `json:"output_tokens"`
}
