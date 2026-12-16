package chat

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/TundraWork/Ex-Otogi/pkg/decision"
	"github.com/TundraWork/Ex-Otogi/pkg/llm"
	mediasvc "github.com/TundraWork/Ex-Otogi/pkg/media"
	"github.com/TundraWork/Ex-Otogi/pkg/otogi"
)

// tank is a photo's description; tankID is the ID of the tank in the first
// message of a test, whose source ID is m1.
var tank = mediasvc.Description{Kind: mediasvc.KindPhoto, Summary: "a tank"}

var tankID = mediaIDOf("m1", 0)

// examiner is an agent that reads descriptions and has examine_media.
func examiner(name string) ProfileConfig {
	return ProfileConfig{Name: name, Keywords: []string{name}, Provider: name, Model: "m", Media: &MediaConfig{AsText: true}}
}

// newExamineHarness starts agents with a fake media service that describes
// "tank" and the stickers of newStickerBox.
func newExamineHarness(t *testing.T, profiles ...ProfileConfig) (*harness, *describer) {
	t.Helper()
	media := newDescriber()
	media.kept["tank"] = tank
	return newHarnessWith(t, map[string]any{mediasvc.Service: media, mediasvc.StickersService: newStickerBox()}, profiles...), media
}

// examining is the model calling examine_media with id and question.
func examining(id, question string) llm.Response {
	args, _ := json.Marshal(map[string]string{"id": id, "question": question})
	return llm.Response{Turn: llm.Turn{Role: llm.RoleModel, Calls: []llm.Call{{ID: "x", Name: examineTool, Args: args}}}, Finish: llm.FinishToolCalls}
}

// offers reports whether req offers the function name.
func offers(req llm.Request, name string) bool {
	for _, spec := range req.Tools {
		if spec.Function != nil && spec.Function.Name == name {
			return true
		}
	}
	return false
}

// toolRecords are the chat.tool records' payloads, in order.
func toolRecords(h *harness) []map[string]any {
	h.host.mu.Lock()
	defer h.host.mu.Unlock()
	var out []map[string]any
	for _, r := range h.host.records {
		if r.Kind == "chat.tool" {
			out = append(out, r.Payload.(map[string]any))
		}
	}
	return out
}

// Every agent is offered examine_media and shown its media's IDs, in the recent chat (both of Alice's pictures), in the message it
// answers, and in what that quotes.
func TestExamineShowsIDs(t *testing.T) {
	h, _ := newExamineHarness(t, examiner("otogi"), examiner("sol"))
	first := h.message("Alice", "", withParts("", photo("tank")))
	h.mustHandle(first)
	quoted := h.message("Alice", "", withParts("", photo("tank")))
	h.mustHandle(quoted)
	asked := h.message("Bob", "otogi which one is it?", withParts("otogi which one is it?", photo("tank")), replyingTo(string(quoted.SourceID)))
	h.mustHandle(asked)
	h.mustHandle(h.message("Bob", "sol which one is it?"))
	req := h.llm["otogi"].requests[0]
	turn := lastUserText(req)
	for _, id := range []string{mediaIDOf(string(first.SourceID), 0), mediaIDOf(string(quoted.SourceID), 0), mediaIDOf(string(asked.SourceID), 0)} {
		if !strings.Contains(turn, `<photo id="`+id+`">a tank</photo>`) {
			t.Errorf("otogi's turn lacks %s: %q", id, turn)
		}
	}
	if !offers(req, examineTool) {
		t.Fatalf("otogi's turn %q, tools %+v", turn, req.Tools)
	}
	req = h.llm["sol"].requests[0]
	turn = lastUserText(req)
	for _, id := range []string{mediaIDOf(string(first.SourceID), 0), mediaIDOf(string(quoted.SourceID), 0), mediaIDOf(string(asked.SourceID), 0)} {
		if !strings.Contains(turn, `<photo id="`+id+`">a tank</photo>`) {
			t.Errorf("sol's turn lacks %s: %q", id, turn)
		}
	}
	if !offers(req, examineTool) {
		t.Fatalf("sol's turn %q, tools %+v", turn, req.Tools)
	}
}

