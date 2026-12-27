package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"

	"github.com/charmbracelet/x/ansi"
	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/MunifTanjim/argus/internal/rexmux"
	"github.com/MunifTanjim/argus/internal/shell"
	"github.com/MunifTanjim/argus/internal/vterm"
)

func newRexCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:    "rex",
		Short:  "Work with Rex blocks",
		Hidden: true,
	}
	cmd.AddCommand(newRexAttachCmd())
	return cmd
}

func newRexAttachCmd() *cobra.Command {
	var socket, block string
	cmd := &cobra.Command{
		Use:           "attach --socket <path> --block <id>",
		Short:         "Attach this terminal to a Rex block",
		Args:          cobra.NoArgs,
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			code, err := runAttach(context.Background(), socket, block, os.Stdin, os.Stdout, false)
			if err != nil {
				return fail(cmd, err)
			}
			shell.Exit(code)
			return nil
		},
	}
	cmd.Flags().StringVar(&socket, "socket", "", "the Rex server's Unix socket")
	cmd.Flags().StringVar(&block, "block", "", "the block ID")
	_ = cmd.MarkFlagRequired("socket")
	_ = cmd.MarkFlagRequired("block")
	return cmd
}

// runAttach attaches the terminal in and out to the block until the block
// ends, in ends, ctx ends, or SIGTERM or SIGHUP arrives. It returns the
// block's exit code when the block ended. A terminal in is in raw mode until
// runAttach returns.
//
// When out is a terminal, runAttach turns on focus reporting, so a focus-in
// takes the block back from another client, such as the Rex app. It turns
// off focus reporting and the modes that the block's program left on as it
// returns, and leaves the alternate screen. With altScreen, the attach draws
// on the alternate screen, so the screen out showed before comes back at the
// end. Without it, the end leaves the alternate screen of a block that was on
// it.
func runAttach(ctx context.Context, socket, block string, in, out *os.File, altScreen bool) (int, error) {
	ctx, stop := signal.NotifyContext(ctx, syscall.SIGTERM, syscall.SIGHUP)
	defer stop()

	if fd := int(in.Fd()); term.IsTerminal(fd) {
		old, err := term.MakeRaw(fd)
		if err != nil {
			return 0, err
		}
		defer func() { _ = term.Restore(fd, old) }()
	}
	// Attach turns on focus reporting.
	focus := term.IsTerminal(int(out.Fd()))
	if focus {
		if altScreen {
			_, _ = out.WriteString(ansi.SetModeAltScreenSaveCursor)
		}
		defer func() { _, _ = out.WriteString(attachReset + ansi.ResetModeAltScreenSaveCursor) }()
	}

	winch := make(chan os.Signal, 1)
	signal.Notify(winch, syscall.SIGWINCH)
	defer signal.Stop(winch)
	resize := make(chan struct{}, 1)
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case <-winch:
				select {
				case resize <- struct{}{}:
				default: // a resize is pending; Attach reads the latest size
				}
			}
		}
	}()

	return rexmux.Attach(ctx, rexmux.AttachOptions{
		Socket:    socket,
		Block:     block,
		In:        in,
		Out:       out,
		Size:      func() (int, int) { return termSize(in, out) },
		Resize:    resize,
		Focus:     focus,
		AltScreen: altScreen,
	})
}

// attachReset is what runAttach writes to a terminal out as it returns,
// before it leaves the alternate screen:
// vterm.ModesReset, which turns off focus reporting too, and autowrap, the
// scroll margins, origin mode, and the G0 charset, which hold on both
// screens, so leaving the alternate screen does not give them back.
const attachReset = vterm.ModesReset + "\x1b[?7h\x1b[r\x1b[?6l\x1b(B"

// termSize is the size of the first of in and out that is a terminal, or 0×0.
func termSize(in, out *os.File) (cols, rows int) {
	for _, f := range []*os.File{in, out} {
		if c, r, err := term.GetSize(int(f.Fd())); err == nil {
			return c, r
		}
	}
	return 0, 0
}
