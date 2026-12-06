package antigravity

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"syscall"
	"time"
)

// agy server (opt-in with AGY_ENABLE_SHARED_SERVER=1) runs the sessions of
// every agy that starts with that variable set. It publishes its address and
// CSRF token in daemon/cli-server.json, and serves the language server's
// Connect RPCs on 127.0.0.1. argus answers ask_question through it.

const lsService = "/exa.language_server_pb.LanguageServerService/"

// serverInfo is the part of cli-server.json that argus reads.
type serverInfo struct {
	PID       int    `json:"pid"`
	Port      int    `json:"port"`
	CsrfToken string `json:"csrfToken"`
}

func serverInfoPath() (string, error) { return sub(filepath.Join("daemon", "cli-server.json")) }

// readServer returns the running agy server, or false when there is none.
func readServer() (serverInfo, bool) {
	path, err := serverInfoPath()
	if err != nil {
		return serverInfo{}, false
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return serverInfo{}, false
	}
	var info serverInfo
	if err := json.Unmarshal(data, &info); err != nil || info.PID <= 0 || info.Port <= 0 || info.CsrfToken == "" {
		return serverInfo{}, false
	}
	if syscall.Kill(info.PID, 0) != nil {
		return serverInfo{}, false
	}
	return info, true
}

// servesHook reports whether the agy server ran a hook, that is whether the
// hook's session is attached to the server. A session started before the
// server, or without AGY_ENABLE_SHARED_SERVER=1, runs its own hooks.
func servesHook(parentPID int) bool {
	if parentPID <= 0 {
		return false
	}
	info, ok := readServer()
	return ok && info.PID == parentPID
}

var serverHTTP = &http.Client{Timeout: 10 * time.Second}

// call posts a Connect JSON RPC to the server and decodes the reply into out.
func (s serverInfo) call(ctx context.Context, rpc string, in, out any) error {
	body, err := json.Marshal(in)
	if err != nil {
		return err
	}
	url := "http://127.0.0.1:" + strconv.Itoa(s.Port) + lsService + rpc
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("x-antigravity-csrf-token", s.CsrfToken)
	resp, err := serverHTTP.Do(req)
	if err != nil {
		return fmt.Errorf("antigravity: %s: %w", rpc, err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	if err != nil {
		return fmt.Errorf("antigravity: %s: %w", rpc, err)
	}
	if resp.StatusCode != http.StatusOK {
		var cerr struct {
			Message string `json:"message"`
		}
		if json.Unmarshal(data, &cerr) == nil && cerr.Message != "" {
			return fmt.Errorf("antigravity: %s: %s", rpc, cerr.Message)
		}
		return fmt.Errorf("antigravity: %s: HTTP %d", rpc, resp.StatusCode)
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(data, out)
}

type askOption struct {
	ID   string `json:"id"`
	Text string `json:"text"`
}

type askQuestion struct {
	Question      string      `json:"question"`
	Options       []askOption `json:"options,omitempty"`
	IsMultiSelect bool        `json:"isMultiSelect,omitempty"`
}

// askStep is a waiting ask_question step and where it sits in the trajectory.
type askStep struct {
	TrajectoryID string
	StepIndex    int
	Questions    []askQuestion
}

var errNoWaitingQuestion = errors.New("antigravity: the session has no waiting question")

// waitingQuestion returns the conversation's last ask_question step that
// waits for an answer.
func (s serverInfo) waitingQuestion(ctx context.Context, convID string) (askStep, error) {
	var resp struct {
		Steps []struct {
			Type     string `json:"type"`
			Status   string `json:"status"`
			Metadata struct {
				SourceTrajectoryStepInfo struct {
					TrajectoryID string `json:"trajectoryId"`
					StepIndex    int    `json:"stepIndex"`
				} `json:"sourceTrajectoryStepInfo"`
			} `json:"metadata"`
			AskQuestion *struct {
				Questions []askQuestion `json:"questions"`
			} `json:"askQuestion"`
		} `json:"steps"`
	}
	if err := s.call(ctx, "GetCascadeTrajectorySteps", map[string]string{"cascadeId": convID}, &resp); err != nil {
		return askStep{}, err
	}
	for i := len(resp.Steps) - 1; i >= 0; i-- {
		st := resp.Steps[i]
		if st.Type != "CORTEX_STEP_TYPE_ASK_QUESTION" || st.Status != "CORTEX_STEP_STATUS_WAITING" || st.AskQuestion == nil {
			continue
		}
		info := st.Metadata.SourceTrajectoryStepInfo
		if info.TrajectoryID == "" {
			continue
		}
		return askStep{TrajectoryID: info.TrajectoryID, StepIndex: info.StepIndex, Questions: st.AskQuestion.Questions}, nil
	}
	return askStep{}, errNoWaitingQuestion
}

// askResponse is the answer to one question. A question with no selected
// option and no write-in text must be skipped.
type askResponse struct {
	askQuestion
	SelectedOptionIDs []string `json:"selectedOptionIds,omitempty"`
	WriteInResponse   string   `json:"writeInResponse,omitempty"`
	Skipped           bool     `json:"skipped,omitempty"`
}

// answerQuestion answers the waiting step: with responses, or, when
// cancelled, by cancelling ask_question (agy records it as a tool error).
func (s serverInfo) answerQuestion(ctx context.Context, convID string, step askStep, responses []askResponse, cancelled bool) error {
	ask := map[string]any{}
	if cancelled {
		ask["cancelled"] = true
	} else {
		ask["responses"] = responses
	}
	req := map[string]any{
		"cascadeId": convID,
		"interaction": map[string]any{
			"trajectoryId": step.TrajectoryID,
			"stepIndex":    step.StepIndex,
			"askQuestion":  ask,
		},
	}
	return s.call(ctx, "HandleCascadeUserInteraction", req, nil)
}