// Judgments are shown no IDs: their input stays as it was.
func TestJudgmentsShowNoIDs(t *testing.T) {
	media := newDescriber()
	media.kept["tank"] = tank
	dec := &decider{scores: map[string]float64{"a1": 0.1}}
	luna := judgedProfile("luna", 0.7)
	luna.Media = &MediaConfig{AsText: true}
	h := newHarnessWith(t, map[string]any{decision.Service: dec, mediasvc.Service: media, mediasvc.StickersService: newStickerBox()}, luna)
	h.mustHandle(h.message("Bob", "", withParts("", photo("tank"))))
	if got := dec.requests[0].State.(judgeState).History[0].Text; got != "[photo: a tank]" {
		t.Fatalf("the judgment saw %q", got)
	}
}

// An agent that reads descriptions names media by its ID, and gets the
// media module's answer back to reply with: from the original the media module keeps, or else fetched again.
func TestExamineAsText(t *testing.T) {
	for _, kept := range []bool{false, true} {
		h, media := newExamineHarness(t, examiner("otogi"))
		media.originals = map[string]bool{"tank": kept}
		h.llm["otogi"].responses = []llm.Response{examining("#"+tankID, "which model?"), answer("A T-72.")}
		h.mustHandle(h.message("Alice", "", withParts("", photo("tank"))))
		h.mustHandle(h.message("Bob", "otogi what tank is that?"))
		want := []examineCall{{name: "tank", question: "which model?"}}
		if !kept {
			want = append(want, examineCall{name: "tank", inline: true, question: "which model?"})
		}
		if got := media.examined; len(got) != len(want) || got[0] != want[0] || got[len(got)-1] != want[len(want)-1] {
			t.Fatalf("kept %v: Examine calls %+v, want %+v", kept, got, want)
		}
		rec := toolRecords(h)
		if len(rec) != 1 || string(rec[0]["result"].(json.RawMessage)) != `{"answer":"tank: which model?"}` {
			t.Fatalf("kept %v: chat.tool %+v", kept, rec)
		}
		if got := h.streams[len(h.streams)-1].final.PlainText(); got != "A T-72." {
			t.Fatalf("kept %v: reply %q", kept, got)
		}
	}
}

// Media in the thread's earlier turns is found by its ID, though the recent
// chat leaves those turns out and it has long left the recent chat.
func TestExamineFindsTheThreadsMedia(t *testing.T) {
	p := examiner("otogi")
	p.Context = ptr(2)
	h, media := newExamineHarness(t, p)
	h.llm["otogi"].responses = []llm.Response{answer("Nice tank!"), examining("#"+tankID, "which model?"), answer("A T-72.")}
	h.mustHandle(h.message("Alice", "otogi look", withParts("otogi look", photo("tank"))))
	first := h.streams[0]
	h.echo(first)
	for range 6 {
		h.mustHandle(h.message("Carol", "lunch?"))
	}
	h.mustHandle(h.message("Alice", "which model is it?", replyingTo(string(first.ref.SourceEvent))))
	if len(media.examined) == 0 || media.examined[0].name != "tank" {
		t.Fatalf("Examine calls %+v", media.examined)
	}
	if rec := toolRecords(h); len(rec) != 1 || rec[0]["error"] != nil {
		t.Fatalf("chat.tool %+v", rec)
	}
}

// A kept sticker is named by its number, and looked at from its picture.
func TestExamineSticker(t *testing.T) {
	h, media := newExamineHarness(t, examiner("otogi"))
	h.llm["otogi"].responses = []llm.Response{examining("sticker 3", "what breed?"), examining("sticker 9", "what breed?"), answer("A shiba.")}
	h.mustHandle(h.message("Bob", "otogi what dog is on sticker 3?"))
	if len(media.examined) != 1 || !media.examined[0].inline || media.examined[0].question != "what breed?" {
		t.Fatalf("Examine calls %+v", media.examined)
	}
	if rec := toolRecords(h); len(rec) != 2 || rec[1]["error"] != "there is no sticker 9" {
		t.Fatalf("chat.tool %+v", rec)
	}
}

