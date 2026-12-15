package tui

import (
	"context"
	"errors"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	lipgloss "charm.land/lipgloss/v2"

	"github.com/MunifTanjim/argus/internal/api"
)

// clipReadTimeout bounds one clipboard read.
const clipReadTimeout = 10 * time.Second

type imgState int

const (
	imgReading imgState = iota
	imgUploading
	imgReady
	imgFailed
)

// draftImage is a clipboard image attached to a draft as the marker
// markerText(n). Its bytes stay in memory so a lost upload can be redone.
type draftImage struct {
	n        int
	data     []byte
	uploadID string
	state    imgState
	err      string
}

func (im draftImage) pending() bool { return im.state == imgReading || im.state == imgUploading }

// draft is a session's unsent input. lastN is the number the last image took.
type draft struct {
	text   string
	images []draftImage
	lastN  int
}

// sendPhase locks a session's input while a send with images is under way.
type sendPhase int

const (
	sendWaiting sendPhase = iota + 1 // Enter pressed; images still pending
	sendSending                      // sessions.input in flight
)

func (p sendPhase) label() string {
	if p == sendWaiting {
		return "waiting for image…"
	}
	return "sending…"
}

// spinnerLabel is text, dimmed, after a spinner.
func spinnerLabel(m model, text string) string {
	return lipgloss.NewStyle().Foreground(ColorOngoing).Render(spinnerFrame(m)) + " " + dimStyle.Render(text)
}

// markerText is image n's marker in the draft. It has no space, so the input
// never wraps it, and a pill takes its place when drawn (see pillLines).
func markerText(n int) string { return "[Image#" + strconv.Itoa(n) + "]" }

var markerRe = regexp.MustCompile(`\[Image#([0-9]+)\]`)

// wireMarker is the marker the agent knows image n by, in the sent text.
func wireMarker(n int) string { return "[Image #" + strconv.Itoa(n) + "]" }

var wireMarkerRe = regexp.MustCompile(`\[Image #([0-9]+)\]`)

// usedImages returns the images whose exact marker is in text, in the order
// their markers first appear.
func usedImages(text string, imgs []draftImage) []draftImage {
	var used []draftImage
	for _, m := range markerRe.FindAllStringSubmatch(text, -1) {
		n, err := strconv.Atoi(m[1])
		if err != nil || m[0] != markerText(n) {
			continue
		}
		i := slices.IndexFunc(imgs, func(im draftImage) bool { return im.n == n })
		if i < 0 || slices.ContainsFunc(used, func(im draftImage) bool { return im.n == n }) {
			continue
		}
		used = append(used, imgs[i])
	}
	return used
}

// buildInput rewrites each used image's marker to the agent's marker for its
// 1-based position in used, the numbering the agent gives the attachments.
// Other text is left as typed.
func buildInput(text string, used []draftImage) string {
	pos := map[string]int{}
	for i, im := range used {
		pos[markerText(im.n)] = i + 1
	}
	return markerRe.ReplaceAllStringFunc(text, func(s string) string {
		if p, ok := pos[s]; ok {
			return wireMarker(p)
		}
		return s
	})
}

// uploadIDs returns the upload ids of imgs, in order.
func uploadIDs(imgs []draftImage) []string {
	ids := make([]string, len(imgs))
	for i, im := range imgs {
		ids[i] = im.uploadID
	}
	return ids
}

// imagesState returns the error of the first failed image in used, and
// whether any image in used is still pending.
func imagesState(used []draftImage) (failed string, pending bool) {
	for _, im := range used {
		if im.state == imgFailed {
			return im.err, false
		}
	}
	return "", slices.ContainsFunc(used, draftImage.pending)
}

// collidingMarker returns an agent marker typed in text that buildInput's
// numbering would also give to a used image: 1 to len(used).
func collidingMarker(text string, used []draftImage) (string, bool) {
	for _, m := range wireMarkerRe.FindAllStringSubmatch(text, -1) {
		if n, err := strconv.Atoi(m[1]); err == nil && n >= 1 && n <= len(used) {
			return m[0], true
		}
	}
	return "", false
}

// attachImage puts a marker for a new image at the cursor and starts reading
// the clipboard. A session that takes no images gets the clipboard text.
func (d dockComp) attachImage(c *ctx) (dockComp, tea.Cmd) {
	id := c.m.liveSessionID()
	if !c.m.sessions[id].AcceptsInput() {
		return d, nil
	}
	if !c.m.sessions[id].CanAttachImage {
		return d, readClipTextCmd(id)
	}
	d.lastN++
	n := d.lastN
	d.reply.InsertString(markerText(n))
	d.imgs = append(d.imgs, draftImage{n: n, state: imgReading})
	d.sizeIdleReply(c)
	menu := d.syncMenu(c)
	return d, tea.Batch(readClipImageCmd(id, n), menu)
}

