package notify

import (
	"errors"
	"slices"
	"testing"
)

func found(string) (string, error)   { return "/usr/bin/x", nil }
func missing(string) (string, error) { return "", errors.New("not found") }

func TestCommandLinuxUsesNotifySendAndEndsOptions(t *testing.T) {
	name, args, err := command("linux", found, "-rf done", "body")
	if err != nil || name != "notify-send" {
		t.Fatalf("command = %q, %v; want notify-send", name, err)
	}
	// Title and body come after "--" so text starting with "-" is not a flag.
	if want := []string{"--app-name=TideFTP", "--", "-rf done", "body"}; !slices.Equal(args, want) {
		t.Fatalf("args = %q, want %q", args, want)
	}
}

func TestCommandDarwinPassesTextAsArgvNotScript(t *testing.T) {
	title, body := `a "quoted" \ title`, `file "x".txt`
	name, args, err := command("darwin", found, title, body)
	if err != nil || name != "osascript" {
		t.Fatalf("command = %q, %v; want osascript", name, err)
	}
	// The last two arguments are the raw text; none of the -e script lines
	// may contain it.
	if got := args[len(args)-2:]; got[0] != title || got[1] != body {
		t.Fatalf("trailing args = %q, want the raw title and body", got)
	}
	for i := 0; i < len(args)-2; i += 2 {
		if args[i] != "-e" {
			t.Fatalf("args[%d] = %q, want -e", i, args[i])
		}
	}
}

func TestCommandReportsUnavailable(t *testing.T) {
	for _, goos := range []string{"linux", "darwin", "plan9"} {
		if _, _, err := command(goos, missing, "t", "b"); !errors.Is(err, ErrUnavailable) {
			t.Errorf("%s with no tool: err = %v, want ErrUnavailable", goos, err)
		}
	}
}