// When the agent cannot look, it is told why and what to do instead, and
// the reply goes on.
func TestExamineFailures(t *testing.T) {
	for _, c := range []struct {
		name  string
		id    string
		setup func(*harness, *describer)
		want  string
	}{
		{"not an ID", "photo", nil, `"photo": want the id in the media's element, as "2ce7ad", or "sticker 3"`},
		{"not shown", "#ffffff", nil, "no media #ffffff in this chat's recent messages"},
		{"not fetched", "#" + tankID, func(h *harness, _ *describer) { h.fetchErr = errors.New("404") }, "its original can no longer be fetched; answer from how the chat shows it"},
		{"unavailable", "#" + tankID, func(_ *harness, d *describer) { d.examineErr = otogi.ErrUnavailable }, "the media model is unavailable now; answer from how the chat shows it"},
		{"too long", "#" + tankID, func(_ *harness, d *describer) { d.examineErr = context.DeadlineExceeded }, "looking took too long; answer from how the chat shows it"},
	} {
		h, media := newExamineHarness(t, examiner("otogi"))
		if c.setup != nil {
			c.setup(h, media)
		}
		h.llm["otogi"].responses = []llm.Response{examining(c.id, "which model?"), answer("Some tank.")}
		h.mustHandle(h.message("Alice", "", withParts("", photo("tank"))))
		h.mustHandle(h.message("Bob", "otogi what tank is that?"))
		if rec := toolRecords(h); len(rec) != 1 || rec[0]["error"] != c.want {
			t.Fatalf("%s: chat.tool %+v", c.name, rec)
		}
		if got := h.streams[len(h.streams)-1].final.PlainText(); got != "Some tank." {
			t.Fatalf("%s: reply %q", c.name, got)
		}
	}
}

// The ID is taken as the chat shows it, and with the # it used to have.
func TestExamineTakesTheIDAsShown(t *testing.T) {
	for _, id := range []string{tankID, "#" + tankID} {
		h, media := newExamineHarness(t, examiner("otogi"))
		h.llm["otogi"].responses = []llm.Response{examining(id, "which model?"), answer("A T-72.")}
		h.mustHandle(h.message("Alice", "", withParts("", photo("tank"))))
		h.mustHandle(h.message("Bob", "otogi what tank is that?"))
		rec := toolRecords(h)
		if len(rec) != 1 || rec[0]["error"] != nil || len(media.examined) == 0 || media.examined[0].name != "tank" {
			t.Fatalf("%q: chat.tool %+v, Examine calls %+v", id, rec, media.examined)
		}
	}
}

// ownModel is an agent that sees media with its own model, offered a media
// service that keeps nothing.
func ownModel(name string) ProfileConfig {
	return ProfileConfig{Name: name, Keywords: []string{name}, Provider: name, Model: "m", Media: &MediaConfig{}}
}

// toolResults are the results the agent's model was given in req for its
// calls.
func toolResults(req llm.Request) []llm.Result {
	for i := len(req.Turns) - 1; i >= 0; i-- {
		if req.Turns[i].Role == llm.RoleTool {
			return req.Turns[i].Results
		}
	}
	return nil
}

// asksAboutTank has Alice post a tank and Bob ask otogi about it, which the
// agent answers by examining it, then writing "A T-72.".
func asksAboutTank(h *harness, id string, mods ...func(*otogi.Part)) []llm.Result {
	h.llm["otogi"].responses = []llm.Response{examining(id, "which model?"), answer("A T-72.")}
	p := photo("tank")
	for _, mod := range mods {
		if mod == nil {
			continue
		}
		mod(&p)
	}
	h.mustHandle(h.message("Alice", "", withParts("", p)))
	h.mustHandle(h.message("Bob", "otogi what tank is that?"))
	reqs := h.llm["otogi"].requests
	return toolResults(reqs[len(reqs)-1])
}

// An agent without a media block, and no media module, is offered
// examine_media and given the media itself, fetched again, to see with its
// own model.
func TestExamineOwnModel(t *testing.T) {
	h := newHarnessWith(t, nil, ProfileConfig{Name: "otogi", Keywords: []string{"otogi"}, Provider: "otogi", Model: "m"})
	res := asksAboutTank(h, tankID)
	if len(res) != 1 || res[0].Error != "" || string(res[0].Output) != `{"id":"`+tankID+`"}` || len(res[0].Media) != 1 || string(res[0].Media[0].Source.Inline) != "bytes of tank" {
		t.Fatalf("results %+v", res)
	}
	if got := h.streams[len(h.streams)-1].final.PlainText(); got != "A T-72." {
		t.Fatalf("reply %q", got)
	}
}

