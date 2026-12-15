package claudecode

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/MunifTanjim/argus/internal/adapter"
	"github.com/MunifTanjim/argus/internal/api"
	"github.com/MunifTanjim/argus/internal/modbridge"
	"github.com/MunifTanjim/argus/internal/session"
)

var _ adapter.ImagePrompter = (*ccAdapter)(nil)

// Vars so tests can shorten them.
var (
	// imageAttachTimeout is how long Claude gets to turn pasted paths into attachments.
	imageAttachTimeout = 15 * time.Second
	// imageBoxPoll is how often the input box is read while waiting for attachments.
	imageBoxPoll = 50 * time.Millisecond
	// imageEnterDelay separates the fill from the Enter, so Claude has rendered the text.
	imageEnterDelay = 75 * time.Millisecond
	// imageSendTimeout bounds the steps before the Enter: hold, attach and fill.
	// With imageReleaseTimeout or imageSubmittedTimeout after it, a send ends
	// before the client's 30 s callTimeout, so the client never gives up on a
	// prompt Claude took.
	imageSendTimeout = 22 * time.Second
	// imageReleaseTimeout bounds the release that puts the draft back.
	imageReleaseTimeout = 5 * time.Second
	// imageSubmittedTimeout bounds the check, after the Enter, that Claude took
	// the images; the mod waits up to 3 s for the submit.
	imageSubmittedTimeout = 5 * time.Second
)

// imageMarker is an "[Image #N]" marker: in Claude's box N is Claude's number,
// in a prompt's text it counts from 1 into the paths.
var imageMarker = regexp.MustCompile(`\[Image #(\d+)\]`)

// CanAttachImage reports whether the session can take a prompt with images:
// it has a pane to paste into and a connected mod that runs every command the
// flow uses.
func (a *ccAdapter) CanAttachImage(s session.Session) bool {
	if a.bridge == nil || !s.Controllable() || s.AgentSessionID == "" || !a.bridge.Reachable(s.AgentSessionID) {
		return false
	}
	for _, k := range []string{modbridge.KindRead, modbridge.KindHold, modbridge.KindRelease, modbridge.KindSubmitted, modbridge.KindFill} {
		if !a.bridge.Runs(s.AgentSessionID, k) {
			return false
		}
	}
	return true
}

// boxImageNumbers returns Claude's image numbers in the input box, in order.
func boxImageNumbers(box string) []int {
	var nums []int
	for _, m := range imageMarker.FindAllStringSubmatch(box, -1) {
		n, err := strconv.Atoi(m[1])
		if err == nil {
			nums = append(nums, n)
		}
	}
	return nums
}

// mapMarkers rewrites the prompt's "[Image #k]" markers, 1 <= k <= len(claude),
// to Claude's numbers, claude[k-1]. A marker may repeat; every image must be
// marked. Other "[Image #N]" text is left as is.
func mapMarkers(text string, claude []int) (string, error) {
	seen := make([]bool, len(claude))
	out := imageMarker.ReplaceAllStringFunc(text, func(m string) string {
		k, err := strconv.Atoi(imageMarker.FindStringSubmatch(m)[1])
		if err != nil || k < 1 || k > len(claude) {
			return m
		}
		seen[k-1] = true
		return fmt.Sprintf("[Image #%d]", claude[k-1])
	})
	for i, ok := range seen {
		if !ok {
			return "", fmt.Errorf("image %d is not marked in the prompt", i+1)
		}
	}
	return out, nil
}

// SendImagePrompt pastes the image paths into Claude's input box, which turns
// them into attachments, fills the text with Claude's image numbers in place of
// the prompt's, and presses Enter. Before the Enter, any failure after the hold
// puts the user's draft back.
func (a *ccAdapter) SendImagePrompt(ctx context.Context, pane adapter.ImagePane, sess session.Session, text string, paths []string) (string, error) {
	if sess.InteractionPending() {
		return "", fmt.Errorf("%s: %w", sess.ID, api.ErrSessionBusy)
	}
	if _, err := mapMarkers(text, make([]int, len(paths))); err != nil {
		return "", fmt.Errorf("%s: %w", sess.ID, err)
	}
	sendCtx, cancel := context.WithTimeout(ctx, imageSendTimeout)
	defer cancel()
	timedOut := func(err error) error {
		if ctx.Err() == nil && errors.Is(sendCtx.Err(), context.DeadlineExceeded) {
			return fmt.Errorf("%s: claude did not take the images within %s", sess.ID, imageSendTimeout)
		}
		return err
	}

	ran, err := a.sendMod(sendCtx, sess, modbridge.Command{Kind: modbridge.KindHold})
	if err != nil {
		return "", timedOut(err)
	}
	if !ran {
		// The mod puts the draft back once the hold runs: a release now could
		// run first and lose it.
		return "", fmt.Errorf("%s: claude did not set the draft aside in time", sess.ID)
	}

	filled, err := a.attachAndFill(sendCtx, pane, sess, text, paths)
	if err == nil {
		time.Sleep(imageEnterDelay)
		err = sendCtx.Err()
	}
	if err == nil {
		err = pane.SendKeys(sendCtx, sess.Tmux.PaneID, "Enter")
	}
	if err != nil {
		a.release(sess)
		return "", timedOut(err)
	}

	n := -1
	subCtx, cancelSub := context.WithTimeout(ctx, imageSubmittedTimeout)
	defer cancelSub()
	if data, err := a.requestMod(subCtx, sess, modbridge.Command{Kind: modbridge.KindSubmitted, Text: filled}); err == nil {
		var res struct {
			Images int `json:"images"`
		}
		if json.Unmarshal(data, &res) == nil {
			n = res.Images
		}
	}
	if n < len(paths) {
		return fmt.Sprintf("Claude confirmed %d of %d images", max(n, 0), len(paths)), nil
	}
	return "", nil
}

