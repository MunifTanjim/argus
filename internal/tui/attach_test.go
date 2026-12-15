package tui

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"

	tea "charm.land/bubbletea/v2"
	xansi "github.com/charmbracelet/x/ansi"

	"github.com/MunifTanjim/argus/internal/api"
	"github.com/MunifTanjim/argus/internal/session"
)

// attachClient answers file.upload with ids u1, u2, … and sessions.input with
// the queued errors, then warning.
type attachClient struct {
	recordingClient
	mu        sync.Mutex
	uploads   int
	uploadErr error
	inputErrs []error
	warning   string
	inputs    []api.InputParams
}

func (c *attachClient) Call(method string, params, out any) error {
	_ = c.recordingClient.Call(method, params, out)
	c.mu.Lock()
	defer c.mu.Unlock()
	switch method {
	case api.MethodFileUpload:
		if _, ok := params.(api.FileUploadParams); !ok {
			return fmt.Errorf("file.upload params are %T, want api.FileUploadParams", params)
		}
		if c.uploadErr != nil {
			return c.uploadErr
		}
		c.uploads++
		out.(*api.FileUploadResult).ID = fmt.Sprintf("u%d", c.uploads)
	case api.MethodSessionInput:
		c.inputs = append(c.inputs, params.(api.InputParams))
		if len(c.inputErrs) > 0 {
			err := c.inputErrs[0]
			c.inputErrs = c.inputErrs[1:]
			return err
		}
		if r, ok := out.(*api.InputResult); ok {
			r.Warning = c.warning
		}
	}
	return nil
}

func (c *attachClient) lastInput(t *testing.T) api.InputParams {
	t.Helper()
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.inputs) == 0 {
		t.Fatal("no sessions.input call")
	}
	return c.inputs[len(c.inputs)-1]
}

// fakeClipboard makes readClipboardImage return data and err, counting calls,
// and the clipboard text empty.
func fakeClipboard(t *testing.T, data []byte, err error) *int {
	t.Helper()
	calls := new(int)
	old := readClipboardImage
	readClipboardImage = func(context.Context) ([]byte, error) {
		*calls++
		return data, err
	}
	t.Cleanup(func() { readClipboardImage = old })
	fakeClipText(t, "", nil)
	return calls
}

// fakeClipText makes readClipboardText return text and err.
func fakeClipText(t *testing.T, text string, err error) {
	t.Helper()
	old := readClipboardText
	readClipboardText = func() (string, error) { return text, err }
	t.Cleanup(func() { readClipboardText = old })
}

// attachModel is a focused input of a session that takes images.
func attachModel(t *testing.T) (model, *attachClient) {
	t.Helper()
	m := sessionModel(nil)
	rc := &attachClient{}
	m.client = rc
	s := m.sessions["s1"]
	s.CanAttachImage = true
	m.sessions["s1"] = s
	return pressKeys(m, keyMsg("tab")), rc
}

// collect runs cmd and returns the attach flow's messages it produces.
func collect(cmd tea.Cmd) []tea.Msg {
	if cmd == nil {
		return nil
	}
	switch msg := cmd().(type) {
	case tea.BatchMsg:
		var out []tea.Msg
		for _, c := range msg {
			out = append(out, collect(c)...)
		}
		return out
	case clipImageMsg, clipTextMsg, uploadDoneMsg, inputSentMsg:
		return []tea.Msg{msg}
	}
	return nil
}

// pump feeds cmd's attach messages back into the model until none are left.
func pump(m model, cmd tea.Cmd) model {
	queue := collect(cmd)
	for len(queue) > 0 {
		msg := queue[0]
		queue = queue[1:]
		var next tea.Cmd
		m, next = upd(m, msg)
		queue = append(queue, collect(next)...)
	}
	return m
}

func typeDraft(m model, s string) model {
	for _, r := range s {
		m = pressKeys(m, tea.KeyPressMsg{Code: r, Text: string(r)})
	}
	return m
}

func ctrlV() tea.KeyPressMsg { return ctrlKey('v') }

