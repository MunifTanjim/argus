package antigravity

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"testing"

	"github.com/MunifTanjim/argus/internal/api"
	"github.com/MunifTanjim/argus/internal/registry"
	"github.com/MunifTanjim/argus/internal/session"
)

// writeServerInfo publishes a fake agy server at port, run by this process.
func writeServerInfo(t *testing.T, port int) {
	t.Helper()
	path, err := serverInfoPath()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(map[string]any{"pid": os.Getpid(), "port": port, "csrfToken": "tok"})
	if err := os.WriteFile(path, b, 0o600); err != nil {
		t.Fatal(err)
	}
}

func askHook(t *testing.T, event string, parentPID int) HookEvent {
	t.Helper()
	payload, err := json.Marshal(map[string]any{
		"conversationId": "conv-q",
		"toolCall": map[string]any{
			"name": "ask_question",
			"args": map[string]any{"questions": []map[string]any{
				{"question": "Pick fruits", "options": []string{"Apple", "Banana"}, "is_multi_select": true},
				{"question": "Pick a size", "options": []string{"Small", "Large"}},
			}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	return HookEvent{Agent: Agent, Event: event, TmuxPane: "%4", Payload: payload, ParentPID: parentPID}
}

func TestAskQuestionHookWithoutServerShowsTerminalCard(t *testing.T) {
	setupHome(t)
	reg := registry.New()
	s, _ := ProcessHook(reg, askHook(t, "PreToolUse", os.Getpid()))
	if s.Status != session.StatusAwaitingInput {
		t.Errorf("status = %q; want awaiting_input", s.Status)
	}
	if s.Interaction == nil || s.Interaction.Kind != session.InteractionTerminal || !s.Interaction.AgentOpened {
		t.Fatalf("interaction = %+v; want an agent-opened terminal card", s.Interaction)
	}
	if s.Interaction.Title != "2 questions" {
		t.Errorf("title = %q; want \"2 questions\"", s.Interaction.Title)
	}
}

func TestAskQuestionHookFromOtherProcessShowsTerminalCard(t *testing.T) {
	setupHome(t)
	writeServerInfo(t, 1)
	reg := registry.New()
	// The session runs its own hooks: it is not attached to the server.
	s, _ := ProcessHook(reg, askHook(t, "PreToolUse", os.Getpid()+1))
	if s.Interaction == nil || s.Interaction.Kind != session.InteractionTerminal {
		t.Fatalf("interaction = %+v; want a terminal card", s.Interaction)
	}
}

func TestAskQuestionHookFromServerShowsQuestion(t *testing.T) {
	setupHome(t)
	writeServerInfo(t, 1)
	reg := registry.New()
	s, _ := ProcessHook(reg, askHook(t, "PreToolUse", os.Getpid()))
	ix := s.Interaction
	if ix == nil || ix.Kind != session.InteractionQuestion || !ix.AllowUnanswered {
		t.Fatalf("interaction = %+v; want a skippable question", ix)
	}
	want := []session.QuestionSpec{
		{Question: "Pick fruits", Options: []string{"Apple", "Banana"}, MultiSelect: true},
		{Question: "Pick a size", Options: []string{"Small", "Large"}},
	}
	if !reflect.DeepEqual(ix.Questions, want) {
		t.Errorf("questions = %+v; want %+v", ix.Questions, want)
	}

	s, _ = ProcessHook(reg, askHook(t, "PostToolUse", os.Getpid()))
	if s.Status != session.StatusWorking || s.Interaction != nil {
		t.Errorf("after PostToolUse: status = %q, interaction = %+v; want working and none", s.Status, s.Interaction)
	}
}

func TestOtherToolHookIsIgnored(t *testing.T) {
	setupHome(t)
	reg := registry.New()
	ProcessHook(reg, HookEvent{Agent: Agent, Event: "Stop", TmuxPane: "%4", Env: map[string]string{"ANTIGRAVITY_CONVERSATION_ID": "conv-q"}})
	payload, _ := json.Marshal(map[string]any{"conversationId": "conv-q", "toolCall": map[string]any{"name": "run_command"}})
	s, _ := ProcessHook(reg, HookEvent{Agent: Agent, Event: "PreToolUse", TmuxPane: "%4", Payload: payload})
	if s.Status != session.StatusAwaitingInput || s.Interaction == nil || s.Interaction.Kind != session.InteractionIdle {
		t.Errorf("status = %q, interaction = %+v; want the idle prompt unchanged", s.Status, s.Interaction)
	}
}

func TestAskResponses(t *testing.T) {
	qs := []askQuestion{
		{Question: "Pick fruits", Options: []askOption{{"1", "Apple"}, {"2", "Banana"}, {"3", "Cherry"}}, IsMultiSelect: true},
		{Question: "Pick a size", Options: []askOption{{"1", "Small"}, {"2", "Large"}}},
		{Question: "Pick a pet", Options: []askOption{{"1", "Cat"}}},
	}
	got := askResponses(qs, map[string]any{
		"Pick fruits": []any{"Apple", "Cherry", "Kiwi"},
		"Pick a size": "Huge",
	})
	if !reflect.DeepEqual(got[0].SelectedOptionIDs, []string{"1", "3"}) || got[0].WriteInResponse != "Kiwi" || got[0].Skipped {
		t.Errorf("multi-select = %+v; want ids 1,3 and write-in Kiwi", got[0])
	}
	if got[1].SelectedOptionIDs != nil || got[1].WriteInResponse != "Huge" || got[1].Skipped {
		t.Errorf("write-in = %+v; want write-in Huge", got[1])
	}
	if !got[2].Skipped {
		t.Errorf("unanswered = %+v; want skipped", got[2])
	}
}

// fakeServer serves the two RPCs Respond uses and records the answer.
func fakeServer(t *testing.T) (answer *map[string]any) {
	t.Helper()
	answer = new(map[string]any)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("x-antigravity-csrf-token") != "tok" {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = io.WriteString(w, `{"code":"unauthenticated","message":"missing CSRF token"}`)
			return
		}
		switch r.URL.Path {
		case lsService + "GetCascadeTrajectorySteps":
			_, _ = io.WriteString(w, `{"steps":[
				{"type":"CORTEX_STEP_TYPE_USER_INPUT","status":"CORTEX_STEP_STATUS_DONE"},
				{"type":"CORTEX_STEP_TYPE_ASK_QUESTION","status":"CORTEX_STEP_STATUS_WAITING",
				 "metadata":{"sourceTrajectoryStepInfo":{"trajectoryId":"traj","stepIndex":2}},
				 "askQuestion":{"questions":[{"question":"Pick a color","options":[{"id":"1","text":"Red"},{"id":"2","text":"Blue"}]}]}}]}`)
		case lsService + "HandleCascadeUserInteraction":
			_ = json.NewDecoder(r.Body).Decode(answer)
			_, _ = io.WriteString(w, `{}`)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	_, port, _ := net.SplitHostPort(srv.Listener.Addr().String())
	n, _ := strconv.Atoi(port)
	writeServerInfo(t, n)
	return answer
}

func questionSession() session.Session {
	return session.Session{
		AgentSessionID: "conv-q",
		Interaction:    &session.Interaction{Kind: session.InteractionQuestion},
	}
}

func TestRespondAnswersThroughServer(t *testing.T) {
	setupHome(t)
	answer := fakeServer(t)
	err := agAdapter{}.Respond(context.Background(), questionSession(), api.RespondParams{Answers: map[string]any{"Pick a color": "Blue"}})
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(*answer)
	want := `{"cascadeId":"conv-q","interaction":{"askQuestion":{"responses":[{"options":[{"id":"1","text":"Red"},{"id":"2","text":"Blue"}],"question":"Pick a color","selectedOptionIds":["2"]}]},"stepIndex":2,"trajectoryId":"traj"}}`
	if string(b) != want {
		t.Errorf("answer =\n%s\nwant\n%s", b, want)
	}
}

func TestRespondCancelCancelsQuestion(t *testing.T) {
	setupHome(t)
	answer := fakeServer(t)
	for _, action := range []string{"cancel", "chat"} {
		if err := (agAdapter{}).Respond(context.Background(), questionSession(), api.RespondParams{QuestionAction: action}); err != nil {
			t.Fatal(err)
		}
		ix := (*answer)["interaction"].(map[string]any)["askQuestion"]
		if !reflect.DeepEqual(ix, map[string]any{"cancelled": true}) {
			t.Errorf("%s: askQuestion = %v; want cancelled", action, ix)
		}
	}
}

func TestRespondWithoutServerFails(t *testing.T) {
	setupHome(t)
	if err := (agAdapter{}).Respond(context.Background(), questionSession(), api.RespondParams{}); err == nil {
		t.Error("Respond with no agy server: want an error")
	}
	sess := questionSession()
	sess.Interaction.Kind = session.InteractionTerminal
	fakeServer(t)
	if err := (agAdapter{}).Respond(context.Background(), sess, api.RespondParams{}); err == nil {
		t.Error("Respond to a terminal card: want an error")
	}
}