func readClipImageCmd(session string, n int) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), clipReadTimeout)
		defer cancel()
		data, err := readClipboardImage(ctx)
		if err == nil {
			data, err = fitImage(data, api.MaxUploadSize)
		}
		msg := clipImageMsg{session: session, n: n, data: data, err: err}
		if errors.Is(err, errNoClipboardImage) {
			msg.text, _ = readClipboardText()
		}
		return msg
	}
}

func readClipTextCmd(session string) tea.Cmd {
	return func() tea.Msg {
		text, err := readClipboardText()
		return clipTextMsg{session: session, text: text, err: err}
	}
}

// updateClipText pastes the clipboard text into the input of its session.
func (m model) updateClipText(msg clipTextMsg) (tea.Model, tea.Cmd) {
	switch {
	case msg.err != nil:
		m.flash = "paste failed: " + msg.err.Error()
		return m, nil
	case msg.text == "" || msg.session != m.dock.session || msg.session != m.liveSessionID():
		return m, nil
	}
	return m.pasteDock(tea.PasteMsg{Content: msg.text})
}

func uploadImage(client Client, sessionID string, data []byte) (string, error) {
	var res api.FileUploadResult
	err := client.Call(api.MethodFileUpload, api.FileUploadParams{SessionID: sessionID, Data: data}, &res)
	return res.ID, err
}

func (m model) uploadImageCmd(sessionID string, n int, data []byte) tea.Cmd {
	client := m.client
	return func() tea.Msg {
		id, err := uploadImage(client, sessionID, data)
		return uploadDoneMsg{session: sessionID, n: n, id: id, err: err}
	}
}

// sendWithImages sends text with attachments. A node that lost an upload
// gets every image again once, then the send is retried once.
func sendWithImages(client Client, p api.InputParams, imgs []draftImage) (api.InputResult, []draftImage, error) {
	var res api.InputResult
	err := client.Call(api.MethodSessionInput, p, &res)
	if re, ok := errors.AsType[*api.RPCError](err); !ok || re.Code != api.CodeUnknownUpload {
		return res, imgs, err
	}
	imgs = slices.Clone(imgs)
	for i := range imgs {
		id, uerr := uploadImage(client, p.SessionID, imgs[i].data)
		if uerr != nil {
			return res, imgs, uerr
		}
		imgs[i].uploadID = id
	}
	p.Attachments = uploadIDs(imgs)
	res = api.InputResult{}
	err = client.Call(api.MethodSessionInput, p, &res)
	return res, imgs, err
}

// imagesOf returns the images of session id's draft: the input's own when id
// is the input's session. Elements are shared, so they can be updated in place.
func (d *dockComp) imagesOf(id string) []draftImage {
	if id == d.session {
		return d.imgs
	}
	return d.drafts[id].images
}

func (d *dockComp) textOf(id string) string {
	if id == d.session {
		return d.reply.Value()
	}
	return d.drafts[id].text
}

// setImage updates image n of session id's draft in place.
func (d *dockComp) setImage(id string, n int, f func(*draftImage)) bool {
	imgs := d.imagesOf(id)
	i := slices.IndexFunc(imgs, func(im draftImage) bool { return im.n == n })
	if i < 0 {
		return false
	}
	f(&imgs[i])
	return true
}

func (m model) updateClipImage(msg clipImageMsg) (tea.Model, tea.Cmd) {
	if msg.text != "" {
		return m.pasteOverImage(msg)
	}
	var cmd tea.Cmd
	ok := m.dock.setImage(msg.session, msg.n, func(im *draftImage) {
		switch {
		case msg.err != nil:
			im.state, im.err = imgFailed, msg.err.Error()
		default:
			im.state, im.data = imgUploading, msg.data
			cmd = m.uploadImageCmd(msg.session, msg.n, msg.data)
		}
		if im.state == imgFailed {
			m.flash = im.err
		}
	})
	if !ok {
		return m, nil
	}
	next := m.advanceSend(msg.session)
	return m, tea.Batch(cmd, next)
}

// pasteOverImage drops image n, whose read found text but no image, and
// pastes the text: at the cursor of the input, or in place of the marker in a
// saved draft.
func (m model) pasteOverImage(msg clipImageMsg) (tea.Model, tea.Cmd) {
	id, n := msg.session, msg.n
	isN := func(im draftImage) bool { return im.n == n }
	if !slices.ContainsFunc(m.dock.imagesOf(id), isN) {
		return m, nil
	}
	var cmd tea.Cmd
	if id == m.dock.session {
		m.dock.removeImage(n)
		m.dock.imgs = slices.DeleteFunc(m.dock.imgs, isN)
		if m.dock.lastN == n {
			m.dock.lastN--
		}
		m.dock.reply.InsertString(msg.text)
		c := &ctx{m: &m}
		m.dock.sizeIdleReply(c)
		cmd = tea.Batch(m.dock.syncMenu(c), m.apply(c))
	} else {
		dr := m.dock.drafts[id]
		dr.text = strings.Replace(dr.text, markerText(n), msg.text, 1)
		dr.text = strings.ReplaceAll(dr.text, markerText(n), "")
		dr.images = slices.DeleteFunc(dr.images, isN)
		if dr.lastN == n {
			dr.lastN--
		}
		m.dock.drafts[id] = dr
	}
	next := m.advanceSend(id)
	return m, tea.Batch(cmd, next)
}