// The media the module keeps is what the model is given, and nothing is
// downloaded; media it does not keep, or may not, is fetched again.
func TestExamineOwnModelPrefersKept(t *testing.T) {
	for _, c := range []struct {
		name string
		set  func(*describer)
		want string
	}{
		{"kept", func(d *describer) { d.originals = map[string]bool{"tank": true} }, "kept bytes of tank"},
		{"not kept", func(*describer) {}, "bytes of tank"},
		{"not allowed", func(d *describer) { d.originalErr = mediasvc.ErrNotAllowed }, "bytes of tank"},
	} {
		media := newDescriber()
		c.set(media)
		h := newHarnessWith(t, map[string]any{mediasvc.Service: media, mediasvc.StickersService: newStickerBox()}, ownModel("otogi"))
		res := asksAboutTank(h, tankID)
		if len(res) != 1 || len(res[0].Media) != 1 || string(res[0].Media[0].Source.Inline) != c.want {
			t.Fatalf("%s: results %+v", c.name, res)
		}
	}
}

// When the agent's own model cannot be shown the media, it is told why and
// what to do instead.
func TestExamineOwnModelFailures(t *testing.T) {
	large := func(p *otogi.Part) { p.Media.ByteSize = 21 << 20 }
	voice := func(p *otogi.Part) { p.Media.Transcript = "a tank is coming" }
	for _, c := range []struct {
		name  string
		setup func(*harness, *describer)
		mod   func(*otogi.Part)
		want  string // the error, or else the output
	}{
		// Nothing is downloaded then: fetching would only hide the failure.
		{"another error", func(h *harness, d *describer) {
			d.originalErr, h.fetchErr = errors.New("disk failed"), errors.New("must not be fetched")
		}, nil, "disk failed; answer from how the chat shows it"},
		{"not fetched", func(h *harness, _ *describer) { h.fetchErr = errors.New("404") }, nil, "its original can no longer be fetched; answer from how the chat shows it"},
		{"too large", nil, large, "it is over 20 MB, too large to look at; answer from how the chat shows it"},
		{"transcribed", nil, voice, `{"id":"` + tankID + `","said":"a tank is coming"}`},
	} {
		media := newDescriber()
		media.kept["tank"] = tank
		h := newHarnessWith(t, map[string]any{mediasvc.Service: media, mediasvc.StickersService: newStickerBox()}, ownModel("otogi"))
		if c.setup != nil {
			c.setup(h, media)
		}
		res := asksAboutTank(h, tankID, c.mod)
		if len(res) != 1 || len(res[0].Media) != 0 {
			t.Fatalf("%s: results %+v", c.name, res)
		}
		if got := res[0].Error + string(res[0].Output); got != c.want {
			t.Fatalf("%s: result %q, want %q", c.name, got, c.want)
		}
	}
}

// Media over the limit is called too large however its size becomes known:
// by its fetched bytes when the platform gave no size, or by the original the
// module keeps.
func TestExamineOwnModelTooLarge(t *testing.T) {
	big := make([]byte, 2<<20)
	for _, c := range []struct {
		name  string
		setup func(*harness, *describer)
	}{
		{"fetched", func(h *harness, _ *describer) { h.fetchData = big }},
		{"kept", func(_ *harness, d *describer) { d.originals, d.originalData = map[string]bool{"tank": true}, big }},
	} {
		media := newDescriber()
		media.kept["tank"] = tank
		h := newHarnessConfig(t, map[string]any{mediasvc.Service: media, mediasvc.StickersService: newStickerBox()}, Config{MaxMediaMB: 1, Profiles: []ProfileConfig{ownModel("otogi")}})
		c.setup(h, media)
		res := asksAboutTank(h, tankID)
		if want := "it is over 1 MB, too large to look at; answer from how the chat shows it"; len(res) != 1 || res[0].Error != want {
			t.Fatalf("%s: results %+v, want error %q", c.name, res, want)
		}
	}
}

