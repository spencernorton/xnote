package main

import (
	"fmt"
	"os"
	"strings"
	"syscall"
	"testing"
	"time"
	"unsafe"
)

// withStdinFile points os.Stdin at a temp file holding content, and restores it.
// A file (not a pipe) keeps the test free of writer-side deadlocks; either way
// it is not a terminal, which is the path under test.
func withStdinFile(t *testing.T, content string) {
	t.Helper()
	f, err := os.CreateTemp(t.TempDir(), "stdin")
	if err != nil {
		t.Fatalf("temp file: %v", err)
	}
	if _, err := f.WriteString(content); err != nil {
		t.Fatalf("write: %v", err)
	}
	if _, err := f.Seek(0, 0); err != nil {
		t.Fatalf("seek: %v", err)
	}
	orig := os.Stdin
	os.Stdin = f
	stdinReader = nil
	t.Cleanup(func() {
		os.Stdin = orig
		stdinReader = nil
		f.Close()
	})
}

// The regression: `init` prompts twice, and a per-call bufio reader made the
// second read return EOF because the first had already buffered all of stdin.
// That is why `xnote-cloud-backup init` could not be driven from a pipe.
func TestReadLineNoEchoReadsSuccessiveLines(t *testing.T) {
	withStdinFile(t, "first-secret\nsecond-secret\n")

	got1, err := readLineNoEcho()
	if err != nil {
		t.Fatalf("first read: %v", err)
	}
	if string(got1) != "first-secret" {
		t.Fatalf("first read = %q, want %q", got1, "first-secret")
	}

	got2, err := readLineNoEcho()
	if err != nil {
		t.Fatalf("second read (the regression): %v", err)
	}
	if string(got2) != "second-secret" {
		t.Fatalf("second read = %q, want %q", got2, "second-secret")
	}

	// The first result must survive the second read; bufio.Scanner.Bytes()
	// would have been invalidated by now.
	if string(got1) != "first-secret" {
		t.Fatalf("first result clobbered by second read: %q", got1)
	}
}

// readPassphraseTwice is what init actually calls.
func TestReadPassphraseTwiceFromPipe(t *testing.T) {
	withStdinFile(t, "matching-pass\nmatching-pass\n")
	pw, err := readPassphraseTwice("p1: ", "p2: ")
	if err != nil {
		t.Fatalf("readPassphraseTwice: %v", err)
	}
	if string(pw) != "matching-pass" {
		t.Fatalf("got %q, want %q", pw, "matching-pass")
	}
}

func TestReadPassphraseTwiceRejectsMismatch(t *testing.T) {
	withStdinFile(t, "one\ntwo\n")
	if _, err := readPassphraseTwice("p1: ", "p2: "); err == nil {
		t.Fatal("mismatched passphrases were accepted")
	}
}

// A final line with no trailing newline is real input, not EOF.
func TestReadLineNoEchoAcceptsUnterminatedFinalLine(t *testing.T) {
	withStdinFile(t, "no-trailing-newline")
	got, err := readLineNoEcho()
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if string(got) != "no-trailing-newline" {
		t.Fatalf("got %q", got)
	}
}

// Genuinely empty stdin must still be an error, not an empty passphrase.
func TestReadLineNoEchoEmptyStdinIsError(t *testing.T) {
	withStdinFile(t, "")
	if _, err := readLineNoEcho(); err == nil {
		t.Fatal("empty stdin returned no error")
	}
}

// CRLF input must not leave a stray \r inside the passphrase.
func TestReadLineNoEchoStripsCRLF(t *testing.T) {
	withStdinFile(t, "crlf-pass\r\n")
	got, err := readLineNoEcho()
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if string(got) != "crlf-pass" {
		t.Fatalf("got %q, want %q", got, "crlf-pass")
	}
}

// On a terminal the passphrase must stay invisible, and the terminal must get
// its own settings back afterwards.
func TestReadLineNoEchoOnTerminal(t *testing.T) {
	screen, err := os.OpenFile("/dev/ptmx", os.O_RDWR, 0)
	if err != nil {
		t.Skipf("no pseudo-terminal: %v", err)
	}
	defer screen.Close()
	var unlock, number int32
	for request, value := range map[uintptr]*int32{syscall.TIOCSPTLCK: &unlock, syscall.TIOCGPTN: &number} {
		if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, screen.Fd(), request, uintptr(unsafe.Pointer(value))); errno != 0 {
			t.Fatalf("pseudo-terminal: %v", errno)
		}
	}
	tty, err := os.OpenFile(fmt.Sprintf("/dev/pts/%d", number), os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		t.Fatalf("open terminal: %v", err)
	}
	defer tty.Close()
	orig := os.Stdin
	os.Stdin = tty
	defer func() { os.Stdin = orig }()
	var before, during, after syscall.Termios
	if err := termios(syscall.TCGETS, &before); err != nil || before.Lflag&syscall.ECHO == 0 {
		t.Fatalf("terminal should start with echo on: %v", err)
	}

	type result struct {
		line []byte
		err  error
	}
	enter := func(keys string) result {
		done := make(chan result, 1)
		go func() {
			line, err := readLineNoEcho()
			done <- result{line, err}
		}()
		for start := time.Now(); ; time.Sleep(time.Millisecond) {
			if err := termios(syscall.TCGETS, &during); err != nil {
				t.Fatal(err)
			}
			if during.Lflag&syscall.ECHO == 0 {
				break
			}
			if time.Since(start) > 5*time.Second {
				t.Fatal("echo was never turned off")
			}
		}
		if _, err := screen.WriteString(keys); err != nil {
			t.Fatal(err)
		}
		select {
		case got := <-done:
			return got
		case <-time.After(5 * time.Second):
			t.Fatal("the line was never returned")
			return result{}
		}
	}
	// \x7f is Backspace and \b is Ctrl+Backspace: each removes one character.
	if got := enter("secrex\x7fet!\b\r"); got.err != nil || string(got.line) != "secreet" {
		t.Fatalf("got %q, %v", got.line, got.err)
	}
	if got := enter("\x04"); got.err == nil { // Ctrl+D
		t.Fatalf("Ctrl+D returned %q and no error", got.line)
	}

	if err := termios(syscall.TCGETS, &after); err != nil || after != before {
		t.Fatalf("terminal settings not restored: %v", err)
	}
	if _, err := tty.WriteString("end"); err != nil {
		t.Fatal(err)
	}
	shown := make([]byte, 64)
	n, err := screen.Read(shown)
	if err != nil || strings.Contains(string(shown[:n]), "s") {
		t.Fatalf("the terminal showed %q, %v", shown[:n], err)
	}
}
