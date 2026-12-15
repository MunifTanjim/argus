package tui

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	_ "image/gif"
	"image/jpeg"
	_ "image/png"
	"net/http"
	"os"
	"os/exec"
	"runtime"
	"strings"

	"github.com/atotto/clipboard"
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

// readClipboardText returns the clipboard text; tests replace it.
var readClipboardText = clipboard.ReadAll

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
		if isClipboardImage(data) {
			return data, nil
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(readers) > 0 && missing == len(readers) {
		return nil, fmt.Errorf("%w: %s", errNoClipboardTool, clipToolHint())
	}
	return nil, errNoClipboardImage
}

func clipToolHint() string {
	if clipGOOS == "darwin" {
		return "osascript"
	}
	return "install wl-clipboard or xclip"
}

func clipImageReaders() []func(context.Context) ([]byte, error) {
	switch clipGOOS {
	case "darwin":
		return []func(context.Context) ([]byte, error){readClipboardPNGDarwin}
	case "linux":
		return []func(context.Context) ([]byte, error){
			func(ctx context.Context) ([]byte, error) {
				return clipRun(ctx, "wl-paste", "--type", "image/png")
			},
			func(ctx context.Context) ([]byte, error) {
				return clipRun(ctx, "xclip", "-selection", "clipboard", "-t", "image/png", "-o")
			},
		}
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

func isClipboardImage(data []byte) bool {
	_, ok := api.ImageExts[http.DetectContentType(data)]
	return ok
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
