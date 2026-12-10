// Package notify raises a desktop notification by handing it to the
// operating system's own command: osascript on macOS, notify-send elsewhere.
// Neither is linked in, so the binary stays a single static executable and a
// machine without the tool simply reports ErrUnavailable.
package notify

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"runtime"
	"strings"
	"time"
)

// ErrUnavailable means this machine has nothing to deliver notifications
// with (notify-send is not installed, or the platform is unsupported).
var ErrUnavailable = errors.New("no desktop notification tool found")

// timeout bounds the helper process; a notification daemon that hangs must
// not leave a goroutine behind for the life of the app.
const timeout = 5 * time.Second

// appleScript reads its text from argv rather than having it spliced into the
// script source, so a title or body carrying quotes or backslashes (a file
// name, say) can never be read as script.
var appleScript = []string{
	"on run argv",
	"display notification (item 2 of argv) with title (item 1 of argv)",
	"end run",
}

// Available reports whether Send has a tool to work with on this machine.
func Available() bool {
	_, _, err := command(runtime.GOOS, exec.LookPath, "", "")
	return err == nil
}

// Send shows a desktop notification with the given title and body.
func Send(title, body string) error {
	name, args, err := command(runtime.GOOS, exec.LookPath, title, body)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	if out, err := exec.CommandContext(ctx, name, args...).CombinedOutput(); err != nil {
		return fmt.Errorf("%s: %w: %s", name, err, strings.TrimSpace(string(out)))
	}
	return nil
}

// command builds the helper invocation for goos. lookPath is injected so the
// choice of tool can be tested on any machine.
func command(goos string, lookPath func(string) (string, error), title, body string) (string, []string, error) {
	switch goos {
	case "darwin":
		if _, err := lookPath("osascript"); err != nil {
			return "", nil, ErrUnavailable
		}
		args := make([]string, 0, 2*len(appleScript)+3)
		for _, line := range appleScript {
			args = append(args, "-e", line)
		}
		return "osascript", append(args, title, body), nil
	case "linux", "freebsd", "openbsd", "netbsd":
		if _, err := lookPath("notify-send"); err != nil {
			return "", nil, ErrUnavailable
		}
		// "--" ends option parsing, so a title that starts with "-" is text.
		return "notify-send", []string{"--app-name=TideFTP", "--", title, body}, nil
	}
	return "", nil, ErrUnavailable
}
