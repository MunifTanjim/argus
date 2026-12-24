package tui

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	_ "image/gif"
	"image/jpeg"
	"image/png"
	"net/http"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"strings"

	"github.com/atotto/clipboard"
	"golang.org/x/image/bmp"
	"golang.org/x/image/draw"
	_ "golang.org/x/image/webp"

	"github.com/MunifTanjim/argus/internal/api"
)

var errNoClipboardImage = errors.New("no image in clipboard")

// errNoClipboardTool means no clipboard tool for this OS is installed.
var errNoClipboardTool = errors.New("no clipboard tool found")

// clipGOOS selects the platform clipboard tools; tests set it.
var clipGOOS = runtime.GOOS

// clipRun runs a clipboard tool and returns its stdout; tests replace it.
var clipRun = func(ctx context.Context, name string, args ...string) ([]byte, error) {
	return exec.CommandContext(ctx, name, args...).Output()
}

var errImageTooLarge = errors.New("image too large")

// clipTextTypes are the plain-text types to read, in preference order. Types
// such as text/html are never read. text/uri-list is last, for a file manager
// copy that offers no plain text.
var clipTextTypes = []string{"text/plain;charset=utf-8", "text/plain", "UTF8_STRING", "STRING", "TEXT", "text/uri-list"}

// clipReadAll reads text through atotto/clipboard; tests replace it.
var clipReadAll = clipboard.ReadAll

// readClipboardText returns the clipboard text; tests replace it.
var readClipboardText = readClipboardTextExec