func TestCtrlVInsertsMarkerAtCursorImmediately(t *testing.T) {
	fakeClipboard(t, testPNG, nil)
	m, _ := attachModel(t)
	m = typeDraft(m, "ab")
	m = pressKeys(m, tea.KeyPressMsg{Code: tea.KeyLeft})
	m, _ = upd(m, ctrlV())
	if got := m.dock.reply.Value(); got != "a[Image#1]b" {
		t.Fatalf("input = %q, want the marker at the cursor", got)
	}
	if len(m.dock.imgs) != 1 || m.dock.imgs[0].state != imgReading {
		t.Fatalf("images = %+v, want one being read", m.dock.imgs)
	}
}

func TestEmptyPasteAttachesImage(t *testing.T) {
	calls := fakeClipboard(t, testPNG, nil)
	m, rc := attachModel(t)
	m, cmd := upd(m, tea.PasteMsg{})
	if got := m.dock.reply.Value(); got != "[Image#1]" {
		t.Fatalf("input = %q, want a marker", got)
	}
	m = pump(m, cmd)
	if *calls != 1 || rc.count(api.MethodFileUpload) != 1 || m.dock.imgs[0].state != imgReady {
		t.Fatalf("reads %d uploads %d images %+v, want one ready image", *calls, rc.count(api.MethodFileUpload), m.dock.imgs)
	}
}

func TestCtrlVWithoutCanAttachImagePastesText(t *testing.T) {
	calls := fakeClipboard(t, testPNG, nil)
	fakeClipText(t, "copied", nil)
	m, _ := attachModel(t)
	s := m.sessions["s1"]
	s.CanAttachImage = false
	m.sessions["s1"] = s
	m = typeDraft(m, "ab")
	m = pressKeys(m, tea.KeyPressMsg{Code: tea.KeyLeft})
	m, cmd := upd(m, ctrlV())
	m = pump(m, cmd)
	if got := m.dock.reply.Value(); got != "acopiedb" {
		t.Fatalf("input = %q, want the text pasted at the cursor", got)
	}
	if m.flash != "" || len(m.dock.imgs) != 0 || *calls != 0 {
		t.Fatalf("flash %q images %v reads %d, want a plain paste", m.flash, m.dock.imgs, *calls)
	}
}

func TestNoClipboardImagePastesText(t *testing.T) {
	fakeClipboard(t, nil, errNoClipboardImage)
	fakeClipText(t, "copied", nil)
	m, rc := attachModel(t)
	m = typeDraft(m, "see ")
	m, cmd := upd(m, ctrlV())
	m = pump(m, cmd)
	if got := m.dock.reply.Value(); got != "see copied" {
		t.Fatalf("input = %q, want the text in place of the marker", got)
	}
	if len(m.dock.imgs) != 0 || m.dock.lastN != 0 || m.flash != "" || rc.count(api.MethodFileUpload) != 0 {
		t.Fatalf("images %+v lastN %d flash %q uploads %d, want no image", m.dock.imgs, m.dock.lastN, m.flash, rc.count(api.MethodFileUpload))
	}

	fakeClipboard(t, testPNG, nil)
	m, cmd = upd(m, ctrlV())
	m = pump(m, cmd)
	if got := m.dock.reply.Value(); got != "see copied[Image#1]" || m.dock.imgs[0].state != imgReady {
		t.Fatalf("input %q images %+v, want the next image numbered 1", got, m.dock.imgs)
	}
}

func TestNoClipboardImagePastesTextIntoSavedDraft(t *testing.T) {
	fakeClipboard(t, nil, errNoClipboardImage)
	fakeClipText(t, "copied", nil)
	m, _ := attachModel(t)
	m = typeDraft(m, "see ")
	m, read := upd(m, ctrlV())
	msgs := collect(read)
	m.dock.saveReplyDraft("s1")
	m.dock.session = "s2"
	m, _ = upd(m, msgs[0])
	dr := m.dock.drafts["s1"]
	if dr.text != "see copied" || len(dr.images) != 0 || dr.lastN != 0 {
		t.Fatalf("draft = %+v, want the text in place of the marker", dr)
	}
}