// A kept sticker is looked at from its picture, by the path its agent is on.
func TestExamineStickerNumber(t *testing.T) {
	h, _ := newExamineHarness(t, ownModel("otogi"))
	h.llm["otogi"].responses = []llm.Response{examining("sticker 3", "what breed?"), examining("sticker 99", "what breed?"), answer("A shiba.")}
	h.mustHandle(h.message("Bob", "otogi what dog is on sticker 3?"))
	res := toolResults(h.llm["otogi"].requests[2])
	if len(res) != 1 || res[0].Error != "there is no sticker 99" {
		t.Fatalf("results %+v", res)
	}
	res = toolResults(h.llm["otogi"].requests[1])
	if len(res) != 1 || len(res[0].Media) != 1 || string(res[0].Media[0].Source.Inline) != "GIF89a 3" {
		t.Fatalf("results %+v", res)
	}
}

// An agent without a media block starts without the stickers service, is not
// told of stickers, and finds none.
func TestExamineWithoutMediaModule(t *testing.T) {
	h := newHarnessWith(t, nil, ProfileConfig{Name: "otogi", Keywords: []string{"otogi"}, Provider: "otogi", Model: "m"})
	h.llm["otogi"].responses = []llm.Response{examining("sticker 3", ""), answer("No.")}
	h.mustHandle(h.message("Bob", "otogi look at sticker 3"))
	req := h.llm["otogi"].requests[0]
	for _, spec := range req.Tools {
		if spec.Function != nil && spec.Function.Name == examineTool && strings.Contains(spec.Function.Description, "sticker") {
			t.Fatalf("description %q", spec.Function.Description)
		}
	}
	if !offers(req, examineTool) {
		t.Fatalf("tools %+v", req.Tools)
	}
	if res := toolResults(h.llm["otogi"].requests[1]); len(res) != 1 || res[0].Error != "there is no sticker 3" {
		t.Fatalf("results %+v", res)
	}
}

// chat.tool records the media a look gave the model by what identifies it,
// not its bytes.
func TestRecordCallMedia(t *testing.T) {
	h := newHarnessWith(t, nil, ProfileConfig{Name: "otogi", Keywords: []string{"otogi"}, Provider: "otogi", Model: "m"})
	asksAboutTank(h, tankID)
	rec := toolRecords(h)
	if len(rec) != 1 {
		t.Fatalf("chat.tool %+v", rec)
	}
	got, _ := json.Marshal(rec[0]["media"])
	sum := sha256.Sum256([]byte("bytes of tank"))
	if want := `[{"bytes":13,"media_type":"","sha256":"` + hex.EncodeToString(sum[:]) + `"}]`; string(got) != want {
		t.Fatalf("media %s, want %s", got, want)
	}
}

// The own-model path needs the question too, and says what it wants.
func TestExamineOwnModelWantsQuestion(t *testing.T) {
	h, _ := newExamineHarness(t, ownModel("otogi"))
	h.llm["otogi"].responses = []llm.Response{examining(tankID, ""), answer("No.")}
	h.mustHandle(h.message("Alice", "", withParts("", photo("tank"))))
	h.mustHandle(h.message("Bob", "otogi what tank is that?"))
	reqs := h.llm["otogi"].requests
	if res := toolResults(reqs[len(reqs)-1]); len(res) != 1 || res[0].Error != "the question is empty" || len(res[0].Media) != 0 {
		t.Fatalf("results %+v", res)
	}

	h, _ = newExamineHarness(t, ownModel("otogi"))
	bad := llm.Response{Turn: llm.Turn{Role: llm.RoleModel, Calls: []llm.Call{{ID: "x", Name: examineTool, Args: json.RawMessage(`[1]`)}}}, Finish: llm.FinishToolCalls}
	h.llm["otogi"].responses = []llm.Response{bad, answer("No.")}
	h.mustHandle(h.message("Bob", "otogi look"))
	reqs = h.llm["otogi"].requests
	if res := toolResults(reqs[len(reqs)-1]); len(res) != 1 || !strings.Contains(res[0].Error, `want {"id": ..., "question": ...}`) {
		t.Fatalf("results %+v", res)
	}
}