// readClipboardTextExec returns the clipboard's plain text. On Linux it reads
// an exact plain-text type, so a browser's text/html offer is never pasted.
// An empty clipboard, or one with no plain text, gives "", nil. When every tool
// fails, atotto/clipboard reads the text, and its error is returned if it fails.
func readClipboardTextExec() (string, error) {
	if clipGOOS != "linux" {
		return clipReadAll()
	}
	ctx, cancel := context.WithTimeout(context.Background(), clipReadTimeout)
	defer cancel()
	missing := 0
	for _, tool := range linuxClipTools {
		data, err := readClipType(ctx, tool, clipTextTypes)
		switch {
		case err == nil:
			return string(data), nil
		case errors.Is(err, errNoClipType):
			return "", nil
		case errors.Is(err, exec.ErrNotFound):
			missing++
		}
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	// Every tool is missing or failed. xsel, Termux or WSL's powershell.exe
	// may still read text.
	text, err := clipReadAll()
	if err == nil {
		return text, nil
	}
	if missing < len(linuxClipTools) {
		return "", err
	}
	return "", errClipToolsMissing()
}

// readClipboardImage returns the clipboard image bytes; tests replace it.
var readClipboardImage = readClipboardImageExec

// readClipboardImageExec tries each platform reader in order and returns the
// first output that sniffs as an accepted image type. When every reader's tool
// is missing, it returns errNoClipboardTool; any other failure means no image.
func readClipboardImageExec(ctx context.Context) ([]byte, error) {
	readers := clipImageReaders()
	missing := 0
	for _, read := range readers {
		data, err := read(ctx)
		if err != nil {
			if errors.Is(err, exec.ErrNotFound) {
				missing++
			}
			continue
		}
		ct := http.DetectContentType(data)
		if ct == "image/bmp" {
			// bmpToPNG output is PNG, so it needs no further check.
			if data, err = bmpToPNG(data); err == nil {
				return data, nil
			}
			continue
		}
		if _, ok := api.ImageExts[ct]; ok {
			return data, nil
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(readers) > 0 && missing == len(readers) {
		return nil, errClipToolsMissing()
	}
	return nil, errNoClipboardImage
}

// errClipToolsMissing wraps errNoClipboardTool with the tools to install.
func errClipToolsMissing() error {
	return fmt.Errorf("%w: %s", errNoClipboardTool, clipToolHint())
}

func clipToolHint() string {
	if clipGOOS == "darwin" {
		return "osascript"
	}
	return "install wl-clipboard or xclip"
}

// clipTool describes how to query one Linux clipboard tool. list is the
// argument list that prints the offered types, one per line; read returns the
// arguments that print one type's content.
type clipTool struct {
	name string
	list []string
	read func(typ string) []string
}

var linuxClipTools = []clipTool{
	{
		name: "wl-paste",
		list: []string{"--list-types"},
		read: func(typ string) []string { return []string{"--no-newline", "--type", typ} },
	},
	{
		name: "xclip",
		list: []string{"-selection", "clipboard", "-t", "TARGETS", "-o"},
		read: func(typ string) []string { return []string{"-selection", "clipboard", "-t", typ, "-o"} },
	},
}

// clipImageTypes are the image types to read, in preference order: the
// api.ImageExts types, plus the image/jpg alias and image/bmp, which is
// converted to PNG.
var clipImageTypes = []string{"image/png", "image/jpeg", "image/jpg", "image/webp", "image/gif", "image/bmp"}

// errNoClipType means the tool offers none of the wanted types.
var errNoClipType = errors.New("no wanted type offered")

// clipEmptyMessages are the stderr messages of a type list on an empty
// clipboard: wl-paste, then xclip.
var clipEmptyMessages = []string{"Nothing is copied", "target TARGETS not available"}

// readClipType lists the types tool offers and reads the first of want (in
// want's order) that it offers. An empty clipboard gives errNoClipType. Any
// other failed list is returned unchanged, so exec.ErrNotFound still marks a
// missing tool.
func readClipType(ctx context.Context, tool clipTool, want []string) ([]byte, error) {
	out, err := clipRun(ctx, tool.name, tool.list...)
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) && slices.ContainsFunc(clipEmptyMessages, func(m string) bool {
			return bytes.Contains(exit.Stderr, []byte(m))
		}) {
			return nil, errNoClipType
		}
		return nil, err
	}
	var offered []string
	for line := range strings.Lines(string(out)) {
		if typ := strings.TrimSpace(line); typ != "" {
			offered = append(offered, typ)
		}
	}
	for _, typ := range want {
		i := slices.IndexFunc(offered, func(o string) bool { return strings.EqualFold(o, typ) })
		if i >= 0 {
			// Read the type as the tool lists it.
			return clipRun(ctx, tool.name, tool.read(offered[i])...)
		}
	}
	return nil, errNoClipType
}

func clipImageReaders() []func(context.Context) ([]byte, error) {
	switch clipGOOS {
	case "darwin":
		return []func(context.Context) ([]byte, error){readClipboardPNGDarwin}
	case "linux":
		readers := make([]func(context.Context) ([]byte, error), 0, len(linuxClipTools))
		for _, tool := range linuxClipTools {
			readers = append(readers, func(ctx context.Context) ([]byte, error) {
				return readClipType(ctx, tool, clipImageTypes)
			})
		}
		return readers
	default:
		return nil
	}
}

// readClipboardPNGDarwin has osascript write the clipboard PNG to a temp file,
// since it cannot print binary data to stdout.
func readClipboardPNGDarwin(ctx context.Context) ([]byte, error) {
	f, err := os.CreateTemp("", "argus-clipboard-*.png")
	if err != nil {
		return nil, err
	}
	path := f.Name()
	_ = f.Close()
	defer os.Remove(path)

	script := fmt.Sprintf(
		`set f to (open for access POSIX file "%s" with write permission)`,
		appleScriptEscape(path),
	)
	if _, err := clipRun(ctx, "osascript",
		"-e", script,
		"-e", `write (the clipboard as «class PNGf») to f`,
		"-e", `close access f`,
	); err != nil {
		return nil, err
	}
	return os.ReadFile(path)
}

var appleScriptEscaper = strings.NewReplacer(`\`, `\\`, `"`, `\"`)

func appleScriptEscape(s string) string {
	return appleScriptEscaper.Replace(s)
}

// bmpToPNG re-encodes a BMP, the only image type WSLg's clipboard offers, as PNG.
func bmpToPNG(data []byte) ([]byte, error) {
	data = normalizeBitfieldsBMP(data)
	cfg, err := bmp.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	// The pixels of a BMP that x/image/bmp decodes are uncompressed. A header
	// that claims more pixel bits than the data holds would allocate memory for
	// nothing. Every header that DecodeConfig accepts has bpp at offset 28.
	bpp := int64(binary.LittleEndian.Uint16(data[28:]))
	if int64(cfg.Width)*int64(cfg.Height)*bpp > int64(len(data))*8 {
		return nil, errImageTooLarge
	}
	img, err := bmp.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// defaultBMPMasks are the BI_BITFIELDS red, green and blue masks, little
// endian, that match the BI_RGB layout of a 32-bit BMP.
var defaultBMPMasks = []byte{0, 0, 0xff, 0, 0, 0xff, 0, 0, 0xff, 0, 0, 0}

// normalizeBitfieldsBMP rewrites a 32-bit BI_BITFIELDS BMP with the default
// masks, as WSLg writes, to the BI_RGB form x/image/bmp decodes. Any other
// input is returned unchanged; data is never modified.
func normalizeBitfieldsBMP(data []byte) []byte {
	const hdr = 54 // file header (14) + BITMAPINFOHEADER (40)
	off := hdr + len(defaultBMPMasks)
	le := binary.LittleEndian
	if len(data) < off || data[0] != 'B' || data[1] != 'M' ||
		le.Uint32(data[14:]) != 40 || le.Uint16(data[28:]) != 32 ||
		le.Uint32(data[30:]) != 3 || le.Uint32(data[10:]) != uint32(off) ||
		!bytes.Equal(data[hdr:off], defaultBMPMasks) {
		return data
	}
	out := append(bytes.Clone(data[:hdr]), data[off:]...)
	le.PutUint32(out[2:], uint32(len(out)))
	le.PutUint32(out[10:], hdr)
	le.PutUint32(out[30:], 0)
	return out
}

// minImageEdge is the long edge below which fitImage stops halving.
const minImageEdge = 256

// fitImage returns data as is when it fits in limit bytes. A larger image is
// re-encoded as JPEG, its dimensions halved until it fits.
func fitImage(data []byte, limit int) ([]byte, error) {
	if len(data) <= limit {
		return data, nil
	}
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, errImageTooLarge
	}
	for {
		var buf bytes.Buffer
		if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 85}); err != nil {
			return nil, err
		}
		if buf.Len() <= limit {
			return buf.Bytes(), nil
		}
		b := img.Bounds()
		w, h := b.Dx()/2, b.Dy()/2
		if max(w, h) < minImageEdge || min(w, h) < 1 {
			return nil, errImageTooLarge
		}
		dst := image.NewRGBA(image.Rect(0, 0, w, h))
		draw.ApproxBiLinear.Scale(dst, dst.Bounds(), img, b, draw.Src, nil)
		img = dst
	}
}