func TestNoClipboardImageOrTextMarksFailed(t *testing.T) {
	fakeClipboard(t, nil, errNoClipboardImage)
	m, rc := attachModel(t)
	m = typeDraft(m, "see ")
	m, cmd := upd(m, ctrlV())
	m = pump(m, cmd)
	if len(m.dock.imgs) != 1 || m.dock.imgs[0].state != imgFailed {
		t.Fatalf("images = %+v, want one failed", m.dock.imgs)
	}
	if !strings.Contains(m.flash, "no image in clipboard") {
		t.Fatalf("flash = %q", m.flash)
	}
	if rc.count(api.MethodFileUpload) != 0 {
		t.Fatal("a failed read uploaded")
	}
	if got := m.dock.reply.Value(); got != "see [Image#1]" {
		t.Fatalf("input = %q, want the draft intact", got)
	}
}

func TestClipboardReadErrorKeepsFailurePill(t *testing.T) {
	fakeClipboard(t, nil, errors.New("osascript failed"))
	fakeClipText(t, "copied", nil)
	m, _ := attachModel(t)
	m, cmd := upd(m, ctrlV())
	m = pump(m, cmd)
	if got := m.dock.reply.Value(); got != "[Image#1]" || m.dock.imgs[0].state != imgFailed || m.flash != "osascript failed" {
		t.Fatalf("input %q images %+v flash %q, want a failed image", got, m.dock.imgs, m.flash)
	}
}

func TestTooLargeImageMarksFailed(t *testing.T) {
	fakeClipboard(t, make([]byte, api.MaxUploadSize+1), nil)
	m, rc := attachModel(t)
	m, cmd := upd(m, ctrlV())
	m = pump(m, cmd)
	if m.dock.imgs[0].state != imgFailed || m.flash != "image too large" || rc.count(api.MethodFileUpload) != 0 {
		t.Fatalf("images %+v flash %q uploads %d", m.dock.imgs, m.flash, rc.count(api.MethodFileUpload))
	}
}

func TestUsedImagesIgnoresBrokenAndForeignMarkers(t *testing.T) {
	imgs := []draftImage{{n: 1, uploadID: "id1", state: imgReady}}
	text := "a [Image#1 b [Image#9] c [Image#01] d [Image #1]"
	if used := usedImages(text, imgs); len(used) != 0 {
		t.Fatalf("used = %+v, want none", used)
	}

	fakeClipboard(t, testPNG, nil)
	m, rc := attachModel(t)
	m = typeDraft(m, "[Image#1 and [Image#9]")
	m, cmd := upd(m, keyMsg("enter"))
	runCmd(cmd)
	p := rc.lastInput(t)
	if p.Text != "[Image#1 and [Image#9]" || len(p.Attachments) != 0 {
		t.Fatalf("sent %q with %v, want the text verbatim and no attachments", p.Text, p.Attachments)
	}
}

func TestBuildInputRenumbersInMarkerOrder(t *testing.T) {
	imgs := []draftImage{{n: 3, uploadID: "id3"}, {n: 1, uploadID: "id1"}}
	text := "a [Image#3] b [Image#1]"
	used := usedImages(text, imgs)
	got, ids := buildInput(text, used), uploadIDs(used)
	if got != "a [Image #1] b [Image #2]" || !slices.Equal(ids, []string{"id3", "id1"}) {
		t.Fatalf("buildInput = %q %v", got, ids)
	}
}

