// terminal.go — read a line without terminal echo (passphrase input).

package main

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"syscall"
	"unsafe"
)

// stdinReader is created once, on first non-terminal read, and reused.
//
// It must NOT be per-call. bufio reads ahead, so a reader built fresh for each
// prompt swallows everything the previous one buffered: `init` asks twice
// ("Enter backup passphrase" / "Confirm passphrase"), the first reader consumed
// all of stdin into its buffer, and the second saw EOF. That made `init`
// impossible to drive from a pipe — it only worked on a real terminal, where
// readHidden reads the fd directly and no buffering happens. Anything
// scripting a restore (a runbook, a recovery drill, CI) hit "EOF reading
// passphrase" instead.
var stdinReader *bufio.Reader

// readLineNoEcho reads a line from stdin without echoing (for passphrase input).
// Falls back to a plain buffered read if stdin is not a terminal.
func readLineNoEcho() ([]byte, error) {
	var mode syscall.Termios
	if termios(syscall.TCGETS, &mode) == nil { // only a terminal has a mode
		pw, err := readHidden(mode)
		fmt.Fprintln(os.Stderr) // newline after hidden input
		return pw, err
	}

	// Not a terminal (pipe, test, systemd) — read a plain line.
	if stdinReader == nil {
		stdinReader = bufio.NewReader(os.Stdin)
	}
	line, err := stdinReader.ReadString('\n')
	// ReadString returns what it read even on error, so trim first and treat a
	// final line with no trailing newline as valid input rather than EOF.
	line = strings.TrimRight(line, "\r\n")
	if err != nil {
		if !errors.Is(err, io.EOF) {
			return nil, err
		}
		if line == "" {
			return nil, fmt.Errorf("EOF reading passphrase")
		}
	}
	// ReadString allocates, so unlike bufio.Scanner.Bytes() the result stays
	// valid after the next read — which matters now that the reader is shared.
	return []byte(line), nil
}

// readHidden reads one line from the terminal with echo off, then restores mode.
//
// It does what golang.org/x/term did here, but Ctrl+D ends it with an error. Two
// ioctls are not worth vendoring that module and the 225,000 lines of
// golang.org/x/sys it needs.
func readHidden(mode syscall.Termios) ([]byte, error) {
	quiet := mode
	quiet.Lflag = quiet.Lflag&^syscall.ECHO | syscall.ICANON | syscall.ISIG
	quiet.Iflag |= syscall.ICRNL
	if err := termios(syscall.TCSETS, &quiet); err != nil {
		return nil, err
	}
	defer termios(syscall.TCSETS, &mode)

	var line []byte
	char := make([]byte, 1)
	for {
		if _, err := os.Stdin.Read(char); err != nil {
			return nil, fmt.Errorf("reading passphrase: %w", err)
		}
		switch char[0] {
		case '\n':
			return line, nil
		case '\b': // Ctrl+Backspace; the terminal itself handles Backspace
			line = line[:max(0, len(line)-1)]
		case '\r':
		default:
			line = append(line, char[0])
		}
	}
}

func termios(request uintptr, mode *syscall.Termios) error {
	_, _, errno := syscall.Syscall(syscall.SYS_IOCTL, os.Stdin.Fd(), request, uintptr(unsafe.Pointer(mode)))
	if errno != 0 {
		return errno
	}
	return nil
}