// attachAndFill returns the text it filled, Claude's numbers in place of the prompt's.
func (a *ccAdapter) attachAndFill(ctx context.Context, pane adapter.ImagePane, sess session.Session, text string, paths []string) (string, error) {
	paneID := sess.Tmux.PaneID
	if err := a.PrepareTextInput(ctx, pane, paneID); err != nil {
		return "", err
	}
	if err := pane.PasteBuffer(ctx, paneID, strings.Join(paths, " ")); err != nil {
		return "", err
	}
	nums, err := a.awaitAttached(ctx, sess, paths)
	if err != nil {
		return "", err
	}
	mapped, err := mapMarkers(text, nums)
	if err != nil {
		return "", fmt.Errorf("%s: %w", sess.ID, err)
	}
	ran, err := a.sendMod(ctx, sess, modbridge.Command{Kind: modbridge.KindFill, Text: mapped})
	if err != nil {
		return "", err
	}
	if !ran {
		return "", fmt.Errorf("%s: claude did not fill the input in time", sess.ID)
	}
	return mapped, nil
}

// awaitAttached polls Claude's input box until each pasted path has become an
// image attachment, and returns the numbers Claude gave them.
func (a *ccAdapter) awaitAttached(ctx context.Context, sess session.Session, paths []string) ([]int, error) {
	deadline := time.NewTimer(imageAttachTimeout)
	defer deadline.Stop()
	tick := time.NewTicker(imageBoxPoll)
	defer tick.Stop()
	for {
		data, err := a.requestMod(ctx, sess, modbridge.Command{Kind: modbridge.KindRead})
		if err != nil {
			return nil, err
		}
		var box struct {
			Text string `json:"text"`
		}
		if err := json.Unmarshal(data, &box); err != nil {
			return nil, fmt.Errorf("claude draft: %w", err)
		}
		for _, p := range paths {
			if strings.Contains(box.Text, p) {
				return nil, fmt.Errorf("%s: %w", sess.ID, api.ErrImageNotAttached)
			}
		}
		if nums := boxImageNumbers(box.Text); len(nums) == len(paths) {
			return nums, nil
		}
		select {
		case <-tick.C:
		case <-deadline.C:
			return nil, fmt.Errorf("%s: %w", sess.ID, api.ErrImageNotAttached)
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

// release puts the user's draft back, whatever state the flow stopped in. It
// outlives a cancelled ctx and ignores its own failure: the flow's error is the
// one to report.
func (a *ccAdapter) release(sess session.Session) {
	ctx, cancel := context.WithTimeout(context.Background(), imageReleaseTimeout)
	defer cancel()
	_, _ = a.sendMod(ctx, sess, modbridge.Command{Kind: modbridge.KindRelease})
}

// requestMod is the data-carrying counterpart of sendMod.
func (a *ccAdapter) requestMod(ctx context.Context, sess session.Session, cmd modbridge.Command) (json.RawMessage, error) {
	if a.bridge == nil || sess.AgentSessionID == "" {
		return nil, fmt.Errorf("%s: %w", sess.ID, api.ErrNoTerminalControl)
	}
	data, err := a.bridge.Request(ctx, sess.AgentSessionID, cmd)
	return data, a.mapModErr(sess, err)
}

// mapModErr maps the bridge's and the mod's refusals to api errors.
func (a *ccAdapter) mapModErr(sess session.Session, err error) error {
	switch {
	case errors.Is(err, modbridge.ErrUnreachable), errors.Is(err, modbridge.ErrUnsupported):
		return fmt.Errorf("%s: %w", sess.ID, api.ErrNoTerminalControl)
	case errors.Is(err, modbridge.ErrBusy):
		return fmt.Errorf("%s: %w", sess.ID, api.ErrSessionBusy)
	case errors.Is(err, modbridge.ErrHeld):
		return fmt.Errorf("%s: %w", sess.ID, api.ErrInputHeld)
	case errors.Is(err, modbridge.ErrDraftImages):
		return fmt.Errorf("%s: %w", sess.ID, api.ErrDraftHasImages)
	}
	return err
}