func (m model) updateUploadDone(msg uploadDoneMsg) (tea.Model, tea.Cmd) {
	ok := m.dock.setImage(msg.session, msg.n, func(im *draftImage) {
		if msg.err != nil {
			im.state, im.err = imgFailed, "image upload failed: "+msg.err.Error()
			m.flash = im.err
			return
		}
		im.state, im.uploadID = imgReady, msg.id
	})
	if !ok {
		return m, nil
	}
	next := m.advanceSend(msg.session)
	return m, next
}

// submitImages handles Enter on a draft whose text holds image markers: it
// sends at once when every image is ready, or waits for the pending ones.
func (d dockComp) submitImages(c *ctx, id, text string, used []draftImage) (dockComp, tea.Cmd) {
	if m, ok := collidingMarker(text, used); ok {
		c.setFlash(m + " has no image: remove it to send")
		return d, nil
	}
	failed, pending := imagesState(used)
	if failed != "" {
		c.setFlash(failed)
		return d, nil
	}
	if pending {
		d.lockSend(id, sendWaiting)
		return d, nil
	}
	c.focusOn(mainPane)
	cmd := d.takeDraft(c.m, id, text, used)
	return d, cmd
}

func (d *dockComp) lockSend(id string, p sendPhase) {
	if d.locks == nil {
		d.locks = map[string]sendPhase{}
	}
	d.locks[id] = p
}

// takeDraft clears session id's draft, locks its input, and sends text with
// used. Images still pending but no longer in the text stay, so their late
// replies cannot land on a new image of the same number.
func (d *dockComp) takeDraft(m *model, id, text string, used []draftImage) tea.Cmd {
	left, lastN := leftImages(d.imagesOf(id), used, d.lastNOf(id))
	if id == d.session {
		d.reply.SetValue("")
		d.imgs, d.lastN = left, lastN
		d.menu = promptMenu{}
		delete(d.drafts, id)
	} else if len(left) > 0 {
		d.drafts[id] = draft{images: left, lastN: lastN}
	} else {
		delete(d.drafts, id)
	}
	d.lockSend(id, sendSending)
	delete(m.completions, id)
	d.completeSeq++
	return m.sendInputCmd(id, text, used)
}

// leftImages is what stays of a draft's images once it is sent with used: the
// pending images not sent, which keep the numbering going.
func leftImages(imgs, used []draftImage, lastN int) ([]draftImage, int) {
	var left []draftImage
	for _, im := range imgs {
		if im.pending() && !slices.ContainsFunc(used, func(u draftImage) bool { return u.n == im.n }) {
			left = append(left, im)
		}
	}
	if len(left) == 0 {
		return nil, 0
	}
	return left, lastN
}

func (d *dockComp) lastNOf(id string) int {
	if id == d.session {
		return d.lastN
	}
	return d.drafts[id].lastN
}

// advanceSend sends a waiting draft once its images are all ready, or unlocks
// it when one failed.
func (m *model) advanceSend(id string) tea.Cmd {
	if m.dock.locks[id] != sendWaiting {
		return nil
	}
	text := strings.TrimSpace(m.dock.textOf(id))
	used := usedImages(text, m.dock.imagesOf(id))
	failed, pending := imagesState(used)
	if failed != "" {
		delete(m.dock.locks, id)
		m.flash = failed
		return nil
	}
	if pending {
		return nil
	}
	return m.dock.takeDraft(m, id, text, used)
}

// inputSent ends a send: a failure puts the draft back with its images.
func (m model) inputSent(msg inputSentMsg) (tea.Model, tea.Cmd) {
	if len(msg.images) > 0 {
		delete(m.dock.locks, msg.id)
	}
	switch {
	case msg.err != nil:
		m.flash = "send failed: " + msg.err.Error()
		m.dock.restoreDraft(msg.id, draft{text: msg.text, images: msg.images}, m.liveSessionID() == msg.id)
	case msg.warning != "":
		m.flash = msg.warning
	}
	return m, nil
}

// mergeDraft merges restored into cur: restored's text and images, plus cur's
// leftover images, numbering new images after all of them.
func mergeDraft(cur, restored draft) draft {
	restored.images = append(slices.Clone(restored.images), cur.images...)
	for _, im := range restored.images {
		restored.lastN = max(restored.lastN, im.n)
	}
	return restored
}

// imagesPending reports whether the input's draft waits on an image or a send.
func (d dockComp) imagesPending() bool {
	if _, ok := d.locks[d.session]; ok {
		return true
	}
	return slices.ContainsFunc(usedImages(d.reply.Value(), d.imgs), draftImage.pending)
}

// attachLabel is the bottom rule's left label: the send lock, while a send
// with images waits or runs. Each image shows its own state in its pill.
func (d dockComp) attachLabel(m model) string {
	if p, ok := d.locks[d.session]; ok {
		return spinnerLabel(m, p.label())
	}
	return ""
}