func TestEnterWaitsForPendingUpload(t *testing.T) {
	fakeClipboard(t, testPNG, nil)
	m, rc := attachModel(t)
	m = typeDraft(m, "look ")
	m, read := upd(m, ctrlV())
	msgs := collect(read) // the clipboard read
	m, _ = upd(m, msgs[0])
	if m.dock.imgs[0].state != imgUploading {
		t.Fatalf("image = %+v, want uploading", m.dock.imgs[0])
	}
	m, cmd := upd(m, keyMsg("enter"))
	runCmd(cmd)
	if rc.count(api.MethodSessionInput) != 0 {
		t.Fatal("sent while an upload ran")
	}
	if !m.dock.inputLocked(&ctx{m: &m}) || m.dock.reply.Value() != "look [Image#1]" {
		t.Fatalf("locked %v input %q, want a locked input with the draft", m.dock.inputLocked(&ctx{m: &m}), m.dock.reply.Value())
	}
	if !strings.Contains(m.dock.attachLabel(m), "waiting for image…") {
		t.Fatal("the input does not say it waits for the image")
	}
	m = pressKeys(m, keyMsg("x"))
	if m.dock.reply.Value() != "look [Image#1]" {
		t.Fatal("a locked input took a key")
	}
	m, sent := upd(m, uploadDoneMsg{session: "s1", n: 1, id: "u9"})
	m = pump(m, sent)
	p := rc.lastInput(t)
	if p.Text != "look [Image #1]" || !slices.Equal(p.Attachments, []string{"u9"}) {
		t.Fatalf("sent %q with %v", p.Text, p.Attachments)
	}
	if m.dock.inputLocked(&ctx{m: &m}) || m.dock.reply.Value() != "" {
		t.Fatalf("after the send: locked %v input %q", m.dock.inputLocked(&ctx{m: &m}), m.dock.reply.Value())
	}
}

func TestWaitingSendUnlocksWhenUploadFails(t *testing.T) {
	fakeClipboard(t, testPNG, nil)
	m, rc := attachModel(t)
	m, read := upd(m, ctrlV())
	m, _ = upd(m, collect(read)[0])
	m = pressKeys(m, keyMsg("enter"))
	m, _ = upd(m, uploadDoneMsg{session: "s1", n: 1, err: errors.New("boom")})
	if m.dock.inputLocked(&ctx{m: &m}) || m.dock.reply.Value() != "[Image#1]" || !strings.Contains(m.flash, "boom") {
		t.Fatalf("locked %v input %q flash %q", m.dock.inputLocked(&ctx{m: &m}), m.dock.reply.Value(), m.flash)
	}
	if rc.count(api.MethodSessionInput) != 0 {
		t.Fatal("sent with a failed image")
	}
}

func TestUnknownUploadReuploadsOnce(t *testing.T) {
	fakeClipboard(t, testPNG, nil)
	m, rc := attachModel(t)
	m, cmd := upd(m, ctrlV())
	m = pump(m, cmd)
	rc.inputErrs = []error{&api.RPCError{Code: api.CodeUnknownUpload, Message: api.ErrUnknownUpload.Error() + ": u1"}}
	m, cmd = upd(m, keyMsg("enter"))
	m = pump(m, cmd)
	if n := rc.count(api.MethodFileUpload); n != 2 {
		t.Fatalf("uploads = %d, want the first and one more", n)
	}
	if n := rc.count(api.MethodSessionInput); n != 2 {
		t.Fatalf("sends = %d, want the first and one retry", n)
	}
	if p := rc.lastInput(t); !slices.Equal(p.Attachments, []string{"u2"}) {
		t.Fatalf("retry attachments = %v, want the new upload", p.Attachments)
	}
	if m.flash != "" || m.dock.reply.Value() != "" {
		t.Fatalf("flash %q input %q, want a clean send", m.flash, m.dock.reply.Value())
	}
}

func TestSendWarningClearsDraftAndFlashes(t *testing.T) {
	fakeClipboard(t, testPNG, nil)
	m, rc := attachModel(t)
	rc.warning = "sent, not confirmed"
	m, cmd := upd(m, ctrlV())
	m = pump(m, cmd)
	m, cmd = upd(m, keyMsg("enter"))
	if !m.dock.inputLocked(&ctx{m: &m}) {
		t.Fatal("the input is not locked while the send runs")
	}
	m = pump(m, cmd)
	if m.flash != "sent, not confirmed" {
		t.Fatalf("flash = %q", m.flash)
	}
	if m.dock.reply.Value() != "" || len(m.dock.imgs) != 0 || m.dock.inputLocked(&ctx{m: &m}) {
		t.Fatalf("input %q images %v, want an empty unlocked draft", m.dock.reply.Value(), m.dock.imgs)
	}
}

func TestSendFailureRestoresTextAndImages(t *testing.T) {
	fakeClipboard(t, testPNG, nil)
	m, rc := attachModel(t)
	m = typeDraft(m, "hi ")
	m, cmd := upd(m, ctrlV())
	m = pump(m, cmd)
	rc.inputErrs = []error{errors.New(api.ErrDraftHasImages.Error())}
	m, cmd = upd(m, keyMsg("enter"))
	m = pump(m, cmd)
	if got := m.dock.reply.Value(); got != "hi [Image#1]" {
		t.Fatalf("input = %q, want the draft back", got)
	}
	if len(m.dock.imgs) != 1 || m.dock.imgs[0].state != imgReady || m.dock.imgs[0].uploadID != "u1" {
		t.Fatalf("images = %+v, want the ready image back", m.dock.imgs)
	}
	if !strings.Contains(m.flash, api.ErrDraftHasImages.Error()) {
		t.Fatalf("flash = %q", m.flash)
	}
	if m.dock.inputLocked(&ctx{m: &m}) {
		t.Fatal("the input stayed locked")
	}
}

func TestDraftImagesSurviveSessionSwitch(t *testing.T) {
	fakeClipboard(t, testPNG, nil)
	m, _ := attachModel(t)
	m.sessions["s2"] = session.Session{ID: "s2", Status: session.StatusAwaitingInput, Input: session.InputPane, CanPrompt: true}
	m = typeDraft(m, "x ")
	m, cmd := upd(m, ctrlV())
	m = pump(m, cmd)
	c := &ctx{m: &m}
	m.dock = m.dock.follow(c, "s2")
	if m.dock.reply.Value() != "" || len(m.dock.imgs) != 0 {
		t.Fatalf("s2 input %q images %v, want empty", m.dock.reply.Value(), m.dock.imgs)
	}
	m.dock = m.dock.follow(c, "s1")
	if m.dock.reply.Value() != "x [Image#1]" || len(m.dock.imgs) != 1 || m.dock.imgs[0].uploadID != "u1" {
		t.Fatalf("s1 input %q images %+v, want the draft and its image", m.dock.reply.Value(), m.dock.imgs)
	}
}

func TestDeferredSendForNonLiveSessionRestoresOnFailure(t *testing.T) {
	fakeClipboard(t, testPNG, nil)
	m, rc := attachModel(t)
	m.sessions["s2"] = session.Session{ID: "s2", Status: session.StatusAwaitingInput, Input: session.InputPane, Tmux: session.TmuxLocation{PaneID: "%1"}, CanPrompt: true}
	m = typeDraft(m, "hi ")
	m, read := upd(m, ctrlV())
	m, _ = upd(m, collect(read)[0]) // now uploading
	m = pressKeys(m, keyMsg("enter"))
	if !m.dock.inputLocked(&ctx{m: &m}) {
		t.Fatal("Enter while uploading did not lock the input")
	}
	m, _ = upd(m, resumeResultMsg{sessionID: "s2"})
	if m.liveSessionID() != "s2" || m.dock.session != "s2" {
		t.Fatalf("live %q dock %q, want s2", m.liveSessionID(), m.dock.session)
	}
	m = typeDraft(pressKeys(m, keyMsg("tab")), "other")

	rc.inputErrs = []error{errors.New("boom")}
	m, sent := upd(m, uploadDoneMsg{session: "s1", n: 1, id: "u7"})
	if _, ok := m.dock.drafts["s1"]; ok {
		t.Fatalf("s1 draft = %+v, want it taken for the send", m.dock.drafts["s1"])
	}
	m = pump(m, sent)
	if p := rc.lastInput(t); p.SessionID != "s1" || !slices.Equal(p.Attachments, []string{"u7"}) {
		t.Fatalf("sent %+v, want s1 with u7", p)
	}
	if !strings.Contains(m.flash, "boom") {
		t.Fatalf("flash = %q", m.flash)
	}
	if m.dock.reply.Value() != "other" || len(m.dock.imgs) != 0 {
		t.Fatalf("live s2 input %q images %v, want it untouched", m.dock.reply.Value(), m.dock.imgs)
	}
	dr := m.dock.drafts["s1"]
	if dr.text != "hi [Image#1]" || len(dr.images) != 1 || dr.images[0].uploadID != "u7" || dr.images[0].state != imgReady {
		t.Fatalf("s1 draft = %+v, want the text and its ready image back", dr)
	}
	if _, ok := m.dock.locks["s1"]; ok {
		t.Fatal("s1 stayed locked")
	}
}

// twoImageDraft is a draft whose image 1 was deleted, image 2 kept, and whose
// text is then set to text.
func twoImageDraft(t *testing.T, text string) (model, *attachClient) {
	t.Helper()
	fakeClipboard(t, testPNG, nil)
	m, rc := attachModel(t)
	for range 2 {
		var cmd tea.Cmd
		m, cmd = upd(m, ctrlV())
		m = pump(m, cmd)
	}
	m.dock.imgs = slices.DeleteFunc(m.dock.imgs, func(im draftImage) bool { return im.n == 1 })
	m.dock.reply.SetValue(text)
	return m, rc
}

func TestUnmatchedMarkerCollidingAfterRenumberRefuses(t *testing.T) {
	m, rc := twoImageDraft(t, "[Image#2] vs [Image #1]")
	m, cmd := upd(m, keyMsg("enter"))
	runCmd(cmd)
	if n := rc.count(api.MethodSessionInput); n != 0 {
		t.Fatalf("sends = %d, want none", n)
	}
	if m.flash != "[Image #1] has no image: remove it to send" {
		t.Fatalf("flash = %q", m.flash)
	}
	if m.dock.reply.Value() != "[Image#2] vs [Image #1]" || len(m.dock.imgs) != 1 {
		t.Fatalf("input %q images %+v, want the draft kept", m.dock.reply.Value(), m.dock.imgs)
	}
}

func TestUnmatchedMarkerOutOfRangeSendsAsText(t *testing.T) {
	m, rc := twoImageDraft(t, "[Image#2] vs [Image #9]")
	m, cmd := upd(m, keyMsg("enter"))
	pump(m, cmd)
	p := rc.lastInput(t)
	if p.Text != "[Image #1] vs [Image #9]" || len(p.Attachments) != 1 {
		t.Fatalf("sent %q with %v", p.Text, p.Attachments)
	}
}

func TestPendingImageKeepsDockHeight(t *testing.T) {
	fakeClipboard(t, testPNG, nil)
	m, _ := attachModel(t)
	m = typeDraft(m, "look ")
	_, before := m.sessionLayout()
	m, read := upd(m, ctrlV())
	m, _ = upd(m, collect(read)[0])
	if m.dock.imgs[0].state != imgUploading {
		t.Fatalf("image = %+v, want uploading", m.dock.imgs[0])
	}
	if _, during := m.sessionLayout(); during != before {
		t.Fatalf("dock height = %d while the image uploads, want %d", during, before)
	}
	lines, _, _ := m.dock.idleInput(&ctx{m: &m}, 80)
	if in := xansi.Strip(strings.Join(lines, "\n")); strings.Contains(in, "[Image#1]") || !strings.Contains(in, "#1") {
		t.Fatalf("input = %q, want a pill in place of the marker", in)
	}
}

// readyImageDraft is the input with text typed around one ready image, the
// cursor at the end.
func readyImageDraft(t *testing.T, before, after string) model {
	t.Helper()
	fakeClipboard(t, testPNG, nil)
	m, _ := attachModel(t)
	m = typeDraft(m, before)
	m, cmd := upd(m, ctrlV())
	m = pump(m, cmd)
	return typeDraft(m, after)
}

func TestPillTakesTheMarkersCells(t *testing.T) {
	m := sessionModel(nil)
	imgs := []draftImage{{n: 1, state: imgReady}, {n: 12, state: imgFailed}}
	in := []string{"a [Image#1] b [Image#12] c [Image#3] d [Image #1]"}
	out, spots := pillLines(m, slices.Clone(in), imgs)
	got := xansi.Strip(out[0])
	if xansi.StringWidth(got) != xansi.StringWidth(in[0]) {
		t.Fatalf("width %d, want %d: %q", xansi.StringWidth(got), xansi.StringWidth(in[0]), got)
	}
	if strings.Contains(got, "[Image#1]") || strings.Contains(got, "[Image#12]") || !strings.Contains(got, "✗ #12") {
		t.Fatalf("got %q, want pills for images 1 and 12", got)
	}
	if !strings.Contains(got, "[Image#3]") || !strings.Contains(got, "[Image #1]") {
		t.Fatalf("got %q, want the markers of no image as text", got)
	}
	if len(spots) != 2 {
		t.Fatalf("spots = %+v, want one per pill", spots)
	}
}

func TestPillShowsCloseOnlyWithMouse(t *testing.T) {
	m := sessionModel(nil)
	imgs := []draftImage{{n: 1, state: imgReady}}
	if got := xansi.Strip(imagePill(m, imgs[0])); strings.Contains(got, glyphClose) {
		t.Fatalf("pill %q has a close button with the mouse off", got)
	}
	m.mouse = true
	out, spots := pillLines(m, []string{"[Image#1]"}, imgs)
	if cell := xansi.Strip(xansi.Cut(out[0], spots[0].col, spots[0].col+1)); cell != glyphClose {
		t.Fatalf("cell at the spot = %q, want the close button", cell)
	}
}

func TestBackspaceRemovesWholeMarker(t *testing.T) {
	m := readyImageDraft(t, "a ", "")
	m = pressKeys(m, keyMsg("backspace"))
	if got := m.dock.reply.Value(); got != "a " {
		t.Fatalf("input = %q, want the marker gone", got)
	}
}

func TestDeleteRemovesWholeMarker(t *testing.T) {
	m := readyImageDraft(t, "a ", "b")
	m = pressKeys(m, tea.KeyPressMsg{Code: tea.KeyLeft}, tea.KeyPressMsg{Code: tea.KeyLeft}, tea.KeyPressMsg{Code: tea.KeyDelete})
	if got := m.dock.reply.Value(); got != "a b" {
		t.Fatalf("input = %q, want the marker gone", got)
	}
}

func TestCursorJumpsOverMarker(t *testing.T) {
	m := readyImageDraft(t, "a", "b")
	m = pressKeys(m, tea.KeyPressMsg{Code: tea.KeyLeft}, tea.KeyPressMsg{Code: tea.KeyLeft})
	if col := m.dock.reply.Column(); col != 1 {
		t.Fatalf("column = %d after two lefts, want 1, before the marker", col)
	}
	m = pressKeys(m, tea.KeyPressMsg{Code: tea.KeyRight})
	if col := m.dock.reply.Column(); col != 1+len("[Image#1]") {
		t.Fatalf("column = %d after a right, want past the marker", col)
	}
}

func TestPillCloseClickRemovesImage(t *testing.T) {
	for _, focused := range []bool{true, false} {
		m := withMouse(readyImageDraft(t, "see ", " now"))
		if !focused {
			m = pressKeys(m, keyMsg("tab"))
			if m.focused == sessionDock {
				t.Fatal("tab kept the input focused")
			}
		}
		closePill(t, m)
	}
}

func closePill(t *testing.T, m model) {
	t.Helper()
	m.View()
	var spot *hitZone
	for _, a := range m.hits.areas {
		for i, z := range a.zones {
			if z.target.kind == hitImageClose {
				spot = &a.zones[i]
				spot.rect = spot.rect.Add(a.rect.Min)
			}
		}
	}
	if spot == nil {
		t.Fatal("no close button zone for the pill")
	}
	if cell := xansi.Strip(xansi.Cut(strings.Split(m.View().Content, "\n")[spot.rect.Min.Y], spot.rect.Min.X, spot.rect.Min.X+1)); cell != glyphClose {
		t.Fatalf("cell under the zone = %q, want the close button", cell)
	}
	m, _ = click(m, spot.rect.Min.X, spot.rect.Min.Y)
	if got := m.dock.reply.Value(); got != "see  now" {
		t.Fatalf("input = %q, want the marker gone", got)
	}
}
